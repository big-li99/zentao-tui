package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	bracketedPasteStart = "\x1b[200~"
	bracketedPasteEnd   = "\x1b[201~"
)

// InjectOptions configures injection into an existing Rex terminal block.
type InjectOptions struct {
	BlockID        string
	SessionID      string
	Text           string
	FileRefText    string
	ForceFileRef   bool
	AutoEnter      bool
	FocusAfter     bool
	BracketedPaste *bool // optional override; probed live when nil
}

// InjectResult summarizes how the prompt was delivered.
type InjectResult struct {
	BlockID            string
	SessionID          string
	UsedBracketedPaste bool
	UsedFileRef        bool
	SentEnter          bool
	Focused            bool
}

// InjectExisting sends the prompt into an already-running Rex pane (typically Claude Code).
func (c *Client) InjectExisting(ctx context.Context, opts InjectOptions) (InjectResult, error) {
	if strings.TrimSpace(opts.BlockID) == "" {
		return InjectResult{}, errors.New("未指定目标 Rex pane")
	}
	res := InjectResult{
		BlockID:   opts.BlockID,
		SessionID: opts.SessionID,
	}

	bp := false
	if opts.BracketedPaste != nil {
		bp = *opts.BracketedPaste
	} else if detected, _, err := c.BlockModes(ctx, opts.BlockID); err == nil {
		bp = detected
	}

	payload := strings.TrimSpace(opts.Text)
	if opts.ForceFileRef && strings.TrimSpace(opts.FileRefText) != "" {
		payload = strings.TrimSpace(opts.FileRefText)
		res.UsedFileRef = true
	} else if !bp && strings.Contains(payload, "\n") && strings.TrimSpace(opts.FileRefText) != "" {
		// Target does not have bracketed paste enabled: avoid raw multi-line premature enters.
		payload = strings.TrimSpace(opts.FileRefText)
		res.UsedFileRef = true
	}
	if payload == "" {
		return InjectResult{}, errors.New("提示词内容为空")
	}

	wire := payload
	if bp {
		wire = bracketedPasteStart + payload + bracketedPasteEnd
		res.UsedBracketedPaste = true
	}

	if _, err := c.runRex(ctx, []byte(wire), "send", "-b", opts.BlockID); err != nil {
		return res, err
	}

	if opts.AutoEnter {
		if c.enterDelay > 0 {
			select {
			case <-time.After(c.enterDelay):
			case <-ctx.Done():
				return res, ctx.Err()
			}
		}
		if _, err := c.runRex(ctx, nil, "send-key", "-b", opts.BlockID, "enter"); err != nil {
			return res, err
		}
		res.SentEnter = true
	}

	if opts.FocusAfter {
		if err := c.FocusBlock(ctx, opts.SessionID, opts.BlockID); err == nil {
			res.Focused = true
		}
	}
	return res, nil
}

// SpawnOptions configures opening a new Rex split or tab running Claude Code.
type SpawnOptions struct {
	Layout        string // "right" | "below" | "tab"
	SessionID     string
	AnchorBlockID string
	Ratio         int
	Cwd           string
	Label         string
	PlanMode      bool
	AutoEnter     bool
	PromptFile    string
	Text          string
	FileRefText   string
	ForceFileRef  bool
	FocusAfter    bool
	WaitTimeout   time.Duration
}

// SpawnResult describes the newly spawned Rex pane.
type SpawnResult struct {
	BlockID   string
	WindowID  string
	SessionID string
	Injected  bool
}

// SpawnNew opens a new Rex split or tab launching Claude Code with the prompt.
func (c *Client) SpawnNew(ctx context.Context, opts SpawnOptions) (SpawnResult, error) {
	layout := strings.ToLower(strings.TrimSpace(opts.Layout))
	if layout == "" {
		layout = "right"
	}
	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = "claude"
	}
	ratio := opts.Ratio
	if ratio <= 0 || ratio >= 100 {
		ratio = 50
	}

	var args []string
	if layout == "tab" {
		args = append(args, "run")
	} else {
		args = append(args, "split", "--split="+layout, "--ratio", strconv.Itoa(ratio))
		anchor := strings.TrimSpace(opts.AnchorBlockID)
		if anchor == "" && opts.SessionID == "" {
			anchor = c.selfBlock
		}
		if anchor != "" {
			args = append(args, "-b", anchor)
		}
	}
	if opts.SessionID != "" {
		args = append(args, "-s", opts.SessionID)
	}
	if opts.Cwd != "" {
		args = append(args, "-c", opts.Cwd)
	}
	args = append(args, "--label", label, "--focus="+strconv.FormatBool(opts.FocusAfter), "--json", "--")

	if opts.AutoEnter {
		// Launch Claude directly with initial prompt via positional arg to avoid shell quoting hazards.
		planFlag := ""
		if opts.PlanMode {
			planFlag = " --permission-mode plan"
		}
		if opts.ForceFileRef && strings.TrimSpace(opts.FileRefText) != "" {
			args = append(args, "sh", "-c", fmt.Sprintf(`exec claude%s "$1"`, planFlag), "_", strings.TrimSpace(opts.FileRefText))
		} else if opts.PromptFile != "" {
			args = append(args, "sh", "-c", fmt.Sprintf(`exec claude%s "$(cat "$1")"`, planFlag), "_", opts.PromptFile)
		} else {
			args = append(args, "sh", "-c", fmt.Sprintf(`exec claude%s "$1"`, planFlag), "_", strings.TrimSpace(opts.Text))
		}
	} else {
		// Draft mode: start interactive Claude Code, wait for bracketed paste readiness, then paste draft.
		args = append(args, "claude")
		if opts.PlanMode {
			args = append(args, "--permission-mode", "plan")
		}
	}

	out, err := c.runRex(ctx, nil, args...)
	if err != nil {
		return SpawnResult{}, err
	}
	var created struct {
		BlockIDs []string `json:"block_ids"`
		WindowID string   `json:"window_id"`
	}
	_ = json.Unmarshal(out, &created)
	res := SpawnResult{
		WindowID:  created.WindowID,
		SessionID: opts.SessionID,
		Injected:  opts.AutoEnter,
	}
	if len(created.BlockIDs) > 0 {
		res.BlockID = created.BlockIDs[0]
	}

	if !opts.AutoEnter && res.BlockID != "" {
		timeout := opts.WaitTimeout
		if timeout <= 0 {
			timeout = 6 * time.Second
		}
		ready := c.waitForBracketedPaste(ctx, res.BlockID, timeout)
		bp := ready
		_, err := c.InjectExisting(ctx, InjectOptions{
			BlockID:        res.BlockID,
			SessionID:      opts.SessionID,
			Text:           opts.Text,
			FileRefText:    opts.FileRefText,
			ForceFileRef:   opts.ForceFileRef,
			AutoEnter:      false,
			FocusAfter:     opts.FocusAfter,
			BracketedPaste: &bp,
		})
		if err != nil {
			return res, fmt.Errorf("已打开 Claude pane，但填入草稿失败：%w", err)
		}
		res.Injected = true
	}
	return res, nil
}

func (c *Client) waitForBracketedPaste(ctx context.Context, blockID string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if bp, _, err := c.BlockModes(ctx, blockID); err == nil && bp {
			// Give Claude Code's input prompt a tiny grace window after enabling mode 2004.
			select {
			case <-time.After(150 * time.Millisecond):
			case <-ctx.Done():
			}
			return true
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return false
		}
	}
	return false
}

// FocusBlock focuses a Rex block (and switches Rex app session if needed).
func (c *Client) FocusBlock(ctx context.Context, sessionID, blockID string) error {
	if strings.TrimSpace(blockID) == "" {
		return errors.New("blockID 为空")
	}
	args := []string{"focus"}
	if sessionID != "" {
		args = append(args, "-s", sessionID)
	}
	args = append(args, blockID)
	if _, err := c.runRex(ctx, nil, args...); err != nil {
		return err
	}
	// Best-effort switch visible session in Rex desktop app if attached.
	if sessionID != "" {
		_, _ = c.runRex(ctx, nil, "do", "session.select", "session_id="+sessionID)
	}
	return nil
}
