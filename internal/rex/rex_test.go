package rex

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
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

func TestDiscoverWorkspaceLightweight(t *testing.T) {
	mr := &mockRunner{
		handler: func(name string, args []string, _ []byte) ([]byte, error) {
			cmd := strings.Join(args, " ")
			switch cmd {
			case "ls --json":
				return []byte(`{"sessions":[{"session_id":"session:1","label":"demo-app"},{"session_id":"session:2","label":"demo-core"}]}`), nil
			case "session inspect session:1 --json":
				return []byte(`{
					"session_id":"session:1","label":"demo-app",
					"windows":[{"window_id":"w1",
					"layers":[{"blocks":[
						{"block_id":"block:self","creator_name":"com.superlogical.terminal","flavor":"com.superlogical.terminal.shell"},
						{"block_id":"block:app1","creator_name":"com.superlogical.terminal","flavor":"com.superlogical.terminal.shell"}
					]}]}]
				}`), nil
			case "session inspect session:2 --json":
				return []byte(`{
					"session_id":"session:2","label":"demo-core",
					"windows":[{"window_id":"w2",
					"layers":[{"blocks":[
						{"block_id":"block:core1","creator_name":"com.superlogical.terminal","flavor":"com.superlogical.terminal.shell"}
					]}]}]
				}`), nil
			case "block call -b block:app1 process":
				return []byte(`{"foreground":{"cwd":"/tmp/demo-app"}}`), nil
			case "block call -b block:core1 process":
				return []byte(`{"child":{"cwd":"/tmp/demo-core"}}`), nil
			}
			t.Errorf("unexpected rex command called during lightweight discovery: %s", cmd)
			return []byte(`{}`), nil
		},
	}

	c := NewClient(mr)
	c.SetSelfBlock("block:self")
	ws, err := c.DiscoverWorkspace(context.Background())
	if err != nil {
		t.Fatalf("DiscoverWorkspace failed: %v", err)
	}
	if ws.CurrentSessionID != "session:1" {
		t.Fatalf("expected current session:1, got %q", ws.CurrentSessionID)
	}
	if len(ws.Sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(ws.Sessions))
	}
	// Current session's cwd should appear before other sessions' cwd.
	appIdx, coreIdx := -1, -1
	for i, d := range ws.Dirs {
		if d == "/tmp/demo-app" {
			appIdx = i
		}
		if d == "/tmp/demo-core" {
			coreIdx = i
		}
	}
	if appIdx < 0 || coreIdx < 0 || appIdx > coreIdx {
		t.Fatalf("expected /tmp/demo-app before /tmp/demo-core in dirs: %v", ws.Dirs)
	}
}

func TestSendDraftBracketedAndFallback(t *testing.T) {
	mr := &mockRunner{
		handler: func(name string, args []string, _ []byte) ([]byte, error) {
			return []byte(`{}`), nil
		},
	}
	c := NewClient(mr)

	// 1. Bracketed paste enabled (draft only, no enter)
	bpTrue := true
	res, err := c.sendDraft(context.Background(), draftSendOptions{
		BlockID:        "block:new1",
		SessionID:      "session:1",
		Text:           "line1\nline2",
		FileRefText:    "read /tmp/p.md",
		FocusAfter:     true,
		BracketedPaste: &bpTrue,
	})
	if err != nil {
		t.Fatalf("sendDraft BP failed: %v", err)
	}
	if !res.UsedBracketedPaste || res.UsedFileRef || !res.Focused {
		t.Fatalf("unexpected draft result: %+v", res)
	}
	if len(mr.calls) < 1 || mr.calls[0].stdin != bracketedPasteStart+"line1\nline2"+bracketedPasteEnd {
		t.Fatalf("expected bracketed paste stdin, got %+v", mr.calls[0])
	}

	// 2. Bracketed paste disabled + multi-line text -> auto fallback to single-line FileRefText
	mr.calls = nil
	bpFalse := false
	res2, err := c.sendDraft(context.Background(), draftSendOptions{
		BlockID:        "block:new2",
		Text:           "line1\nline2",
		FileRefText:    "read /tmp/p.md",
		BracketedPaste: &bpFalse,
	})
	if err != nil {
		t.Fatalf("sendDraft fallback failed: %v", err)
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

func TestSpawnNewDraftModeWaitsAndPastes(t *testing.T) {
	mr := &mockRunner{
		handler: func(name string, args []string, _ []byte) ([]byte, error) {
			cmd := strings.Join(args, " ")
			if strings.HasPrefix(cmd, "split ") {
				return []byte(`{"block_ids":["block:draft1"],"window_id":"win:1"}`), nil
			}
			if cmd == "block call -b block:draft1 modes" {
				return []byte(`{"screen":"primary","modes":[{"name":"bracketed_paste","number":2004,"set":true}]}`), nil
			}
			return []byte(`{}`), nil
		},
	}
	c := NewClient(mr)
	res, err := c.SpawnNew(context.Background(), SpawnOptions{
		Layout:      "right",
		SessionID:   "session:1",
		Cwd:         "/tmp/demo-app",
		AutoEnter:   false,
		Text:        "hello\nworld",
		FileRefText: "read /tmp/p.md",
		FocusAfter:  true,
		WaitTimeout: time.Second,
	})
	if err != nil {
		t.Fatalf("SpawnNew draft mode failed: %v", err)
	}
	if !res.Injected || !res.UsedBracketedPaste || res.BlockID != "block:draft1" {
		t.Fatalf("unexpected draft spawn result: %+v", res)
	}
}
