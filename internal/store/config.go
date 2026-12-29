package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/big-li99/zentao-tui/internal/zentao"
)

// HomeDir returns the base directory for zentao-tui data (~/.config/zentao-tui).
// Override with ZENTAO_TUI_HOME for testing or custom setups.
func HomeDir() string {
	if env := strings.TrimSpace(os.Getenv("ZENTAO_TUI_HOME")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".zentao-tui"
	}
	return filepath.Join(home, ".config", "zentao-tui")
}

// ConfigPath returns the path to config.json.
func ConfigPath() string {
	return filepath.Join(HomeDir(), "config.json")
}

// StatePath returns the path to state.json.
func StatePath() string {
	return filepath.Join(HomeDir(), "state.json")
}

// ImageCacheDir returns the directory where downloaded ZenTao images are cached.
func ImageCacheDir() string {
	return filepath.Join(HomeDir(), "cache", "images")
}

// PromptsDir returns the directory where generated prompt markdown snapshots are archived.
func PromptsDir() string {
	return filepath.Join(HomeDir(), "prompts")
}

// DSHConfigPath returns the path to dsh-zentao-panel's config.json.
func DSHConfigPath() string {
	if env := strings.TrimSpace(os.Getenv("DSH_HOME")); env != "" {
		return filepath.Join(env, "zentao-panel", "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".dsh", "zentao-panel", "config.json")
}

// Config represents the decoded multi-account configuration.
type Config struct {
	Version  int
	Accounts []zentao.AccountRecord
	ActiveID string
}

type diskAccount struct {
	ID       string         `json:"id"`
	BaseURL  string         `json:"baseUrl"`
	Account  string         `json:"account"`
	Alias    string         `json:"alias"`
	Password string         `json:"password"`
	Cookies  map[string]any `json:"cookies"`
	SavedAt  int64          `json:"savedAt"`
}

type diskConfig struct {
	Version  int            `json:"version"`
	Accounts []diskAccount  `json:"accounts"`
	ActiveID string         `json:"activeId"`
	// Legacy v1 single-account fields
	BaseURL  string         `json:"baseUrl,omitempty"`
	Account  string         `json:"account,omitempty"`
	Alias    string         `json:"alias,omitempty"`
	Password string         `json:"password,omitempty"`
	Cookies  map[string]any `json:"cookies,omitempty"`
	SavedAt  int64          `json:"savedAt,omitempty"`
}

func decodeCookies(raw map[string]any) map[string]zentao.CookieEntry {
	out := make(map[string]zentao.CookieEntry, len(raw))
	for k, v := range raw {
		switch x := v.(type) {
		case string:
			out[k] = zentao.CookieEntry{Value: x}
		case map[string]any:
			val, _ := x["value"].(string)
			var exp int64
			if f, ok := x["expires"].(float64); ok {
				exp = int64(f)
			}
			if val != "" {
				out[k] = zentao.CookieEntry{Value: val, Expires: exp}
			}
		}
	}
	return out
}

func decodePassword(b64 string) string {
	if b64 == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return b64
	}
	return string(raw)
}

func normalizeDiskAccount(a diskAccount) zentao.AccountRecord {
	base := strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	acct := strings.TrimSpace(a.Account)
	id := strings.TrimSpace(a.ID)
	if id == "" {
		id = zentao.AccountID(base, acct)
	}
	return zentao.AccountRecord{
		ID:       id,
		BaseURL:  base,
		Account:  acct,
		Alias:    zentao.NormAlias(a.Alias),
		Password: decodePassword(a.Password),
		Cookies:  decodeCookies(a.Cookies),
		SavedAt:  a.SavedAt,
	}
}

func readConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var dc diskConfig
	if err := json.Unmarshal(data, &dc); err != nil {
		return Config{}, err
	}
	var accounts []zentao.AccountRecord
	if len(dc.Accounts) > 0 {
		for _, a := range dc.Accounts {
			if strings.TrimSpace(a.BaseURL) == "" {
				continue
			}
			accounts = append(accounts, normalizeDiskAccount(a))
		}
	} else if strings.TrimSpace(dc.BaseURL) != "" {
		accounts = append(accounts, normalizeDiskAccount(diskAccount{
			BaseURL:  dc.BaseURL,
			Account:  dc.Account,
			Alias:    dc.Alias,
			Password: dc.Password,
			Cookies:  dc.Cookies,
			SavedAt:  dc.SavedAt,
		}))
	}
	activeID := dc.ActiveID
	validActive := false
	for _, a := range accounts {
		if a.ID == activeID {
			validActive = true
			break
		}
	}
	if !validActive && len(accounts) > 0 {
		activeID = accounts[0].ID
	}
	return Config{
		Version:  2,
		Accounts: accounts,
		ActiveID: activeID,
	}, nil
}

// LoadOrImportConfig loads ~/.config/zentao-tui/config.json.
// If missing or empty, it attempts a read-only import from ~/.dsh/zentao-panel/config.json.
func LoadOrImportConfig() (cfg Config, imported int, err error) {
	cfg, err = readConfigFile(ConfigPath())
	if err == nil && len(cfg.Accounts) > 0 {
		return cfg, 0, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{Version: 2}, 0, err
	}

	dshPath := DSHConfigPath()
	if dshPath == "" {
		return Config{Version: 2}, 0, nil
	}
	dshCfg, dshErr := readConfigFile(dshPath)
	if dshErr != nil || len(dshCfg.Accounts) == 0 {
		return Config{Version: 2}, 0, nil
	}
	if saveErr := SaveConfig(dshCfg.Accounts, dshCfg.ActiveID); saveErr != nil {
		return dshCfg, len(dshCfg.Accounts), saveErr
	}
	return dshCfg, len(dshCfg.Accounts), nil
}

// ReadDSHConfig reads accounts from ~/.dsh/zentao-panel/config.json without mutating it.
func ReadDSHConfig() (Config, error) {
	p := DSHConfigPath()
	if p == "" {
		return Config{}, errors.New("无法定位 dsh-zentao-panel 配置文件")
	}
	return readConfigFile(p)
}

// SaveConfig atomically persists multi-account config with 0600 permissions.
func SaveConfig(accounts []zentao.AccountRecord, activeID string) error {
	dir := HomeDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	type outAccount struct {
		ID       string                        `json:"id"`
		BaseURL  string                        `json:"baseUrl"`
		Account  string                        `json:"account"`
		Alias    string                        `json:"alias"`
		Password string                        `json:"password"`
		Cookies  map[string]zentao.CookieEntry `json:"cookies"`
		SavedAt  int64                         `json:"savedAt"`
	}
	type outConfig struct {
		Version  int          `json:"version"`
		Accounts []outAccount `json:"accounts"`
		ActiveID string       `json:"activeId"`
	}
	list := make([]outAccount, 0, len(accounts))
	for _, a := range accounts {
		savedAt := a.SavedAt
		if savedAt == 0 {
			savedAt = time.Now().UnixMilli()
		}
		cookies := a.Cookies
		if cookies == nil {
			cookies = map[string]zentao.CookieEntry{}
		}
		list = append(list, outAccount{
			ID:       a.ID,
			BaseURL:  a.BaseURL,
			Account:  a.Account,
			Alias:    a.Alias,
			Password: base64.StdEncoding.EncodeToString([]byte(a.Password)),
			Cookies:  cookies,
			SavedAt:  savedAt,
		})
	}
	if activeID == "" && len(list) > 0 {
		activeID = list[0].ID
	}
	payload := outConfig{
		Version:  2,
		Accounts: list,
		ActiveID: activeID,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dest := ConfigPath()
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}
