package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/big-li99/zentao-tui/internal/prompt"
	"github.com/big-li99/zentao-tui/internal/rex"
	"github.com/big-li99/zentao-tui/internal/store"
	"github.com/big-li99/zentao-tui/internal/zentao"
)

// Async Bubble Tea messages.
type cardsLoadedMsg struct {
	accountID string
	cards     []zentao.Card
	at        time.Time
	cached    bool
	err       error
}

type detailLoadedMsg struct {
	accountID string
	key       string
	detail    zentao.Detail
	err       error
}

type panesLoadedMsg struct {
	panes         []rex.Pane
	sessions      []rex.Session
	currentSessID string
	available     bool
}

type previewBuiltMsg struct {
	res prompt.BuildResult
	err error
}

type editorFinishedMsg struct {
	path string
	err  error
}

type dispatchDoneMsg struct {
	summary    string
	err        error
	cards      []zentao.Card
	record     store.DispatchRecord
	last       store.LastDispatch
	warnings   []string
}

type loginDoneMsg struct {
	acct zentao.AccountSummary
	err  error
}

type simpleActionMsg struct {
	text string
	err  error
}

// App is the main Bubble Tea model for zentao-tui.
type App struct {
	svc           *zentao.Service
	state         *store.AppState
	builder       *prompt.Builder
	rexClient     *rex.Client
	width, height int

	// Data
	cards          []zentao.Card
	filtered       []zentao.Card
	details        map[string]*zentao.Detail
	detailLoading  map[string]bool
	detailErr      map[string]string
	lastSyncAt     time.Time
	fromSnapshot   bool
	online         bool
	loadingList    bool

	// Rex state
	rexAvailable  bool
	rexPanes      []rex.Pane
	rexSessions   []rex.Session
	currentSessID string

	// UI state
	tab            categoryTab
	qf             quickFilter
	sortMode       sortMode
	showHidden     bool
	searchInput    textinput.Model
	searching      bool
	cursor         int
	listOffset     int
	selected       map[string]bool
	focusRight     bool
	narrowDetail   bool
	detailVP       viewport.Model
	spin           spinner.Model
	helpOpen       bool
	acctModal      accountModal
	dispatchModal  dispatchModal
	toastText      string
	toastIsErr     bool
}

// NewApp constructs the Bubble Tea TUI model.
func NewApp(svc *zentao.Service, state *store.AppState, rexClient *rex.Client, importedCount int) *App {
	si := textinput.New()
	si.Placeholder = "搜索标题 / #ID / 状态 / 创建人 / 归属..."
	si.Width = 36

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	app := &App{
		svc:           svc,
		state:         state,
		builder:       prompt.NewBuilder(svc),
		rexClient:     rexClient,
		details:       make(map[string]*zentao.Detail),
		detailLoading: make(map[string]bool),
		detailErr:     make(map[string]string),
		selected:      make(map[string]bool),
		searchInput:   si,
		detailVP:      viewport.New(60, 20),
		spin:          sp,
		acctModal:     newAccountModal(),
		dispatchModal: newDispatchModal(),
	}

	if importedCount > 0 {
		app.setToast(fmt.Sprintf("已从 dsh-zentao-panel 自动导入 %d 个账号", importedCount), false)
	}

	// Hydrate cached cards immediately for instant startup.
	if acct := svc.ActiveAccount(); acct != nil {
		st := state.Account(acct.ID)
		if len(st.CachedCards) > 0 {
			app.cards = append([]zentao.Card(nil), st.CachedCards...)
			app.lastSyncAt = time.UnixMilli(st.CachedAt)
			app.fromSnapshot = true
			app.recomputeList()
		}
	} else {
		app.acctModal.openList(nil, "")
	}

	return app
}

func (a *App) Init() tea.Cmd {
	cmds := []tea.Cmd{
		a.spin.Tick,
		a.discoverPanesCmd(),
		pruneImageCacheCmd(),
	}
	if a.svc.ActiveAccount() != nil {
		a.loadingList = true
		cmds = append(cmds, a.fetchMineCmd(true))
		if c := a.currentCard(); c != nil {
			cmds = append(cmds, a.ensureDetailCmd(*c))
		}
	}
	return tea.Batch(cmds...)
}

func pruneImageCacheCmd() tea.Cmd {
	return func() tea.Msg {
		zentao.PruneImageCache(store.ImageCacheDir(), zentao.DefaultImageDiskCacheTTL, zentao.DefaultImageDiskCacheMaxBytes)
		return nil
	}
}

func (a *App) activeAccountID() string {
	if acct := a.svc.ActiveAccount(); acct != nil {
		return acct.ID
	}
	return ""
}

func (a *App) activeAccountState() *store.AccountState {
	id := a.activeAccountID()
	if id == "" {
		return nil
	}
	return a.state.Account(id)
}

func (a *App) setToast(msg string, isErr bool) {
	a.toastText = msg
	a.toastIsErr = isErr
}

func (a *App) isNarrow() bool {
	return a.width > 0 && a.width < 100
}

func (a *App) currentCard() *zentao.Card {
	if len(a.filtered) == 0 || a.cursor < 0 || a.cursor >= len(a.filtered) {
		return nil
	}
	c := a.filtered[a.cursor]
	return &c
}

func (a *App) targetCards() []zentao.Card {
	if len(a.selected) == 0 {
		if c := a.currentCard(); c != nil {
			return []zentao.Card{*c}
		}
		return nil
	}
	var out []zentao.Card
	for _, c := range a.filtered {
		if a.selected[c.Key()] {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		for _, c := range a.cards {
			if a.selected[c.Key()] {
				out = append(out, c)
			}
		}
	}
	return out
}

func (a *App) recomputeList() {
	var prevKey string
	if c := a.currentCard(); c != nil {
		prevKey = c.Key()
	}
	a.filtered = filterAndSortCards(
		a.cards,
		a.activeAccountState(),
		a.tab,
		a.qf,
		a.searchInput.Value(),
		a.sortMode,
		a.showHidden,
		time.Now(),
	)
	if len(a.filtered) == 0 {
		a.cursor = 0
		a.listOffset = 0
	} else {
		found := false
		if prevKey != "" {
			for i, c := range a.filtered {
				if c.Key() == prevKey {
					a.cursor = i
					found = true
					break
				}
			}
		}
		if !found && a.cursor >= len(a.filtered) {
			a.cursor = len(a.filtered) - 1
		}
		if a.cursor < 0 {
			a.cursor = 0
		}
	}
	a.syncDetailViewport()
}

func (a *App) fetchMineCmd(refresh bool) tea.Cmd {
	acctID := a.activeAccountID()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cards, at, cached, err := a.svc.FetchMine(ctx, refresh)
		return cardsLoadedMsg{accountID: acctID, cards: cards, at: at, cached: cached, err: err}
	}
}

func (a *App) ensureDetailCmd(card zentao.Card) tea.Cmd {
	k := card.Key()
	if a.details[k] != nil || a.detailLoading[k] {
		return nil
	}
	a.detailLoading[k] = true
	delete(a.detailErr, k)
	acctID := a.activeAccountID()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		det, err := a.svc.FetchDetail(ctx, card.Kind, card.ID, &card)
		return detailLoadedMsg{accountID: acctID, key: k, detail: det, err: err}
	}
}

func (a *App) discoverPanesCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sessions, err := a.rexClient.ListSessions(ctx)
		if err != nil {
			return panesLoadedMsg{available: false}
		}
		panes, curSess, err := a.rexClient.DiscoverPanes(ctx)
		if err != nil {
			return panesLoadedMsg{available: true, sessions: sessions}
		}
		return panesLoadedMsg{
			panes:         panes,
			sessions:      sessions,
			currentSessID: curSess,
			available:     true,
		}
	}
}

func (a *App) buildPreviewCmd(cards []zentao.Card, instr string, forceFileRef bool) tea.Cmd {
	cached := make(map[string]*zentao.Detail, len(a.details))
	for k, v := range a.details {
		cached[k] = v
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := a.builder.Build(ctx, cards, cached, prompt.BuildOptions{
			IncludeActions: true,
			DownloadImages: true,
			Instruction:    instr,
			ImageCacheDir:  store.ImageCacheDir(),
			PromptsDir:     store.PromptsDir(),
			ForceFileRef:   forceFileRef,
		})
		return previewBuiltMsg{res: res, err: err}
	}
}

func (a *App) executeDispatchCmd(
	cards []zentao.Card,
	mode dispatchTargetMode,
	targetPane *rex.Pane,
	spawnLayout string,
	spawnSessID string,
	spawnCwd string,
	instr string,
	autoEnter bool,
	fileRef bool,
	planMode bool,
	focusAfter bool,
	customEditedMD string,
) tea.Cmd {
	cached := make(map[string]*zentao.Detail, len(a.details))
	for k, v := range a.details {
		cached[k] = v
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		res, err := a.builder.Build(ctx, cards, cached, prompt.BuildOptions{
			IncludeActions: true,
			DownloadImages: true,
			Instruction:    instr,
			ImageCacheDir:  store.ImageCacheDir(),
			PromptsDir:     store.PromptsDir(),
			ForceFileRef:   fileRef,
		})
		if err != nil {
			return dispatchDoneMsg{err: err}
		}
		if strings.TrimSpace(customEditedMD) != "" {
			res.Markdown = customEditedMD
			if res.PromptFile != "" {
				_ = os.WriteFile(res.PromptFile, []byte(customEditedMD), 0o600)
			}
			if !res.UsedFileRef {
				res.Payload = strings.TrimSpace(customEditedMD)
			}
		}

		imgCount := 0
		for _, img := range res.Images {
			if img.LocalPath != "" {
				imgCount++
			}
		}
		imgNote := ""
		if imgCount > 0 {
			imgNote = fmt.Sprintf(" · 附 %d 张截图", imgCount)
		}

		last := store.LastDispatch{
			TargetMode:  mode.String(),
			SpawnLayout: spawnLayout,
			SessionID:   spawnSessID,
			Cwd:         spawnCwd,
			AutoEnter:   autoEnter,
			FileRef:     fileRef,
			PlanMode:    planMode,
			FocusAfter:  focusAfter,
			Instruction: instr,
		}
		rec := store.DispatchRecord{
			PromptFile:   res.PromptFile,
			Mode:         mode.String(),
			DispatchedAt: time.Now().UnixMilli(),
		}

		switch mode {
		case targetClipboard:
			if err := rex.CopyToClipboard(ctx, nil, res.Markdown); err != nil {
				return dispatchDoneMsg{err: err}
			}
			return dispatchDoneMsg{
				summary:  fmt.Sprintf("✓ 已复制 %d 项提示词到剪贴板%s", len(cards), imgNote),
				cards:    cards,
				record:   rec,
				last:     last,
				warnings: res.Warnings,
			}

		case targetExisting:
			if targetPane == nil {
				return dispatchDoneMsg{err: fmt.Errorf("未选择目标 Rex pane")}
			}
			bp := targetPane.BracketedPaste
			injRes, err := a.rexClient.InjectExisting(ctx, rex.InjectOptions{
				BlockID:        targetPane.BlockID,
				SessionID:      targetPane.SessionID,
				Text:           res.Markdown,
				FileRefText:    res.FileRefText,
				ForceFileRef:   res.UsedFileRef,
				AutoEnter:      autoEnter,
				FocusAfter:     focusAfter,
				BracketedPaste: &bp,
			})
			if err != nil {
				return dispatchDoneMsg{err: err}
			}
			last.BlockID = targetPane.BlockID
			last.SessionID = targetPane.SessionID
			rec.BlockID = targetPane.BlockID
			rec.SessionID = targetPane.SessionID
			rec.SessionLabel = targetPane.SessionLabel
			rec.Cwd = targetPane.Cwd
			actionWord := "已填草稿"
			if injRes.SentEnter {
				actionWord = "已发送"
			}
			refNote := ""
			if injRes.UsedFileRef {
				refNote = " [文件引用]"
			}
			return dispatchDoneMsg{
				summary:  fmt.Sprintf("✓ %s到 %s (%s)%s%s", actionWord, targetPane.SessionLabel, targetPane.ShortCwd(), refNote, imgNote),
				cards:    cards,
				record:   rec,
				last:     last,
				warnings: res.Warnings,
			}

		case targetNewPane:
			label := fmt.Sprintf("claude #%d", cards[0].ID)
			if len(cards) > 1 {
				label = fmt.Sprintf("claude ×%d", len(cards))
			}
			spawnRes, err := a.rexClient.SpawnNew(ctx, rex.SpawnOptions{
				Layout:       spawnLayout,
				SessionID:    spawnSessID,
				Cwd:          spawnCwd,
				Label:        label,
				PlanMode:     planMode,
				AutoEnter:    autoEnter,
				PromptFile:   res.PromptFile,
				Text:         res.Markdown,
				FileRefText:  res.FileRefText,
				ForceFileRef: res.UsedFileRef,
				FocusAfter:   focusAfter,
			})
			if err != nil {
				return dispatchDoneMsg{err: err}
			}
			rec.BlockID = spawnRes.BlockID
			rec.SessionID = spawnRes.SessionID
			rec.Cwd = spawnCwd
			if spawnRes.BlockID != "" {
				last.BlockID = spawnRes.BlockID
			}
			return dispatchDoneMsg{
				summary:  fmt.Sprintf("✓ 已在 Rex %s 启动 Claude Code%s", spawnLayoutLabel(spawnLayout), imgNote),
				cards:    cards,
				record:   rec,
				last:     last,
				warnings: res.Warnings,
			}
		}

		return dispatchDoneMsg{err: fmt.Errorf("未知下发模式")}
	}
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width = msg.Width
		a.height = msg.Height
		a.syncDetailViewport()
		return a, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		a.spin, cmd = a.spin.Update(msg)
		return a, cmd

	case cardsLoadedMsg:
		a.loadingList = false
		if msg.accountID != a.activeAccountID() {
			return a, nil
		}
		if msg.err != nil {
			a.online = false
			a.setToast("刷新失败（已保留本机缓存）："+msg.err.Error(), true)
			return a, nil
		}
		a.online = true
		a.cards = msg.cards
		a.lastSyncAt = msg.at
		a.fromSnapshot = false
		if st := a.activeAccountState(); st != nil {
			st.CachedCards = append([]zentao.Card(nil), msg.cards...)
			st.CachedAt = msg.at.UnixMilli()
			_ = store.SaveState(a.state)
		}
		a.recomputeList()
		a.setToast(fmt.Sprintf("已同步 %d 条禅道事项", len(msg.cards)), false)
		if c := a.currentCard(); c != nil {
			return a, a.ensureDetailCmd(*c)
		}
		return a, nil

	case detailLoadedMsg:
		delete(a.detailLoading, msg.key)
		if msg.accountID != a.activeAccountID() {
			return a, nil
		}
		if msg.err != nil {
			a.detailErr[msg.key] = msg.err.Error()
		} else {
			d := msg.detail
			a.details[msg.key] = &d
			delete(a.detailErr, msg.key)
		}
		a.syncDetailViewport()
		return a, nil

	case panesLoadedMsg:
		a.rexAvailable = msg.available
		a.rexPanes = msg.panes
		a.rexSessions = msg.sessions
		a.currentSessID = msg.currentSessID
		if a.dispatchModal.open {
			a.dispatchModal.panes = msg.panes
			a.dispatchModal.sessions = msg.sessions
			a.dispatchModal.currentSessID = msg.currentSessID
			a.dispatchModal.dirs = rex.CollectDirs(msg.panes)
			a.dispatchModal.statusMsg = fmt.Sprintf("已刷新：发现 %d 个终端 pane", len(msg.panes))
		}
		return a, nil

	case previewBuiltMsg:
		a.dispatchModal.busy = false
		if msg.err != nil {
			a.dispatchModal.statusMsg = "预览生成失败：" + msg.err.Error()
			return a, nil
		}
		for k, d := range msg.res.Details {
			dc := d
			a.details[k] = &dc
		}
		text := msg.res.Markdown
		if a.dispatchModal.customEditedMD != "" {
			text = a.dispatchModal.customEditedMD
		}
		a.dispatchModal.previewText = text
		a.dispatchModal.previewVP.SetContent(text)
		a.dispatchModal.previewVP.GotoTop()
		a.dispatchModal.previewOpen = true
		return a, nil

	case editorFinishedMsg:
		if msg.err != nil {
			a.dispatchModal.statusMsg = "$EDITOR 退出异常：" + msg.err.Error()
			return a, nil
		}
		if data, err := os.ReadFile(msg.path); err == nil {
			a.dispatchModal.customEditedMD = string(data)
			a.dispatchModal.previewText = string(data)
			a.dispatchModal.previewVP.SetContent(string(data))
			a.dispatchModal.statusMsg = "已载入 $EDITOR 编辑后的提示词"
		}
		_ = os.Remove(msg.path)
		return a, nil

	case dispatchDoneMsg:
		a.dispatchModal.busy = false
		if msg.err != nil {
			if a.dispatchModal.open {
				a.dispatchModal.statusMsg = "下发失败：" + msg.err.Error()
			}
			a.setToast("下发失败："+msg.err.Error(), true)
			return a, nil
		}
		a.dispatchModal.open = false
		a.dispatchModal.previewOpen = false
		a.state.LastDispatch = msg.last
		if st := a.activeAccountState(); st != nil {
			for _, c := range msg.cards {
				st.Dispatches[c.Key()] = msg.record
			}
		}
		_ = store.SaveState(a.state)
		a.selected = make(map[string]bool)
		a.syncDetailViewport()
		note := msg.summary
		if len(msg.warnings) > 0 {
			note += fmt.Sprintf("（%d 条警告）", len(msg.warnings))
		}
		a.setToast(note, false)
		return a, a.discoverPanesCmd()

	case loginDoneMsg:
		if msg.err != nil {
			a.acctModal.errMsg = msg.err.Error()
			return a, nil
		}
		a.acctModal.open = false
		a.switchLoadedAccount()
		a.setToast("登录成功："+msg.acct.DisplayName(), false)
		a.loadingList = true
		return a, a.fetchMineCmd(true)

	case simpleActionMsg:
		if msg.err != nil {
			a.setToast(msg.err.Error(), true)
		} else if msg.text != "" {
			a.setToast(msg.text, false)
		}
		return a, nil

	case tea.MouseMsg:
		if !a.acctModal.open && !a.dispatchModal.open && !a.helpOpen {
			if msg.Button == tea.MouseButtonWheelUp {
				if a.focusRight || a.narrowDetail {
					a.detailVP.LineUp(3)
				} else {
					return a, a.moveCursor(-1)
				}
			} else if msg.Button == tea.MouseButtonWheelDown {
				if a.focusRight || a.narrowDetail {
					a.detailVP.LineDown(3)
				} else {
					return a, a.moveCursor(1)
				}
			}
		}
		return a, nil

	case tea.KeyMsg:
		return a.handleKey(msg)
	}

	return a, nil
}

func (a *App) switchLoadedAccount() {
	a.cards = nil
	a.filtered = nil
	a.details = make(map[string]*zentao.Detail)
	a.detailLoading = make(map[string]bool)
	a.detailErr = make(map[string]string)
	a.selected = make(map[string]bool)
	a.cursor = 0
	a.listOffset = 0
	if st := a.activeAccountState(); st != nil && len(st.CachedCards) > 0 {
		a.cards = append([]zentao.Card(nil), st.CachedCards...)
		a.lastSyncAt = time.UnixMilli(st.CachedAt)
		a.fromSnapshot = true
	}
	a.recomputeList()
}

func (a *App) moveCursor(delta int) tea.Cmd {
	if len(a.filtered) == 0 {
		return nil
	}
	a.cursor += delta
	if a.cursor < 0 {
		a.cursor = 0
	}
	if a.cursor >= len(a.filtered) {
		a.cursor = len(a.filtered) - 1
	}
	a.syncDetailViewport()
	if c := a.currentCard(); c != nil {
		return a.ensureDetailCmd(*c)
	}
	return nil
}

func (a *App) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		return a, tea.Quit
	}
	if a.helpOpen {
		if k == "?" || k == "esc" || k == "q" {
			a.helpOpen = false
		}
		return a, nil
	}
	if a.acctModal.open {
		return a.handleAccountModalKey(msg)
	}
	if a.dispatchModal.open {
		return a.handleDispatchModalKey(msg)
	}
	if a.searching {
		switch k {
		case "esc":
			a.searching = false
			a.searchInput.Blur()
			a.searchInput.SetValue("")
			a.recomputeList()
			return a, nil
		case "enter":
			a.searching = false
			a.searchInput.Blur()
			return a, nil
		default:
			var cmd tea.Cmd
			a.searchInput, cmd = a.searchInput.Update(msg)
			a.recomputeList()
			return a, cmd
		}
	}

	// Narrow mode detail view back navigation
	if a.isNarrow() && a.narrowDetail {
		switch k {
		case "esc", "h", "left", "backspace":
			a.narrowDetail = false
			return a, nil
		case "j", "down":
			a.detailVP.LineDown(1)
			return a, nil
		case "k", "up":
			a.detailVP.LineUp(1)
			return a, nil
		case "pgdown", "ctrl+d":
			a.detailVP.HalfViewDown()
			return a, nil
		case "pgup", "ctrl+u":
			a.detailVP.HalfViewUp()
			return a, nil
		}
	}

	switch k {
	case "q":
		return a, tea.Quit
	case "?":
		a.helpOpen = true
		return a, nil
	case "/":
		a.searching = true
		a.searchInput.Focus()
		return a, nil
	case "esc":
		if a.searchInput.Value() != "" {
			a.searchInput.SetValue("")
			a.recomputeList()
		} else if len(a.selected) > 0 {
			a.selected = make(map[string]bool)
		} else if a.qf != filterNone {
			a.qf = filterNone
			a.recomputeList()
		}
		return a, nil
	case "tab":
		if !a.isNarrow() {
			a.focusRight = !a.focusRight
		} else {
			a.narrowDetail = !a.narrowDetail
		}
		return a, nil
	case "l", "right":
		if a.isNarrow() {
			a.narrowDetail = true
		} else {
			a.focusRight = true
		}
		return a, nil
	case "h", "left":
		a.focusRight = false
		return a, nil
	case "j", "down":
		if a.focusRight {
			a.detailVP.LineDown(1)
			return a, nil
		}
		return a, a.moveCursor(1)
	case "k", "up":
		if a.focusRight {
			a.detailVP.LineUp(1)
			return a, nil
		}
		return a, a.moveCursor(-1)
	case "pgdown", "ctrl+d":
		if a.focusRight {
			a.detailVP.HalfViewDown()
			return a, nil
		}
		return a, a.moveCursor(8)
	case "pgup", "ctrl+u":
		if a.focusRight {
			a.detailVP.HalfViewUp()
			return a, nil
		}
		return a, a.moveCursor(-8)
	case "home":
		return a, a.moveCursor(-len(a.filtered))
	case "G", "end":
		return a, a.moveCursor(len(a.filtered))
	case "1":
		a.tab = tabAll
		a.qf = filterNone
		a.recomputeList()
		return a, a.ensureCurrentDetail()
	case "2":
		a.tab = tabTask
		a.qf = filterNone
		a.recomputeList()
		return a, a.ensureCurrentDetail()
	case "3":
		a.tab = tabBug
		a.qf = filterNone
		a.recomputeList()
		return a, a.ensureCurrentDetail()
	case "4":
		a.tab = tabStory
		a.qf = filterNone
		a.recomputeList()
		return a, a.ensureCurrentDetail()
	case "f":
		a.qf = (a.qf + 1) % 5
		a.recomputeList()
		return a, a.ensureCurrentDetail()
	case "s":
		a.sortMode = (a.sortMode + 1) % 4
		a.recomputeList()
		return a, nil
	case " ":
		if c := a.currentCard(); c != nil {
			key := c.Key()
			if a.selected[key] {
				delete(a.selected, key)
			} else {
				a.selected[key] = true
			}
			a.setToast(fmt.Sprintf("已多选 %d 项（Enter 批量注入，c 清空）", len(a.selected)), false)
		}
		return a, nil
	case "c":
		a.selected = make(map[string]bool)
		a.setToast("已清空多选", false)
		return a, nil
	case "m":
		if c := a.currentCard(); c != nil {
			if st := a.activeAccountState(); st != nil {
				key := c.Key()
				st.Flags[key] = !st.Flags[key]
				if !st.Flags[key] {
					delete(st.Flags, key)
				}
				_ = store.SaveState(a.state)
				a.recomputeList()
			}
		}
		return a, nil
	case "x":
		if c := a.currentCard(); c != nil {
			if st := a.activeAccountState(); st != nil {
				key := c.Key()
				if st.Hidden[key] {
					delete(st.Hidden, key)
					a.setToast("已取消隐藏 "+c.Title, false)
				} else {
					st.Hidden[key] = true
					a.setToast("已本地隐藏（按 X 可查看隐藏项）", false)
				}
				_ = store.SaveState(a.state)
				a.recomputeList()
			}
		}
		return a, nil
	case "X":
		a.showHidden = !a.showHidden
		a.recomputeList()
		if a.showHidden {
			a.setToast("正在显示已隐藏事项", false)
		} else {
			a.setToast("已隐藏本地忽略事项", false)
		}
		return a, nil
	case "r":
		if a.svc.ActiveAccount() == nil {
			return a, nil
		}
		a.loadingList = true
		if c := a.currentCard(); c != nil {
			delete(a.details, c.Key())
		}
		a.setToast("正在刷新禅道数据与 Rex pane…", false)
		return a, tea.Batch(a.fetchMineCmd(true), a.discoverPanesCmd())
	case "a":
		a.acctModal.openList(a.svc.Accounts(), a.activeAccountID())
		return a, nil
	case "enter", "i":
		cards := a.targetCards()
		if len(cards) == 0 {
			return a, nil
		}
		a.dispatchModal.openFor(
			cards,
			a.rexPanes,
			a.rexSessions,
			a.currentSessID,
			a.state.LastDispatch,
			a.state.Presets,
			a.rexAvailable,
		)
		return a, a.discoverPanesCmd()
	case "I":
		return a.handleQuickInject()
	case "y":
		cards := a.targetCards()
		if len(cards) == 0 {
			return a, nil
		}
		a.setToast("正在生成提示词并下载截图…", false)
		return a, a.executeDispatchCmd(cards, targetClipboard, nil, "", "", "", "", false, false, false, false, "")
	case "g":
		if c := a.currentCard(); c != nil {
			if st := a.activeAccountState(); st != nil {
				if rec, ok := st.Dispatches[c.Key()]; ok && rec.BlockID != "" {
					return a, func() tea.Msg {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel()
						if err := a.rexClient.FocusBlock(ctx, rec.SessionID, rec.BlockID); err != nil {
							return simpleActionMsg{err: fmt.Errorf("跳转失败（pane 可能已关闭）：%v", err)}
						}
						return simpleActionMsg{text: "✓ 已跳转焦点到关联 Rex pane"}
					}
				}
			}
			a.setToast("该任务尚未关联 Rex pane", false)
		}
		return a, nil
	case "o", "O":
		if c := a.currentCard(); c != nil {
			u := c.URL
			label := "详情页"
			if k == "O" {
				u = c.CloseURL
				label = "闭环操作页"
			}
			return a, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := a.rexClient.OpenURL(ctx, u); err != nil {
					return simpleActionMsg{err: err}
				}
				return simpleActionMsg{text: fmt.Sprintf("已在浏览器打开 #%d %s", c.ID, label)}
			}
		}
		return a, nil
	}
	return a, nil
}

func (a *App) ensureCurrentDetail() tea.Cmd {
	if c := a.currentCard(); c != nil {
		return a.ensureDetailCmd(*c)
	}
	return nil
}

func (a *App) handleQuickInject() (tea.Model, tea.Cmd) {
	cards := a.targetCards()
	if len(cards) == 0 {
		return a, nil
	}
	last := a.state.LastDispatch
	mode := parseTargetMode(last.TargetMode)
	if !a.rexAvailable {
		mode = targetClipboard
	}
	if mode == targetExisting {
		var found *rex.Pane
		for i := range a.rexPanes {
			if last.BlockID != "" && a.rexPanes[i].BlockID == last.BlockID {
				p := a.rexPanes[i]
				found = &p
				break
			}
		}
		if found == nil {
			// Fallback to top Claude pane if exactly one is running; otherwise open modal.
			var claudes []rex.Pane
			for _, p := range a.rexPanes {
				if p.IsClaude {
					claudes = append(claudes, p)
				}
			}
			if len(claudes) == 1 {
				p := claudes[0]
				found = &p
			} else {
				a.dispatchModal.openFor(cards, a.rexPanes, a.rexSessions, a.currentSessID, last, a.state.Presets, a.rexAvailable)
				a.dispatchModal.statusMsg = "上次目标 pane 已关闭，请重新选择目标"
				return a, a.discoverPanesCmd()
			}
		}
		a.setToast("⚡ 极速注入中…", false)
		return a, a.executeDispatchCmd(cards, targetExisting, found, last.SpawnLayout, found.SessionID, found.Cwd, last.Instruction, last.AutoEnter, last.FileRef, last.PlanMode, last.FocusAfter, "")
	}
	if mode == targetNewPane {
		cwd := last.Cwd
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		a.setToast("⚡ 极速启动新 Rex Claude pane…", false)
		return a, a.executeDispatchCmd(cards, targetNewPane, nil, last.SpawnLayout, last.SessionID, cwd, last.Instruction, last.AutoEnter, last.FileRef, last.PlanMode, last.FocusAfter, "")
	}
	a.setToast("⚡ 极速复制到剪贴板…", false)
	return a, a.executeDispatchCmd(cards, targetClipboard, nil, "", "", "", last.Instruction, false, false, false, false, "")
}

func (a *App) handleDispatchModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	d := &a.dispatchModal
	k := msg.String()
	if d.busy {
		if k == "esc" {
			d.busy = false
		}
		return a, nil
	}

	if d.previewOpen {
		switch k {
		case "esc", "p", "q":
			d.previewOpen = false
			return a, nil
		case "j", "down":
			d.previewVP.LineDown(1)
			return a, nil
		case "k", "up":
			d.previewVP.LineUp(1)
			return a, nil
		case "pgdown", "ctrl+d":
			d.previewVP.HalfViewDown()
			return a, nil
		case "pgup", "ctrl+u":
			d.previewVP.HalfViewUp()
			return a, nil
		case "e":
			return a, a.openExternalEditorCmd(d.previewText)
		case "enter", "ctrl+s":
			d.previewOpen = false
			return a.submitDispatch()
		}
		return a, nil
	}

	// Global modal keys
	switch k {
	case "esc":
		d.open = false
		return a, nil
	case "tab":
		d.nextSection(1)
		return a, nil
	case "shift+tab":
		d.nextSection(-1)
		return a, nil
	case "ctrl+s":
		return a.submitDispatch()
	}

	// While typing in a text input, handle special keys and pass characters through.
	if d.editingInstr || d.editingCwd {
		switch k {
		case "enter":
			return a.submitDispatch()
		case "up":
			if d.editingCwd && len(d.dirs) > 0 {
				d.dirIdx = (d.dirIdx - 1 + len(d.dirs)) % len(d.dirs)
				d.cwdInput.SetValue(d.dirs[d.dirIdx])
				return a, nil
			}
			d.nextSection(-1)
			return a, nil
		case "down":
			if d.editingCwd && len(d.dirs) > 0 {
				d.dirIdx = (d.dirIdx + 1) % len(d.dirs)
				d.cwdInput.SetValue(d.dirs[d.dirIdx])
				return a, nil
			}
			d.nextSection(1)
			return a, nil
		default:
			return a, d.updateTextInputs(msg)
		}
	}

	switch k {
	case "1":
		d.targetMode = targetExisting
		d.section = d.firstSection()
		return a, nil
	case "2":
		d.targetMode = targetNewPane
		d.section = d.firstSection()
		return a, nil
	case "3":
		d.targetMode = targetClipboard
		d.section = d.firstSection()
		return a, nil
	case "R":
		d.statusMsg = "正在重新扫描 Rex pane…"
		return a, a.discoverPanesCmd()
	case "t":
		if d.targetMode == targetExisting {
			d.showAllPanes = !d.showAllPanes
			d.paneCursor = 0
		}
		return a, nil
	case "p":
		d.busy = true
		d.statusMsg = "正在拉取详情与截图以生成预览…"
		return a, a.buildPreviewCmd(d.cards, d.effectiveInstruction(), d.fileRef)
	case "e":
		if d.previewText != "" {
			return a, a.openExternalEditorCmd(d.previewText)
		}
		// Build synchronous-like quick draft then edit
		var md string
		if len(d.cards) == 1 {
			md = prompt.FormatCardMarkdown(d.cards[0], a.details[d.cards[0].Key()], true)
		} else {
			var parts []string
			for _, c := range d.cards {
				parts = append(parts, prompt.FormatCardMarkdown(c, a.details[c.Key()], true))
			}
			md = strings.Join(parts, "\n\n---\n\n")
		}
		if instr := d.effectiveInstruction(); instr != "" {
			md += "\n\n## 处理要求\n\n" + instr
		}
		return a, a.openExternalEditorCmd(md)
	case "+":
		if instr := d.effectiveInstruction(); instr != "" {
			if a.state.AddPreset(instr) {
				_ = store.SaveState(a.state)
				d.presets = a.state.Presets
				d.presetIdx = len(d.presets)
				d.statusMsg = "已将当前指令存为预设模板"
			} else {
				d.statusMsg = "该预设已存在"
			}
		}
		return a, nil
	case "enter":
		return a.submitDispatch()
	}

	// Section-specific navigation
	switch d.section {
	case secTarget:
		vis := d.visiblePanes()
		if (k == "j" || k == "down") && len(vis) > 0 {
			d.paneCursor = (d.paneCursor + 1) % len(vis)
		} else if (k == "k" || k == "up") && len(vis) > 0 {
			d.paneCursor = (d.paneCursor - 1 + len(vis)) % len(vis)
		}
	case secSpawnLayout:
		if k == "right" || k == "l" {
			d.layoutIdx = (d.layoutIdx + 1) % len(spawnLayouts)
		} else if k == "left" || k == "h" {
			d.layoutIdx = (d.layoutIdx - 1 + len(spawnLayouts)) % len(spawnLayouts)
		} else if (k == "down" || k == "j") && len(d.sessions) > 0 {
			d.sessionIdx = (d.sessionIdx + 1) % len(d.sessions)
		} else if (k == "up" || k == "k") && len(d.sessions) > 0 {
			d.sessionIdx = (d.sessionIdx - 1 + len(d.sessions)) % len(d.sessions)
		}
	case secPreset:
		if k == "right" || k == "l" {
			d.applyPresetIndex(d.presetIdx + 1)
		} else if k == "left" || k == "h" {
			d.applyPresetIndex(d.presetIdx - 1)
		} else if k == "backspace" || k == "d" {
			if d.presetIdx > 0 && d.presetIdx <= len(d.presets) {
				a.state.RemovePreset(d.presets[d.presetIdx-1].ID)
				_ = store.SaveState(a.state)
				d.presets = a.state.Presets
				d.presetIdx = 0
				d.statusMsg = "已删除该预设"
			}
		}
	case secOptions:
		cnt := d.visibleOptionCount()
		if k == "right" || k == "l" {
			d.optCursor = (d.optCursor + 1) % cnt
		} else if k == "left" || k == "h" {
			d.optCursor = (d.optCursor - 1 + cnt) % cnt
		} else if k == " " {
			d.toggleCurrentOption()
		}
	}
	return a, nil
}

func (a *App) submitDispatch() (tea.Model, tea.Cmd) {
	d := &a.dispatchModal
	if d.targetMode == targetExisting && d.selectedPane() == nil {
		d.statusMsg = "当前无可用目标 pane，请按 2 新开 Rex Pane 或按 3 复制到剪贴板"
		return a, nil
	}
	d.busy = true
	d.statusMsg = "正在拉取完整详情、下载截图并注入…"
	return a, a.executeDispatchCmd(
		d.cards,
		d.targetMode,
		d.selectedPane(),
		d.selectedLayout(),
		d.selectedSessionID(),
		d.selectedCwd(),
		d.effectiveInstruction(),
		d.autoEnter,
		d.fileRef,
		d.planMode,
		d.focusAfter,
		d.customEditedMD,
	)
}

func (a *App) openExternalEditorCmd(content string) tea.Cmd {
	tmp, err := os.CreateTemp("", "zentao-prompt-*.md")
	if err != nil {
		return func() tea.Msg { return editorFinishedMsg{err: err} }
	}
	_, _ = tmp.WriteString(content)
	path := tmp.Name()
	_ = tmp.Close()

	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	args := append(parts[1:], path)
	cmd := exec.Command(parts[0], args...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorFinishedMsg{path: path, err: err}
	})
}

func (a *App) handleAccountModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m := &a.acctModal
	k := msg.String()

	switch m.mode {
	case acctModeList:
		switch k {
		case "esc", "q":
			m.open = false
		case "j", "down":
			if len(m.accounts) > 0 {
				m.cursor = (m.cursor + 1) % len(m.accounts)
			}
		case "k", "up":
			if len(m.accounts) > 0 {
				m.cursor = (m.cursor - 1 + len(m.accounts)) % len(m.accounts)
			}
		case "enter":
			if len(m.accounts) > 0 {
				target := m.accounts[m.cursor]
				if err := a.svc.SwitchAccount(target.ID); err != nil {
					m.errMsg = err.Error()
					return a, nil
				}
				m.open = false
				a.switchLoadedAccount()
				a.loadingList = true
				a.setToast("已切换账号："+target.DisplayName(), false)
				return a, a.fetchMineCmd(true)
			}
		case "n":
			m.startAdd()
		case "r":
			if len(m.accounts) > 0 {
				m.startRename(m.accounts[m.cursor])
			}
		case "d":
			if len(m.accounts) > 0 {
				target := m.accounts[m.cursor]
				_ = a.svc.RemoveAccount(target.ID)
				_ = zentao.ClearAccountImageCache(store.ImageCacheDir(), target.ID)
				m.openList(a.svc.Accounts(), a.activeAccountID())
				a.switchLoadedAccount()
				a.setToast("已移除账号："+target.DisplayName(), false)
			}
		case "D":
			cfg, err := store.ReadDSHConfig()
			if err != nil || len(cfg.Accounts) == 0 {
				m.errMsg = "未找到可导入的 ~/.dsh/zentao-panel/config.json"
				return a, nil
			}
			for _, rec := range cfg.Accounts {
				_, _ = a.svc.Configure(rec.BaseURL, rec.Account, rec.Password, rec.Alias)
			}
			m.openList(a.svc.Accounts(), a.activeAccountID())
			a.switchLoadedAccount()
			a.loadingList = true
			a.setToast(fmt.Sprintf("已导入 %d 个 DSH 账号", len(cfg.Accounts)), false)
			return a, a.fetchMineCmd(true)
		}
		return a, nil

	case acctModeAdd:
		switch k {
		case "esc":
			if len(m.accounts) > 0 {
				m.mode = acctModeList
			} else {
				m.open = false
			}
			return a, nil
		case "tab", "down":
			m.focusField = (m.focusField + 1) % 4
			m.syncAddFocus()
			return a, nil
		case "shift+tab", "up":
			m.focusField = (m.focusField + 3) % 4
			m.syncAddFocus()
			return a, nil
		case "enter":
			if m.focusField < 2 {
				m.focusField++
				m.syncAddFocus()
				return a, nil
			}
			u := strings.TrimSpace(m.urlInput.Value())
			uAcct := strings.TrimSpace(m.userInput.Value())
			pw := m.passInput.Value()
			alias := strings.TrimSpace(m.aliasInput.Value())
			if u == "" || uAcct == "" || pw == "" {
				m.errMsg = "请填写禅道地址、账号和密码"
				return a, nil
			}
			m.errMsg = "正在验证登录…"
			return a, func() tea.Msg {
				acct, err := a.svc.Configure(u, uAcct, pw, alias)
				if err != nil {
					return loginDoneMsg{err: err}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := a.svc.EnsureLogin(ctx); err != nil {
					return loginDoneMsg{err: err}
				}
				return loginDoneMsg{acct: acct}
			}
		default:
			return a, m.updateAddInputs(msg)
		}

	case acctModeRename:
		switch k {
		case "esc":
			m.mode = acctModeList
			return a, nil
		case "enter":
			if err := a.svc.RenameAccount(m.renameID, m.renameInput.Value()); err != nil {
				m.errMsg = err.Error()
				return a, nil
			}
			m.openList(a.svc.Accounts(), a.activeAccountID())
			return a, nil
		default:
			var cmd tea.Cmd
			m.renameInput, cmd = m.renameInput.Update(msg)
			return a, cmd
		}
	}
	return a, nil
}

func (a *App) syncDetailViewport() {
	bodyH := maxInt(6, a.height-6)
	detailW := maxInt(28, a.width-6)
	if !a.isNarrow() && a.width > 0 {
		leftW := int(float64(a.width) * 0.43)
		detailW = maxInt(28, a.width-leftW-6)
	}
	a.detailVP.Width = detailW
	a.detailVP.Height = bodyH - 2
	a.detailVP.SetContent(a.renderDetailContent(detailW))
	a.detailVP.GotoTop()
}

func (a *App) renderDetailContent(w int) string {
	c := a.currentCard()
	if c == nil {
		if a.svc.ActiveAccount() == nil {
			return styleMuted.Render("尚未配置禅道账号，按 a 添加账号或从 dsh-zentao-panel 导入。")
		}
		if a.loadingList {
			return styleMuted.Render("正在加载禅道数据…")
		}
		return styleMuted.Render("当前筛选条件下没有匹配的禅道事项。")
	}

	var b strings.Builder
	// Header line
	kindStr := renderKindBadge(c.Kind)
	b.WriteString(fmt.Sprintf("%s #%d  %s\n", kindStr, c.ID, lipgloss.NewStyle().Bold(true).Render(c.Title)))
	b.WriteString(styleMuted.Render(strings.Repeat("─", minInt(w, 72))) + "\n")

	// Metadata lines
	det := a.details[c.Key()]
	merged := *c
	if det != nil {
		merged = det.Card
	}
	var meta []string
	meta = append(meta, "状态: "+zentao.StatusLabel(merged.Status))
	if merged.Pri != nil && *merged.Pri > 0 {
		meta = append(meta, fmt.Sprintf("优先级: P%d", *merged.Pri))
	}
	if merged.Severity != nil && *merged.Severity > 0 {
		meta = append(meta, fmt.Sprintf("严重程度: %d", *merged.Severity))
	}
	if merged.Deadline != "" && !strings.HasPrefix(merged.Deadline, "0000-00-00") {
		dlTxt, dlStyle := formatDeadlineTag(merged, time.Now())
		dlStr := merged.Deadline
		if dlTxt != "" {
			dlStr += " (" + dlTxt + ")"
		}
		switch dlStyle {
		case styleKindOverdue:
			meta = append(meta, "截止: "+styleOverdue.Render(dlStr))
		case styleKindDueSoon:
			meta = append(meta, "截止: "+styleDueSoon.Render(dlStr))
		default:
			meta = append(meta, "截止: "+dlStr)
		}
	}
	b.WriteString(strings.Join(meta, "  ·  ") + "\n")

	if belong := merged.BelongingSummary(); belong != "" {
		b.WriteString(styleMuted.Render("归属: ") + belong + "\n")
	}
	var people []string
	if merged.OpenedBy != "" {
		people = append(people, "创建: "+merged.OpenedBy)
	}
	if merged.AssignedTo != "" {
		people = append(people, "指派: "+merged.AssignedTo)
	}
	if merged.Estimate != nil || merged.Consumed != nil || merged.Left != nil {
		var hrs []string
		if merged.Estimate != nil {
			hrs = append(hrs, fmt.Sprintf("预计%.1fh", *merged.Estimate))
		}
		if merged.Consumed != nil {
			hrs = append(hrs, fmt.Sprintf("已耗%.1fh", *merged.Consumed))
		}
		if merged.Left != nil {
			hrs = append(hrs, fmt.Sprintf("剩余%.1fh", *merged.Left))
		}
		people = append(people, "工时: "+strings.Join(hrs, "/"))
	}
	if len(people) > 0 {
		b.WriteString(styleMuted.Render(strings.Join(people, "  ·  ")) + "\n")
	}

	// Dispatch linkage banner
	if st := a.activeAccountState(); st != nil {
		if rec, ok := st.Dispatches[c.Key()]; ok {
			when := time.UnixMilli(rec.DispatchedAt).Format("01-02 15:04")
			info := fmt.Sprintf("⚡ 已派发 (%s)", when)
			if rec.SessionLabel != "" {
				info += " → " + rec.SessionLabel
			}
			if rec.BlockID != "" {
				info += "  [按 g 跳转焦点]"
			}
			b.WriteString(styleSuccess.Render(info) + "\n")
		}
	}

	b.WriteString("\n")
	if c.Kind == zentao.KindBug {
		b.WriteString(styleSection.Render("重现步骤 / 描述") + "\n")
	} else {
		b.WriteString(styleSection.Render("描述") + "\n")
	}

	desc := merged.DescBrief
	if det != nil && strings.TrimSpace(det.Desc) != "" {
		desc = det.Desc
	}
	if strings.TrimSpace(desc) == "" {
		b.WriteString(styleMuted.Render("（无描述）") + "\n")
	} else {
		b.WriteString(lipgloss.NewStyle().Width(w).Render(desc) + "\n")
	}

	// Images summary
	imgCount := len(merged.Images)
	if det != nil {
		seen := make(map[string]struct{})
		for _, img := range det.Images {
			seen[img.URL] = struct{}{}
		}
		for _, act := range det.Actions {
			for _, img := range act.Images {
				seen[img.URL] = struct{}{}
			}
		}
		imgCount = len(seen)
	}
	if imgCount > 0 {
		b.WriteString("\n" + styleFlagged.Render(fmt.Sprintf("🖼 包含 %d 张截图（注入时将自动下载到本地并附路径供 Claude Read 查看）", imgCount)) + "\n")
	}

	// Actions timeline
	b.WriteString("\n" + styleSection.Render("最近动态") + "\n")
	if a.detailLoading[c.Key()] {
		b.WriteString(styleMuted.Render(a.spin.View()+" 正在加载完整详情与动态…") + "\n")
	} else if errMsg := a.detailErr[c.Key()]; errMsg != "" {
		b.WriteString(styleDanger.Render("详情加载失败："+errMsg) + "\n")
	} else if det == nil || len(det.Actions) == 0 {
		b.WriteString(styleMuted.Render("（暂无动态）") + "\n")
	} else {
		acts := det.Actions
		start := 0
		if len(acts) > 15 {
			start = len(acts) - 15
			b.WriteString(styleMuted.Render(fmt.Sprintf("（仅展示最近 15 条，共 %d 条；注入提示词最多附 30 条）\n", len(acts))))
		}
		for _, act := range acts[start:] {
			when := act.Date
			if len(when) >= 16 {
				when = when[:16]
			}
			head := act.Desc
			if head == "" {
				head = act.Actor
			}
			b.WriteString(fmt.Sprintf("• %s %s\n", styleMuted.Render(when), head))
			if act.Comment != "" {
				b.WriteString(lipgloss.NewStyle().Width(maxInt(20, w-4)).PaddingLeft(2).Render("备注: "+act.Comment) + "\n")
			}
			for _, h := range act.History {
				if h.Old != "" {
					b.WriteString(styleMuted.Render(fmt.Sprintf("  %s: %s → %s\n", h.Field, h.Old, h.New)))
				} else {
					b.WriteString(styleMuted.Render(fmt.Sprintf("  %s: %s\n", h.Field, h.New)))
				}
			}
		}
	}

	return b.String()
}

func renderKindBadge(k zentao.Kind) string {
	switch k {
	case zentao.KindTask:
		return styleTaskBadge.Render("任务")
	case zentao.KindBug:
		return styleBugBadge.Render("Bug ")
	case zentao.KindStory:
		return styleStoryBadge.Render("需求")
	default:
		return string(k)
	}
}

func (a *App) View() string {
	if a.width == 0 || a.height == 0 {
		return "加载中…"
	}

	// Overlay modals centered cleanly.
	if a.helpOpen {
		return lipgloss.Place(a.width, a.height, lipgloss.Center, lipgloss.Center, a.renderHelpModal())
	}
	if a.acctModal.open {
		return lipgloss.Place(a.width, a.height, lipgloss.Center, lipgloss.Center, a.acctModal.render(a.width))
	}
	if a.dispatchModal.open {
		return lipgloss.Place(a.width, a.height, lipgloss.Center, lipgloss.Center, a.dispatchModal.render(a.width, a.height))
	}

	topBar := a.renderTopBar()
	bodyH := maxInt(6, a.height-4)
	var body string
	if a.isNarrow() {
		if a.narrowDetail {
			body = a.renderDetailPane(a.width-2, bodyH, true)
		} else {
			body = a.renderListPane(a.width-2, bodyH, true)
		}
	} else {
		leftW := int(float64(a.width) * 0.43)
		rightW := a.width - leftW
		left := a.renderListPane(leftW-2, bodyH, !a.focusRight)
		right := a.renderDetailPane(rightW-2, bodyH, a.focusRight)
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, right)
	}
	bottomBar := a.renderBottomBar()
	return lipgloss.JoinVertical(lipgloss.Left, topBar, body, bottomBar)
}

func (a *App) renderTopBar() string {
	// Line 1: App title + account status + Rex status
	acctStr := styleMuted.Render("未登录 (按 a 配置)")
	if acct := a.svc.ActiveAccount(); acct != nil {
		dot := styleDanger.Render("●")
		if a.online || acct.LoggedIn {
			dot = styleSuccess.Render("●")
		}
		syncNote := ""
		if a.loadingList {
			syncNote = " " + a.spin.View() + "同步中"
		} else if !a.lastSyncAt.IsZero() {
			tag := a.lastSyncAt.Format("15:04")
			if a.fromSnapshot {
				tag += "缓存"
			}
			syncNote = " " + styleMuted.Render(tag)
		}
		acctStr = fmt.Sprintf("%s %s%s", dot, acct.DisplayName(), syncNote)
	}

	claudeCount := 0
	for _, p := range a.rexPanes {
		if p.IsClaude {
			claudeCount++
		}
	}
	rexStr := styleMuted.Render("Rex: 离线(剪贴板模式)")
	if a.rexAvailable {
		if claudeCount > 0 {
			rexStr = styleSuccess.Render(fmt.Sprintf("Rex: %d Claude", claudeCount))
		} else {
			rexStr = styleWarn.Render(fmt.Sprintf("Rex: %d 终端", len(a.rexPanes)))
		}
	}

	header := styleHeader.Render("禅道 TUI") + "  " + acctStr + "   " + rexStr

	// Line 2: Category tabs + quick filter + sort + search
	counts := map[zentao.Kind]int{}
	for _, c := range a.cards {
		if !a.showHidden {
			if st := a.activeAccountState(); st != nil && st.Hidden[c.Key()] {
				continue
			}
		}
		counts[c.Kind]++
	}
	total := counts[zentao.KindTask] + counts[zentao.KindBug] + counts[zentao.KindStory]
	tabs := []struct {
		t   categoryTab
		lbl string
	}{
		{tabAll, fmt.Sprintf("1全部(%d)", total)},
		{tabTask, fmt.Sprintf("2任务(%d)", counts[zentao.KindTask])},
		{tabBug, fmt.Sprintf("3Bug(%d)", counts[zentao.KindBug])},
		{tabStory, fmt.Sprintf("4需求(%d)", counts[zentao.KindStory])},
	}
	var tabParts []string
	for _, tb := range tabs {
		if a.qf == filterNone && a.tab == tb.t {
			tabParts = append(tabParts, styleTabActive.Render(tb.lbl))
		} else {
			tabParts = append(tabParts, styleTabInactive.Render(tb.lbl))
		}
	}
	bar := " " + strings.Join(tabParts, " ")
	if a.qf != filterNone {
		bar += "  " + styleFilterChip.Render("筛选:"+a.qf.Label())
	}
	bar += "  " + styleMuted.Render("排序:"+a.sortMode.Label())
	if len(a.selected) > 0 {
		bar += "  " + styleChecked.Render(fmt.Sprintf("已选:%d", len(a.selected)))
	}
	if a.searching {
		bar += "  /" + a.searchInput.View()
	} else if q := strings.TrimSpace(a.searchInput.Value()); q != "" {
		bar += "  " + styleFilterChip.Render("搜:"+q)
	}

	return lipgloss.JoinVertical(lipgloss.Left, truncWidth(header, a.width), truncWidth(bar, a.width))
}

func (a *App) renderListPane(innerW, innerH int, focused bool) string {
	border := stylePaneBorder
	if focused {
		border = stylePaneFocused
	}
	rows := maxInt(1, innerH-2)
	if a.cursor < a.listOffset {
		a.listOffset = a.cursor
	}
	if a.cursor >= a.listOffset+rows {
		a.listOffset = a.cursor - rows + 1
	}
	if a.listOffset < 0 {
		a.listOffset = 0
	}

	var lines []string
	if len(a.filtered) == 0 {
		lines = append(lines, styleMuted.Render("  暂无事项（按 r 刷新，a 配置账号）"))
	} else {
		now := time.Now()
		st := a.activeAccountState()
		end := minInt(len(a.filtered), a.listOffset+rows)
		for i := a.listOffset; i < end; i++ {
			c := a.filtered[i]
			k := c.Key()
			cur := " "
			if i == a.cursor {
				cur = "▸"
			}
			chk := ""
			if len(a.selected) > 0 {
				if a.selected[k] {
					chk = styleChecked.Render("[x]") + " "
				} else {
					chk = styleMuted.Render("[ ]") + " "
				}
			}
			prefix := cur + " " + chk + renderKindBadge(c.Kind) + " " + styleMuted.Render(fmt.Sprintf("#%-4d", c.ID)) + " "

			var rightTags []string
			if st != nil && st.Flags[k] {
				rightTags = append(rightTags, styleFlagged.Render("★"))
			}
			if st != nil {
				if _, ok := st.Dispatches[k]; ok {
					rightTags = append(rightTags, styleSuccess.Render("⚡"))
				}
			}
			if c.Pri != nil && *c.Pri == 1 {
				rightTags = append(rightTags, styleP1.Render("P1"))
			} else if c.Pri != nil && *c.Pri == 2 {
				rightTags = append(rightTags, styleP2.Render("P2"))
			}
			if dlTxt, dlStyle := formatDeadlineTag(c, now); dlTxt != "" {
				switch dlStyle {
				case styleKindOverdue:
					rightTags = append(rightTags, styleOverdue.Render(dlTxt))
				case styleKindDueSoon:
					rightTags = append(rightTags, styleDueSoon.Render(dlTxt))
				default:
					rightTags = append(rightTags, styleMuted.Render(dlTxt))
				}
			}
			suffix := ""
			if len(rightTags) > 0 {
				suffix = " " + strings.Join(rightTags, " ")
			}

			availTitle := innerW - lipgloss.Width(prefix) - lipgloss.Width(suffix) - 1
			if availTitle < 6 {
				availTitle = 6
			}
			title := padWidth(c.Title, availTitle)
			row := prefix + title + suffix
			if i == a.cursor {
				row = styleRowSelected.Width(innerW).Render(row)
			}
			lines = append(lines, row)
		}
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	return border.Width(innerW).Height(rows).Render(strings.Join(lines, "\n"))
}

func (a *App) renderDetailPane(innerW, innerH int, focused bool) string {
	border := stylePaneBorder
	if focused {
		border = stylePaneFocused
	}
	rows := maxInt(1, innerH-2)
	a.detailVP.Width = maxInt(20, innerW-2)
	a.detailVP.Height = rows
	return border.Width(innerW).Height(rows).Render(a.detailVP.View())
}

func (a *App) renderBottomBar() string {
	if a.toastText != "" {
		if a.toastIsErr {
			return truncWidth(styleToastErr.Render(a.toastText), a.width)
		}
		return truncWidth(styleToastOK.Render(a.toastText), a.width)
	}
	hint := "Enter/i 注入Claude · I 极速注入 · Space 多选 · / 搜索 · f 筛选 · s 排序 · y 复制 · g 跳Pane · o/O 禅道页 · r 刷新 · a 账号 · ? 帮助 · q 退出"
	if a.isNarrow() && a.narrowDetail {
		hint = "Esc/h 返回列表 · j/k 滚动 · Enter/i 注入Claude · I 极速注入 · y 复制 · o/O 打开禅道 · q 退出"
	}
	return styleStatusBar.Render(truncWidth(hint, a.width-2))
}

func (a *App) renderHelpModal() string {
	boxW := minInt(66, maxInt(44, a.width-8))
	lines := []string{
		styleSection.Render("zentao-tui (zt) 快捷键速查"),
		"",
		"  j/k, ↑/↓        上下移动 / 滚动详情",
		"  Tab, h/l        切换列表与详情焦点（窄屏切详情）",
		"  1 / 2 / 3 / 4   分类：全部 / 任务 / Bug / 需求",
		"  /               实时搜索（支持多词空格与匹配）",
		"  f / s           循环快捷筛选 / 循环排序方式",
		"  Space / c       多选勾选（批量合并提示词）/ 清空",
		"  Enter / i       打开「注入到 Claude Code」派发弹层",
		"  I               ⚡ 极速注入（沿用上次目标与偏好）",
		"  y               复制结构化 Markdown 提示词（含截图路径）",
		"  g               跳转焦点到该任务关联的 Rex pane",
		"  o / O           浏览器打开禅道详情页 / 完成·解决·关闭页",
		"  m / x / X       标星关注 / 本地隐藏 / 显示隐藏项",
		"  r / a           强制刷新数据 / 多账号切换与登录",
		"  ? / q           关闭帮助 / 退出",
		"",
		styleMuted.Render("按 Esc 或 ? 关闭"),
	}
	return styleModalBox.Width(boxW).Render(strings.Join(lines, "\n"))
}
