package store

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDSHAutoImportAndPermissions(t *testing.T) {
	tmpHome := t.TempDir()
	tmpDSH := t.TempDir()
	t.Setenv("ZENTAO_TUI_HOME", tmpHome)
	t.Setenv("DSH_HOME", tmpDSH)

	// Write a realistic v2 dsh-zentao-panel config.json
	dshDir := filepath.Join(tmpDSH, "zentao-panel")
	if err := os.MkdirAll(dshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dshPayload := map[string]any{
		"version":  2,
		"activeId": "abc123456789",
		"accounts": []map[string]any{{
			"id":       "abc123456789",
			"baseUrl":  "http://zentao.corp.local:8090",
			"account":  "alice",
			"alias":    "公司禅道",
			"password": base64.StdEncoding.EncodeToString([]byte("secret-pass")),
			"cookies": map[string]any{
				"za": map[string]any{"value": "alice"},
				"zp": "legacy-string-cookie",
			},
			"savedAt": 1700000000000,
		}},
	}
	raw, _ := json.Marshal(dshPayload)
	if err := os.WriteFile(filepath.Join(dshDir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, imported, err := LoadOrImportConfig()
	if err != nil {
		t.Fatalf("LoadOrImportConfig error: %v", err)
	}
	if imported != 1 || len(cfg.Accounts) != 1 {
		t.Fatalf("expected 1 imported account, got imported=%d len=%d", imported, len(cfg.Accounts))
	}
	acct := cfg.Accounts[0]
	if acct.Password != "secret-pass" || acct.Alias != "公司禅道" || acct.Cookies["zp"].Value != "legacy-string-cookie" {
		t.Fatalf("unexpected decoded account: %+v", acct)
	}

	// Verify saved file permissions are 0600
	info, err := os.Stat(ConfigPath())
	if err != nil {
		t.Fatalf("saved config.json missing: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}

	// Second load should not re-import
	cfg2, imported2, err := LoadOrImportConfig()
	if err != nil || imported2 != 0 || len(cfg2.Accounts) != 1 {
		t.Fatalf("expected 0 imported on second load, got imported=%d err=%v", imported2, err)
	}
}

func TestStatePresetsAndPersistence(t *testing.T) {
	t.Setenv("ZENTAO_TUI_HOME", t.TempDir())
	st, err := LoadState()
	if err != nil {
		t.Fatalf("LoadState error: %v", err)
	}
	if len(st.Presets) == 0 {
		t.Fatalf("expected starter default presets")
	}
	if !st.AddPreset("只看后端接口，输出修改建议") {
		t.Fatalf("expected AddPreset to succeed")
	}
	if st.AddPreset("只看后端接口，输出修改建议") {
		t.Fatalf("expected duplicate preset to be rejected")
	}
	st.Account("acc1").Flags["bug-202"] = true
	if err := SaveState(st); err != nil {
		t.Fatalf("SaveState error: %v", err)
	}
	reloaded, err := LoadState()
	if err != nil {
		t.Fatalf("reload LoadState error: %v", err)
	}
	if !reloaded.Account("acc1").Flags["bug-202"] {
		t.Fatalf("expected flag to survive reload")
	}
	if reloaded.LastDispatch.TargetMode != "new" {
		t.Fatalf("expected default targetMode 'new', got %q", reloaded.LastDispatch.TargetMode)
	}
}

func TestStateMigratesLegacyExistingTargetMode(t *testing.T) {
	t.Setenv("ZENTAO_TUI_HOME", t.TempDir())
	legacy := `{"version":1,"lastDispatch":{"targetMode":"existing","cwd":"/tmp/demo"}}`
	if err := os.MkdirAll(HomeDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(StatePath(), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState()
	if err != nil {
		t.Fatalf("LoadState error: %v", err)
	}
	if st.LastDispatch.TargetMode != "new" {
		t.Fatalf("expected legacy 'existing' to migrate to 'new', got %q", st.LastDispatch.TargetMode)
	}
}
