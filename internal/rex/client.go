package rex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Runner abstracts external command execution so Rex logic can be thoroughly unit tested.
type Runner interface {
	Run(ctx context.Context, stdin []byte, name string, args ...string) (stdout, stderr []byte, err error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.Bytes(), errBuf.Bytes(), err
}

// Session describes a Rex session from `rex ls --json`.
type Session struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

// Pane describes a discovered Rex terminal block enriched with process, title, and mode info.
type Pane struct {
	SessionID        string `json:"sessionId"`
	SessionLabel     string `json:"sessionLabel"`
	WindowID         string `json:"windowId"`
	WindowLabel      string `json:"windowLabel"`
	BlockID          string `json:"blockId"`
	BlockLabel       string `json:"blockLabel"`
	IsClaude         bool   `json:"isClaude"`
	InCurrentSession bool   `json:"inCurrentSession"`
	IsFocused        bool   `json:"isFocused"`
	IsSelf           bool   `json:"isSelf"`
	ForegroundName   string `json:"foregroundName,omitempty"`
	ForegroundPath   string `json:"foregroundPath,omitempty"`
	Cwd              string `json:"cwd,omitempty"`
	Title            string `json:"title,omitempty"`
	BracketedPaste   bool   `json:"bracketedPaste"`
	AlternateScreen  bool   `json:"alternateScreen"`
}

// ShortCwd returns a compact display path (e.g., ~/my/product/zentao-tui or last 2 segments).
func (p Pane) ShortCwd() string {
	cwd := strings.TrimSpace(p.Cwd)
	if cwd == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(cwd, home) {
		cwd = "~" + strings.TrimPrefix(cwd, home)
	}
	parts := strings.Split(cwd, string(filepath.Separator))
	if len(parts) > 4 {
		return parts[0] + "/…/" + strings.Join(parts[len(parts)-2:], "/")
	}
	return cwd
}

// Client interacts with the installed `rex` CLI.
type Client struct {
	runner     Runner
	selfBlock  string
	enterDelay time.Duration
}

// NewClient constructs a Rex CLI client.
func NewClient(runner Runner) *Client {
	if runner == nil {
		runner = execRunner{}
	}
	return &Client{
		runner:     runner,
		selfBlock:  strings.TrimSpace(os.Getenv("REX_BLOCK")),
		enterDelay: 100 * time.Millisecond,
	}
}

// SetSelfBlock overrides the detected REX_BLOCK (useful for tests).
func (c *Client) SetSelfBlock(blockID string) {
	c.selfBlock = strings.TrimSpace(blockID)
}

// SetEnterDelay overrides the delay between sending text and pressing Enter.
func (c *Client) SetEnterDelay(d time.Duration) {
	c.enterDelay = d
}

// SelfBlockID returns the block ID of the pane hosting this process (empty if not inside Rex).
func (c *Client) SelfBlockID() string {
	return c.selfBlock
}

func (c *Client) runRex(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	stdout, stderr, err := c.runner.Run(ctx, stdin, "rex", args...)
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		if msg != "" {
			return stdout, fmt.Errorf("rex %s 失败：%s", strings.Join(args, " "), msg)
		}
		return stdout, fmt.Errorf("rex %s 失败：%w", strings.Join(args, " "), err)
	}
	return stdout, nil
}

// ListSessions runs `rex ls --json`.
func (c *Client) ListSessions(ctx context.Context) ([]Session, error) {
	out, err := c.runRex(ctx, nil, "ls", "--json")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Sessions []Session `json:"sessions"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("解析 rex ls 输出失败：%w", err)
	}
	return resp.Sessions, nil
}

// Available reports whether `rex` is reachable right now.
func (c *Client) Available(ctx context.Context) bool {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err := c.ListSessions(cctx)
	return err == nil
}

type sessionInspectJSON struct {
	SessionID      string `json:"session_id"`
	Label          string `json:"label"`
	ActiveWindowID string `json:"active_window_id"`
	Windows        []struct {
		WindowID       string `json:"window_id"`
		Label          string `json:"label"`
		FocusedBlockID string `json:"focused_block_id"`
		Layers         []struct {
			Blocks []struct {
				BlockID     string `json:"block_id"`
				Label       string `json:"label"`
				CreatorName string `json:"creator_name"`
				Flavor      string `json:"flavor"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

type blockProcessJSON struct {
	Foreground *procEntry  `json:"foreground"`
	Child      *procEntry  `json:"child"`
	Ancestors  []procEntry `json:"ancestors"`
}

type procEntry struct {
	PID         int    `json:"pid"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	InvokedPath string `json:"invoked_path"`
	Argv0       string `json:"argv0"`
	Cwd         string `json:"cwd"`
}

type blockTitleJSON struct {
	Title string `json:"title"`
	Owner *struct {
		PID  int    `json:"pid"`
		Name string `json:"name"`
	} `json:"owner"`
}

type blockModesJSON struct {
	Screen string `json:"screen"`
	Modes  []struct {
		Name   string `json:"name"`
		Number int    `json:"number"`
		ANSI   bool   `json:"ansi"`
		Set    bool   `json:"set"`
	} `json:"modes"`
}

// DiscoverPanes enumerates all Rex terminal panes across all sessions and identifies Claude Code panes.
func (c *Client) DiscoverPanes(ctx context.Context) (panes []Pane, currentSessionID string, err error) {
	sessions, err := c.ListSessions(ctx)
	if err != nil {
		return nil, "", err
	}
	if len(sessions) == 0 {
		return nil, "", nil
	}

	// Inspect all sessions concurrently.
	inspected := make([]*sessionInspectJSON, len(sessions))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, s := range sessions {
		i, s := i, s
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out, err := c.runRex(ctx, nil, "session", "inspect", s.SessionID, "--json")
			if err != nil {
				return
			}
			var si sessionInspectJSON
			if json.Unmarshal(out, &si) == nil {
				inspected[i] = &si
			}
		}()
	}
	wg.Wait()

	var rawPanes []Pane
	for _, si := range inspected {
		if si == nil {
			continue
		}
		for _, w := range si.Windows {
			for _, layer := range w.Layers {
				for _, b := range layer.Blocks {
					if !isTerminalBlock(b.CreatorName, b.Flavor) {
						continue
					}
					isSelf := c.selfBlock != "" && b.BlockID == c.selfBlock
					if isSelf {
						currentSessionID = si.SessionID
					}
					rawPanes = append(rawPanes, Pane{
						SessionID:    si.SessionID,
						SessionLabel: si.Label,
						WindowID:     w.WindowID,
						WindowLabel:  w.Label,
						BlockID:      b.BlockID,
						BlockLabel:   b.Label,
						IsFocused:    w.WindowID == si.ActiveWindowID && b.BlockID == w.FocusedBlockID,
						IsSelf:       isSelf,
					})
				}
			}
		}
	}

	// Enrich each pane with process, title, and modes concurrently.
	var enrichWG sync.WaitGroup
	enrichSem := make(chan struct{}, 8)
	for i := range rawPanes {
		if rawPanes[i].IsSelf {
			continue
		}
		i := i
		enrichWG.Add(1)
		go func() {
			defer enrichWG.Done()
			enrichSem <- struct{}{}
			defer func() { <-enrichSem }()
			p := &rawPanes[i]
			p.InCurrentSession = currentSessionID != "" && p.SessionID == currentSessionID

			var proc *blockProcessJSON
			if out, err := c.runRex(ctx, nil, "block", "call", "-b", p.BlockID, "process"); err == nil {
				var bp blockProcessJSON
				if json.Unmarshal(out, &bp) == nil {
					proc = &bp
					if bp.Foreground != nil {
						p.ForegroundName = bp.Foreground.Name
						p.ForegroundPath = bp.Foreground.Path
						p.Cwd = bp.Foreground.Cwd
					} else if bp.Child != nil {
						p.ForegroundName = bp.Child.Name
						p.ForegroundPath = bp.Child.Path
						p.Cwd = bp.Child.Cwd
					}
				}
			}
			var titleStr string
			if out, err := c.runRex(ctx, nil, "block", "call", "-b", p.BlockID, "title"); err == nil {
				var bt blockTitleJSON
				if json.Unmarshal(out, &bt) == nil {
					titleStr = strings.TrimSpace(bt.Title)
					p.Title = titleStr
				}
			}
			if bp, alt, err := c.BlockModes(ctx, p.BlockID); err == nil {
				p.BracketedPaste = bp
				p.AlternateScreen = alt
			}
			p.IsClaude = detectClaude(proc, titleStr, p.BlockLabel)
		}()
	}
	enrichWG.Wait()

	// Filter out self pane so user never injects into zentao-tui itself.
	out := make([]Pane, 0, len(rawPanes))
	for _, p := range rawPanes {
		if p.IsSelf {
			continue
		}
		p.InCurrentSession = currentSessionID != "" && p.SessionID == currentSessionID
		out = append(out, p)
	}

	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.IsClaude != b.IsClaude {
			return a.IsClaude
		}
		if a.InCurrentSession != b.InCurrentSession {
			return a.InCurrentSession
		}
		if a.IsFocused != b.IsFocused {
			return a.IsFocused
		}
		if a.SessionLabel != b.SessionLabel {
			return a.SessionLabel < b.SessionLabel
		}
		return a.BlockID < b.BlockID
	})

	return out, currentSessionID, nil
}

// BlockModes queries a block's terminal modes to detect bracketed paste (DEC 2004) and alternate screen.
func (c *Client) BlockModes(ctx context.Context, blockID string) (bracketedPaste bool, alternateScreen bool, err error) {
	out, err := c.runRex(ctx, nil, "block", "call", "-b", blockID, "modes")
	if err != nil {
		return false, false, err
	}
	var bm blockModesJSON
	if err := json.Unmarshal(out, &bm); err != nil {
		return false, false, err
	}
	alternateScreen = bm.Screen == "alternate"
	for _, m := range bm.Modes {
		if (m.Name == "bracketed_paste" || (m.Number == 2004 && !m.ANSI)) && m.Set {
			bracketedPaste = true
			break
		}
	}
	return bracketedPaste, alternateScreen, nil
}

// CollectDirs extracts deduplicated project directories from discovered panes + current working directory.
func CollectDirs(panes []Pane) []string {
	seen := make(map[string]struct{})
	var dirs []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		if _, ok := seen[d]; ok {
			return
		}
		seen[d] = struct{}{}
		dirs = append(dirs, d)
	}
	if wd, err := os.Getwd(); err == nil {
		add(wd)
	}
	for _, p := range panes {
		add(p.Cwd)
	}
	return dirs
}

func isTerminalBlock(creator, flavor string) bool {
	return strings.Contains(creator, "terminal") || strings.Contains(flavor, "terminal")
}

func detectClaude(proc *blockProcessJSON, title, blockLabel string) bool {
	checkEntry := func(e *procEntry) bool {
		if e == nil {
			return false
		}
		for _, field := range []string{e.Name, e.Path, e.InvokedPath, e.Argv0} {
			if strings.Contains(strings.ToLower(field), "claude") {
				return true
			}
		}
		return false
	}
	if proc != nil {
		if checkEntry(proc.Foreground) || checkEntry(proc.Child) {
			return true
		}
		for i := range proc.Ancestors {
			if checkEntry(&proc.Ancestors[i]) {
				return true
			}
		}
	}
	lowTitle := strings.ToLower(title)
	lowLabel := strings.ToLower(blockLabel)
	if strings.Contains(lowTitle, "claude") || strings.Contains(lowLabel, "claude") {
		if proc == nil || proc.Foreground == nil {
			return true
		}
		fg := strings.ToLower(proc.Foreground.Name)
		// Claude Code frequently runs as a node/bun/claude process and sets window title to "✳ Claude Code".
		if fg == "claude" || fg == "node" || fg == "bun" || strings.HasPrefix(fg, "2.") || strings.HasPrefix(fg, "1.") {
			return true
		}
	}
	return false
}

// CopyToClipboard copies text into the macOS clipboard via pbcopy.
func CopyToClipboard(ctx context.Context, runner Runner, text string) error {
	if runner == nil {
		runner = execRunner{}
	}
	_, stderr, err := runner.Run(ctx, []byte(text), "pbcopy")
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return errors.New("复制到剪贴板失败：" + msg)
		}
		return fmt.Errorf("复制到剪贴板失败：%w", err)
	}
	return nil
}

// OpenURL opens a URL using `rex open` when available, falling back to macOS `open`.
func (c *Client) OpenURL(ctx context.Context, targetURL string) error {
	if targetURL == "" {
		return errors.New("URL 为空")
	}
	if _, err := c.runRex(ctx, nil, "open", targetURL); err == nil {
		return nil
	}
	_, stderr, err := c.runner.Run(ctx, nil, "open", targetURL)
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return errors.New("打开链接失败：" + msg)
		}
		return fmt.Errorf("打开链接失败：%w", err)
	}
	return nil
}
