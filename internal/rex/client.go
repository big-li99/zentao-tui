package rex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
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

// Workspace summarizes Rex sessions, the current session (hosting zt), and deduplicated project directories.
type Workspace struct {
	Sessions         []Session
	Dirs             []string
	CurrentSessionID string
}

// Client interacts with the installed `rex` CLI.
type Client struct {
	runner    Runner
	selfBlock string
}

// NewClient constructs a Rex CLI client.
func NewClient(runner Runner) *Client {
	if runner == nil {
		runner = execRunner{}
	}
	return &Client{
		runner:    runner,
		selfBlock: strings.TrimSpace(os.Getenv("REX_BLOCK")),
	}
}

// SetSelfBlock overrides the detected REX_BLOCK (useful for tests).
func (c *Client) SetSelfBlock(blockID string) {
	c.selfBlock = strings.TrimSpace(blockID)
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
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
	Windows   []struct {
		WindowID string `json:"window_id"`
		Layers   []struct {
			Blocks []struct {
				BlockID     string `json:"block_id"`
				CreatorName string `json:"creator_name"`
				Flavor      string `json:"flavor"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

type blockProcessJSON struct {
	Foreground *procEntry `json:"foreground"`
	Child      *procEntry `json:"child"`
}

type procEntry struct {
	Cwd string `json:"cwd"`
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

// DiscoverWorkspace lists Rex sessions, identifies the current session via REX_BLOCK,
// and harvests deduplicated project working directories from open terminal blocks.
func (c *Client) DiscoverWorkspace(ctx context.Context) (Workspace, error) {
	sessions, err := c.ListSessions(ctx)
	if err != nil {
		return Workspace{}, err
	}
	ws := Workspace{
		Sessions: sessions,
	}
	if len(sessions) == 0 {
		ws.Dirs = CollectDirs(nil)
		return ws, nil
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

	type termBlock struct {
		sessionID string
		blockID   string
		cwd       string
	}
	var blocks []termBlock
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
					if c.selfBlock != "" && b.BlockID == c.selfBlock {
						ws.CurrentSessionID = si.SessionID
						continue
					}
					blocks = append(blocks, termBlock{
						sessionID: si.SessionID,
						blockID:   b.BlockID,
					})
				}
			}
		}
	}

	// Query process cwd concurrently (skipping title and modes for fast startup).
	var cwdWG sync.WaitGroup
	cwdSem := make(chan struct{}, 8)
	for i := range blocks {
		i := i
		cwdWG.Add(1)
		go func() {
			defer cwdWG.Done()
			cwdSem <- struct{}{}
			defer func() { <-cwdSem }()
			out, err := c.runRex(ctx, nil, "block", "call", "-b", blocks[i].blockID, "process")
			if err != nil {
				return
			}
			var bp blockProcessJSON
			if json.Unmarshal(out, &bp) != nil {
				return
			}
			if bp.Foreground != nil && strings.TrimSpace(bp.Foreground.Cwd) != "" {
				blocks[i].cwd = bp.Foreground.Cwd
			} else if bp.Child != nil {
				blocks[i].cwd = bp.Child.Cwd
			}
		}()
	}
	cwdWG.Wait()

	// Prefer directories from the current session first, then other sessions.
	rawDirs := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if ws.CurrentSessionID != "" && b.sessionID == ws.CurrentSessionID && b.cwd != "" {
			rawDirs = append(rawDirs, b.cwd)
		}
	}
	for _, b := range blocks {
		if (ws.CurrentSessionID == "" || b.sessionID != ws.CurrentSessionID) && b.cwd != "" {
			rawDirs = append(rawDirs, b.cwd)
		}
	}
	ws.Dirs = CollectDirs(rawDirs)
	return ws, nil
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

// CollectDirs extracts deduplicated project directories starting with the current working directory.
func CollectDirs(extra []string) []string {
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
	for _, d := range extra {
		add(d)
	}
	return dirs
}

func isTerminalBlock(creator, flavor string) bool {
	return strings.Contains(creator, "terminal") || strings.Contains(flavor, "terminal")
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
