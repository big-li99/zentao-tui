package tui

import (
	"strings"
	"testing"

	"github.com/big-li99/zentao-tui/internal/rex"
	"github.com/big-li99/zentao-tui/internal/store"
	"github.com/big-li99/zentao-tui/internal/zentao"
)

func TestDispatchModalTwoModesAndLegacyMigration(t *testing.T) {
	d := newDispatchModal()
	card := zentao.Card{Kind: zentao.KindBug, ID: 202, Title: "导出日期错乱"}
	sessions := []rex.Session{
		{SessionID: "session:1", Label: "demo-app"},
		{SessionID: "session:2", Label: "demo-core"},
	}
	d.openFor(
		[]zentao.Card{card},
		sessions,
		[]string{"/tmp/demo-app", "/tmp/demo-core"},
		"session:2",
		store.LastDispatch{TargetMode: "existing", AutoEnter: false},
		store.DefaultPresets(),
		true,
	)

	if d.targetMode != targetNewPane {
		t.Fatalf("expected legacy existing mode to open as targetNewPane, got %v", d.targetMode)
	}
	if d.autoEnter {
		t.Fatalf("expected autoEnter default false")
	}
	if d.selectedSessionID() != "session:2" {
		t.Fatalf("expected current session:2 to be selected, got %q", d.selectedSessionID())
	}

	rendered := d.render(100, 40)
	if !strings.Contains(rendered, "1 新开 Rex Pane") || !strings.Contains(rendered, "2 复制剪贴板") {
		t.Fatalf("expected 2 mode tabs in modal render, got:\n%s", rendered)
	}
	if strings.Contains(rendered, "注入已有") {
		t.Fatalf("unexpected legacy mode 1 label in modal render")
	}
}

func TestQuickInjectOpensModalWhenCwdMissing(t *testing.T) {
	svc := zentao.NewService(zentao.ServiceOptions{})
	st := &store.AppState{
		Accounts: map[string]*store.AccountState{},
		Presets:  store.DefaultPresets(),
		LastDispatch: store.LastDispatch{
			TargetMode:  "new",
			SpawnLayout: "right",
			Cwd:         "",
		},
	}
	app := NewApp(svc, st, rex.NewClient(nil), 0)
	app.rexAvailable = true
	app.rexSessions = []rex.Session{{SessionID: "session:1", Label: "demo-app"}}
	app.currentSessID = "session:1"
	app.cards = []zentao.Card{{Kind: zentao.KindBug, ID: 202, Title: "导出日期错乱"}}
	app.filtered = app.cards

	_, cmd := app.handleQuickInject()
	if !app.dispatchModal.open {
		t.Fatalf("expected dispatchModal to open when last.Cwd is empty")
	}
	if !strings.Contains(app.dispatchModal.statusMsg, "cwd") {
		t.Fatalf("expected statusMsg prompting for cwd, got %q", app.dispatchModal.statusMsg)
	}
	if cmd == nil {
		t.Fatalf("expected workspace refresh cmd when opening modal")
	}
}

func TestQuickInjectFallsBackToCurrentSessionWhenLastSessionClosed(t *testing.T) {
	svc := zentao.NewService(zentao.ServiceOptions{})
	st := &store.AppState{
		Accounts: map[string]*store.AccountState{},
		Presets:  store.DefaultPresets(),
		LastDispatch: store.LastDispatch{
			TargetMode:  "new",
			SpawnLayout: "right",
			SessionID:   "session:closed",
			Cwd:         "/tmp/demo-app",
		},
	}
	app := NewApp(svc, st, rex.NewClient(nil), 0)
	app.rexAvailable = true
	app.rexSessions = []rex.Session{{SessionID: "session:live", Label: "demo-app"}}
	app.currentSessID = "session:live"
	app.cards = []zentao.Card{{Kind: zentao.KindBug, ID: 202, Title: "导出日期错乱"}}
	app.filtered = app.cards

	_, cmd := app.handleQuickInject()
	if app.dispatchModal.open {
		t.Fatalf("expected quick inject to proceed without opening modal when cwd is set")
	}
	if cmd == nil {
		t.Fatalf("expected dispatch command to be returned")
	}
	if !strings.Contains(app.toastText, "极速启动") {
		t.Fatalf("expected quick-spawn toast, got %q", app.toastText)
	}
}
