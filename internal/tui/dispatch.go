package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/big-li99/zentao-tui/internal/rex"
	"github.com/big-li99/zentao-tui/internal/store"
	"github.com/big-li99/zentao-tui/internal/zentao"
)

type dispatchTargetMode int

const (
	targetExisting dispatchTargetMode = iota
	targetNewPane
	targetClipboard
)

func (m dispatchTargetMode) String() string {
	switch m {
	case targetNewPane:
		return "new"
	case targetClipboard:
		return "clipboard"
	default:
		return "existing"
	}
}

func parseTargetMode(s string) dispatchTargetMode {
	switch s {
	case "new":
		return targetNewPane
	case "clipboard":
		return targetClipboard
	default:
		return targetExisting
	}
}

var spawnLayouts = []string{"right", "below", "tab"}

func spawnLayoutLabel(l string) string {
	switch l {
	case "below":
		return "下方分屏"
	case "tab":
		return "新建标签页"
	default:
		return "右侧分屏"
	}
}

type dispatchSection int

const (
	secTarget dispatchSection = iota
	secSpawnLayout
	secSpawnCwd
	secPreset
	secInstr
	secOptions
)

type dispatchModal struct {
	open           bool
	cards          []zentao.Card
	targetMode     dispatchTargetMode
	section        dispatchSection
	panes          []rex.Pane
	sessions       []rex.Session
	currentSessID  string
	showAllPanes   bool
	paneCursor     int
	layoutIdx      int
	sessionIdx     int
	dirs           []string
	dirIdx         int
	cwdInput       textinput.Model
	editingCwd     bool

	presets        []store.Preset
	presetIdx      int // 0 = 不使用预设, 1..N = presets[i-1]
	instrInput     textinput.Model
	editingInstr   bool

	autoEnter      bool
	fileRef        bool
	planMode       bool
	focusAfter     bool
	optCursor      int

	// Preview sub-modal
	previewOpen    bool
	previewVP      viewport.Model
	previewText    string
	customEditedMD string

	busy           bool
	statusMsg      string
}

func newDispatchModal() dispatchModal {
	instr := textinput.New()
	instr.Placeholder = "可选附加处理要求（如：只定位原因，先别改代码）"
	instr.Width = 54

	cwd := textinput.New()
	cwd.Placeholder = "输入项目工作目录路径"
	cwd.Width = 50

	return dispatchModal{
		instrInput: instr,
		cwdInput:   cwd,
		previewVP:  viewport.New(60, 18),
	}
}

func (d *dispatchModal) openFor(
	cards []zentao.Card,
	panes []rex.Pane,
	sessions []rex.Session,
	currentSessID string,
	last store.LastDispatch,
	presets []store.Preset,
	rexAvailable bool,
) {
	d.open = true
	d.cards = append([]zentao.Card(nil), cards...)
	d.panes = panes
	d.sessions = sessions
	d.currentSessID = currentSessID
	d.presets = presets
	d.previewOpen = false
	d.customEditedMD = ""
	d.busy = false
	d.statusMsg = ""
	d.editingInstr = false
	d.editingCwd = false
	d.instrInput.Blur()
	d.cwdInput.Blur()

	if !rexAvailable {
		d.targetMode = targetClipboard
	} else {
		d.targetMode = parseTargetMode(last.TargetMode)
		if d.targetMode == targetExisting && len(d.visiblePanes()) == 0 {
			// If no Claude pane exists, check all panes or default to new pane cleanly.
			if len(panes) > 0 {
				d.showAllPanes = true
			} else {
				d.targetMode = targetNewPane
			}
		}
	}

	d.autoEnter = last.AutoEnter
	d.fileRef = last.FileRef
	d.planMode = last.PlanMode
	d.focusAfter = last.FocusAfter
	if !last.FocusAfter && last.TargetMode == "" {
		d.focusAfter = true
	}

	d.instrInput.SetValue(last.Instruction)
	d.presetIdx = 0
	for i, p := range presets {
		if p.Text == last.Instruction {
			d.presetIdx = i + 1
			break
		}
	}

	// Restore pane cursor to last used block if still alive.
	d.paneCursor = 0
	vis := d.visiblePanes()
	for i, p := range vis {
		if last.BlockID != "" && p.BlockID == last.BlockID {
			d.paneCursor = i
			break
		}
	}

	// Restore spawn layout & dirs.
	d.layoutIdx = 0
	for i, l := range spawnLayouts {
		if l == last.SpawnLayout {
			d.layoutIdx = i
			break
		}
	}
	d.sessionIdx = 0
	for i, s := range sessions {
		if (last.SessionID != "" && s.SessionID == last.SessionID) || (last.SessionID == "" && s.SessionID == currentSessID) {
			d.sessionIdx = i
			break
		}
	}
	d.dirs = rex.CollectDirs(panes)
	d.dirIdx = 0
	if last.Cwd != "" {
		found := false
		for i, dir := range d.dirs {
			if dir == last.Cwd {
				d.dirIdx = i
				found = true
				break
			}
		}
		if !found {
			d.dirs = append([]string{last.Cwd}, d.dirs...)
			d.dirIdx = 0
		}
	}
	if len(d.dirs) > 0 {
		d.cwdInput.SetValue(d.dirs[d.dirIdx])
	}

	d.section = d.firstSection()
}

func (d *dispatchModal) visiblePanes() []rex.Pane {
	if d.showAllPanes {
		return d.panes
	}
	var claude []rex.Pane
	for _, p := range d.panes {
		if p.IsClaude {
			claude = append(claude, p)
		}
	}
	return claude
}

func (d *dispatchModal) selectedPane() *rex.Pane {
	vis := d.visiblePanes()
	if len(vis) == 0 {
		return nil
	}
	if d.paneCursor >= len(vis) {
		d.paneCursor = len(vis) - 1
	}
	if d.paneCursor < 0 {
		d.paneCursor = 0
	}
	p := vis[d.paneCursor]
	return &p
}

func (d *dispatchModal) selectedSessionID() string {
	if len(d.sessions) == 0 {
		return d.currentSessID
	}
	if d.sessionIdx >= len(d.sessions) {
		d.sessionIdx = 0
	}
	return d.sessions[d.sessionIdx].SessionID
}

func (d *dispatchModal) selectedLayout() string {
	return spawnLayouts[d.layoutIdx%len(spawnLayouts)]
}

func (d *dispatchModal) selectedCwd() string {
	return strings.TrimSpace(d.cwdInput.Value())
}

func (d *dispatchModal) effectiveInstruction() string {
	return strings.TrimSpace(d.instrInput.Value())
}

func (d *dispatchModal) sections() []dispatchSection {
	switch d.targetMode {
	case targetExisting:
		return []dispatchSection{secTarget, secPreset, secInstr, secOptions}
	case targetNewPane:
		return []dispatchSection{secSpawnLayout, secSpawnCwd, secPreset, secInstr, secOptions}
	default:
		return []dispatchSection{secPreset, secInstr}
	}
}

func (d *dispatchModal) firstSection() dispatchSection {
	secs := d.sections()
	if len(secs) > 0 {
		return secs[0]
	}
	return secPreset
}

func (d *dispatchModal) nextSection(delta int) {
	secs := d.sections()
	idx := 0
	for i, s := range secs {
		if s == d.section {
			idx = i
			break
		}
	}
	idx = (idx + delta + len(secs)) % len(secs)
	d.section = secs[idx]
	d.editingInstr = d.section == secInstr
	d.editingCwd = d.section == secSpawnCwd
	if d.editingInstr {
		d.instrInput.Focus()
	} else {
		d.instrInput.Blur()
	}
	if d.editingCwd {
		d.cwdInput.Focus()
	} else {
		d.cwdInput.Blur()
	}
}

func (d *dispatchModal) applyPresetIndex(idx int) {
	total := len(d.presets) + 1
	if total <= 0 {
		return
	}
	d.presetIdx = (idx + total) % total
	if d.presetIdx == 0 {
		d.instrInput.SetValue("")
	} else {
		d.instrInput.SetValue(d.presets[d.presetIdx-1].Text)
	}
}

func (d *dispatchModal) updateTextInputs(msg tea.Msg) tea.Cmd {
	if d.editingInstr {
		var cmd tea.Cmd
		d.instrInput, cmd = d.instrInput.Update(msg)
		return cmd
	}
	if d.editingCwd {
		var cmd tea.Cmd
		d.cwdInput, cmd = d.cwdInput.Update(msg)
		return cmd
	}
	return nil
}

func (d *dispatchModal) render(width, height int) string {
	boxW := minInt(82, maxInt(50, width-6))
	if d.previewOpen {
		d.previewVP.Width = boxW - 6
		d.previewVP.Height = minInt(24, maxInt(8, height-10))
		var pb strings.Builder
		pb.WriteString(styleSection.Render("提示词预览"))
		if d.customEditedMD != "" {
			pb.WriteString("  " + styleSuccess.Render("[已手动编辑]"))
		}
		pb.WriteString("\n\n")
		pb.WriteString(d.previewVP.View())
		pb.WriteString("\n\n")
		pb.WriteString(styleMuted.Render("↑↓/PgUp/PgDn 滚动 · e 用 $EDITOR 编辑 · Enter 直接下发 · Esc 返回"))
		return styleModalBox.Width(boxW).Render(pb.String())
	}

	var b strings.Builder
	// Title
	if len(d.cards) == 1 {
		c := d.cards[0]
		b.WriteString(styleSection.Render(fmt.Sprintf("注入到 Claude Code — %s #%d %s", zentao.KindLabel(c.Kind), c.ID, truncWidth(c.Title, boxW-32))))
	} else {
		b.WriteString(styleSection.Render(fmt.Sprintf("批量注入到 Claude Code — 已选 %d 项", len(d.cards))))
	}
	b.WriteString("\n\n")

	// Mode tabs
	tabs := []struct {
		mode  dispatchTargetMode
		label string
	}{
		{targetExisting, "1 注入已有 Claude"},
		{targetNewPane, "2 新开 Rex Pane"},
		{targetClipboard, "3 复制剪贴板"},
	}
	var tabParts []string
	for _, t := range tabs {
		if d.targetMode == t.mode {
			tabParts = append(tabParts, styleTabActive.Render(t.label))
		} else {
			tabParts = append(tabParts, styleTabInactive.Render(t.label))
		}
	}
	b.WriteString(strings.Join(tabParts, "  "))
	b.WriteString("\n\n")

	secTitle := func(sec dispatchSection, title string) string {
		if d.section == sec {
			return styleSection.Render("▸ " + title)
		}
		return styleMuted.Render("  " + title)
	}

	switch d.targetMode {
	case targetExisting:
		vis := d.visiblePanes()
		filterHint := "仅显示 Claude pane（按 t 显示全部）"
		if d.showAllPanes {
			filterHint = "显示全部终端 pane（按 t 仅看 Claude）"
		}
		b.WriteString(secTitle(secTarget, "目标 Rex Pane") + "  " + styleMuted.Render(filterHint))
		b.WriteString("\n")
		if len(vis) == 0 {
			b.WriteString(styleMuted.Render("    未发现运行中的 Claude Code pane。按 t 查看普通 shell pane，或按 2 新开 Pane，或按 R 刷新。\n"))
		} else {
			maxShow := 6
			start := 0
			if d.paneCursor >= maxShow {
				start = d.paneCursor - maxShow + 1
			}
			end := minInt(len(vis), start+maxShow)
			for i := start; i < end; i++ {
				p := vis[i]
				cur := "  "
				if i == d.paneCursor {
					cur = "▸ "
				}
				badge := styleMuted.Render("shell")
				if p.IsClaude {
					badge = styleSuccess.Render("Claude")
				}
				here := ""
				if p.InCurrentSession {
					here = " " + styleTaskBadge.Render("[当前会话]")
				}
				bpTag := ""
				if p.BracketedPaste {
					bpTag = styleMuted.Render(" BP")
				}
				info := fmt.Sprintf("%s%s · %s · %s%s%s",
					cur,
					badge,
					truncWidth(p.SessionLabel, 18),
					truncWidth(p.ShortCwd(), boxW-38),
					here,
					bpTag,
				)
				if i == d.paneCursor && d.section == secTarget {
					b.WriteString("  " + styleRowSelected.Render(info) + "\n")
				} else {
					b.WriteString("  " + info + "\n")
				}
			}
		}
		b.WriteString("\n")

	case targetNewPane:
		sessName := "当前会话"
		if len(d.sessions) > 0 && d.sessionIdx < len(d.sessions) {
			sessName = d.sessions[d.sessionIdx].Label
		}
		b.WriteString(secTitle(secSpawnLayout, fmt.Sprintf("布局 & 会话：[%s]  会话：[%s]", spawnLayoutLabel(d.selectedLayout()), sessName)))
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("    ←/→ 切换布局（右分屏/下分屏/新Tab） · ↑/↓ 切换目标会话") + "\n\n")

		b.WriteString(secTitle(secSpawnCwd, "项目目录 (cwd)") + "  " + styleMuted.Render("↑/↓ 在已有项目目录间切换，或直接输入") + "\n")
		d.cwdInput.Width = boxW - 10
		b.WriteString("    " + d.cwdInput.View() + "\n\n")
	}

	// Preset selector
	presetName := "（无预设）"
	if d.presetIdx > 0 && d.presetIdx <= len(d.presets) {
		presetName = d.presets[d.presetIdx-1].Text
	}
	b.WriteString(secTitle(secPreset, "处理要求预设") + "  " + styleMuted.Render("←/→ 切换 · + 存当前指令为预设"))
	b.WriteString("\n")
	b.WriteString("    " + truncWidth(presetName, boxW-8) + "\n\n")

	// Custom instruction input
	b.WriteString(secTitle(secInstr, "附加指令（拼为 ## 处理要求）") + "\n")
	d.instrInput.Width = boxW - 10
	b.WriteString("    " + d.instrInput.View() + "\n\n")

	// Options row
	if d.targetMode != targetClipboard {
		b.WriteString(secTitle(secOptions, "下发选项") + "  " + styleMuted.Render("←/→ 移动 · Space 切换") + "\n")
		opts := []struct {
			label string
			on    bool
			show  bool
		}{
			{"自动回车发送", d.autoEnter, true},
			{"文件引用模式", d.fileRef, true},
			{"Plan 模式", d.planMode, d.targetMode == targetNewPane},
			{"注入后切焦点", d.focusAfter, true},
		}
		var parts []string
		visIdx := 0
		for _, o := range opts {
			if !o.show {
				continue
			}
			mark := "[ ]"
			if o.on {
				mark = "[x]"
			}
			txt := mark + " " + o.label
			if d.section == secOptions && visIdx == d.optCursor {
				parts = append(parts, styleRowSelected.Render(txt))
			} else if o.on {
				parts = append(parts, styleSuccess.Render(txt))
			} else {
				parts = append(parts, styleMuted.Render(txt))
			}
			visIdx++
		}
		b.WriteString("    " + strings.Join(parts, "  ") + "\n\n")
	}

	if d.statusMsg != "" {
		b.WriteString(styleWarn.Render("  "+d.statusMsg) + "\n\n")
	}

	if d.busy {
		b.WriteString(styleWarn.Render("正在拉取详情、下载截图并下发，请稍候…"))
	} else {
		b.WriteString(styleMuted.Render("Tab 切区 · 1/2/3 切模式 · p 预览 · e $EDITOR编辑 · Ctrl+S/Enter 执行 · R 刷新Pane · Esc 取消"))
	}
	return styleModalBox.Width(boxW).Render(b.String())
}

func (d *dispatchModal) toggleCurrentOption() {
	type optRef struct {
		ptr  *bool
		show bool
	}
	refs := []optRef{
		{&d.autoEnter, true},
		{&d.fileRef, true},
		{&d.planMode, d.targetMode == targetNewPane},
		{&d.focusAfter, true},
	}
	visIdx := 0
	for _, r := range refs {
		if !r.show {
			continue
		}
		if visIdx == d.optCursor {
			*r.ptr = !*r.ptr
			return
		}
		visIdx++
	}
}

func (d *dispatchModal) visibleOptionCount() int {
	if d.targetMode == targetNewPane {
		return 4
	}
	return 3
}
