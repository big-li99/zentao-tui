package rex

import (
	"context"
	"strings"
	"sync"
	"testing"
)

type recordedCall struct {
	name  string
	args  []string
	stdin string
}

type mockRunner struct {
	mu      sync.Mutex
	calls   []recordedCall
	handler func(name string, args []string, stdin []byte) ([]byte, error)
}

func (m *mockRunner) Run(_ context.Context, stdin []byte, name string, args ...string) ([]byte, []byte, error) {
	m.mu.Lock()
	m.calls = append(m.calls, recordedCall{name: name, args: append([]string(nil), args...), stdin: string(stdin)})
	m.mu.Unlock()
	out, err := m.handler(name, args, stdin)
	return out, nil, err
}

func TestDiscoverPanesAndClaudeDetection(t *testing.T) {
	mr := &mockRunner{
		handler: func(name string, args []string, _ []byte) ([]byte, error) {
			cmd := strings.Join(args, " ")
			switch cmd {
			case "ls --json":
				return []byte(`{"sessions":[{"session_id":"session:1","label":"demo-app"},{"session_id":"session:2","label":"demo-core"}]}`), nil
			case "session inspect session:1 --json":
				return []byte(`{
					"session_id":"session:1","label":"demo-app","active_window_id":"w1",
					"windows":[{"window_id":"w1","label":"main","focused_block_id":"block:claude1",
					"layers":[{"blocks":[
						{"block_id":"block:self","label":"zt","creator_name":"com.superlogical.terminal","flavor":"com.superlogical.terminal.shell"},
						{"block_id":"block:claude1","label":"shell","creator_name":"com.superlogical.terminal","flavor":"com.superlogical.terminal.shell"}
					]}]}]
				}`), nil
			case "session inspect session:2 --json":
				return []byte(`{
					"session_id":"session:2","label":"demo-core","active_window_id":"w2",
					"windows":[{"window_id":"w2","label":"dev","focused_block_id":"block:zsh2",
					"layers":[{"blocks":[
						{"block_id":"block:zsh2","label":"shell","creator_name":"com.superlogical.terminal","flavor":"com.superlogical.terminal.shell"}
					]}]}]
				}`), nil
			case "block call -b block:claude1 process":
				return []byte(`{"foreground":{"pid":100,"name":"claude","path":"/opt/homebrew/bin/claude","cwd":"/tmp/demo-app"}}`), nil
			case "block call -b block:claude1 title":
				return []byte(`{"title":"✳ Claude Code"}`), nil
			case "block call -b block:claude1 modes":
				return []byte(`{"screen":"primary","modes":[{"name":"bracketed_paste","number":2004,"set":true}]}`), nil
			case "block call -b block:zsh2 process":
				return []byte(`{"foreground":{"pid":200,"name":"zsh","path":"/bin/zsh","cwd":"/tmp/demo-core"}}`), nil
			case "block call -b block:zsh2 title":
				return []byte(`{"title":"zsh"}`), nil
			case "block call -b block:zsh2 modes":
				return []byte(`{"screen":"primary","modes":[{"name":"bracketed_paste","number":2004,"set":false}]}`), nil
			}
			return []byte(`{}`), nil
		},
	}

	c := NewClient(mr)
	c.SetSelfBlock("block:self")
	panes, curSess, err := c.DiscoverPanes(context.Background())
	if err != nil {
		t.Fatalf("DiscoverPanes failed: %v", err)
	}
	if curSess != "session:1" {
		t.Fatalf("expected current session:1, got %q", curSess)
	}
	if len(panes) != 2 {
		t.Fatalf("expected 2 non-self panes, got %d", len(panes))
	}
	if !panes[0].IsClaude || panes[0].BlockID != "block:claude1" || !panes[0].BracketedPaste || !panes[0].InCurrentSession {
		t.Fatalf("expected Claude pane sorted first with BP=true: %+v", panes[0])
	}
	if panes[1].IsClaude || panes[1].BlockID != "block:zsh2" {
		t.Fatalf("expected zsh pane second: %+v", panes[1])
	}
}

func TestInjectExistingBracketedAndFallback(t *testing.T) {
	mr := &mockRunner{
		handler: func(name string, args []string, _ []byte) ([]byte, error) {
			return []byte(`{}`), nil
		},
	}
	c := NewClient(mr)
	c.SetEnterDelay(0)

	// 1. Bracketed paste enabled + AutoEnter
	bpTrue := true
	res, err := c.InjectExisting(context.Background(), InjectOptions{
		BlockID:        "block:claude1",
		SessionID:      "session:1",
		Text:           "line1\nline2",
		FileRefText:    "read /tmp/p.md",
		AutoEnter:      true,
		FocusAfter:     true,
		BracketedPaste: &bpTrue,
	})
	if err != nil {
		t.Fatalf("InjectExisting BP failed: %v", err)
	}
	if !res.UsedBracketedPaste || res.UsedFileRef || !res.SentEnter {
		t.Fatalf("unexpected inject result: %+v", res)
	}
	if len(mr.calls) < 2 || mr.calls[0].stdin != bracketedPasteStart+"line1\nline2"+bracketedPasteEnd {
		t.Fatalf("expected bracketed paste stdin, got %+v", mr.calls[0])
	}
	if strings.Join(mr.calls[1].args, " ") != "send-key -b block:claude1 enter" {
		t.Fatalf("expected send-key enter, got %+v", mr.calls[1].args)
	}

	// 2. Bracketed paste disabled + multi-line text → auto fallback to single-line FileRefText
	mr.calls = nil
	bpFalse := false
	res2, err := c.InjectExisting(context.Background(), InjectOptions{
		BlockID:        "block:zsh2",
		Text:           "line1\nline2",
		FileRefText:    "read /tmp/p.md",
		AutoEnter:      false,
		BracketedPaste: &bpFalse,
	})
	if err != nil {
		t.Fatalf("InjectExisting fallback failed: %v", err)
	}
	if res2.UsedBracketedPaste || !res2.UsedFileRef || mr.calls[0].stdin != "read /tmp/p.md" {
		t.Fatalf("expected file-ref fallback without BP, got res=%+v stdin=%q", res2, mr.calls[0].stdin)
	}
}

func TestSpawnNewAutoEnterSafeArgs(t *testing.T) {
	mr := &mockRunner{
		handler: func(name string, args []string, _ []byte) ([]byte, error) {
			return []byte(`{"block_ids":["block:new1"],"window_id":"win:1"}`), nil
		},
	}
	c := NewClient(mr)
	c.SetSelfBlock("block:self")

	res, err := c.SpawnNew(context.Background(), SpawnOptions{
		Layout:     "right",
		Cwd:        "/tmp/demo-app",
		Label:      "claude #202",
		PlanMode:   true,
		AutoEnter:  true,
		PromptFile: "/tmp/p.md",
		FocusAfter: true,
	})
	if err != nil {
		t.Fatalf("SpawnNew failed: %v", err)
	}
	if res.BlockID != "block:new1" {
		t.Fatalf("expected block:new1, got %+v", res)
	}
	joined := strings.Join(mr.calls[0].args, " ")
	if !strings.Contains(joined, "split --split=right") || !strings.Contains(joined, "--permission-mode plan") || !strings.Contains(joined, "/tmp/p.md") {
		t.Fatalf("unexpected spawn args: %s", joined)
	}
}
