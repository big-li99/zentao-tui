package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/big-li99/zentao-tui/internal/zentao"
)

const MaxPresets = 12

// DispatchRecord records the last Rex/Claude Code dispatch for a ZenTao card.
type DispatchRecord struct {
	SessionID    string `json:"sessionId,omitempty"`
	SessionLabel string `json:"sessionLabel,omitempty"`
	BlockID      string `json:"blockId,omitempty"`
	Cwd          string `json:"cwd,omitempty"`
	PromptFile   string `json:"promptFile,omitempty"`
	Mode         string `json:"mode,omitempty"` // "new" | "clipboard"
	DispatchedAt int64  `json:"dispatchedAt"`
}

// AccountState stores per-account cached cards, dispatches, flags, and hidden items.
type AccountState struct {
	CachedCards []zentao.Card             `json:"cachedCards,omitempty"`
	CachedAt    int64                     `json:"cachedAt,omitempty"`
	Dispatches  map[string]DispatchRecord `json:"dispatches,omitempty"`
	Flags       map[string]bool           `json:"flags,omitempty"`
	Hidden      map[string]bool           `json:"hidden,omitempty"`
}

// Preset is a reusable extra instruction template appended as "## 处理要求".
type Preset struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// LastDispatch stores the user's most recent successful dispatch settings for quick-inject.
type LastDispatch struct {
	TargetMode  string `json:"targetMode,omitempty"`  // "new" | "clipboard"
	BlockID     string `json:"blockId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	SpawnLayout string `json:"spawnLayout,omitempty"` // "right" | "below" | "tab"
	Cwd         string `json:"cwd,omitempty"`
	AutoEnter   bool   `json:"autoEnter"`
	FileRef     bool   `json:"fileRef"`
	PlanMode    bool   `json:"planMode"`
	FocusAfter  bool   `json:"focusAfter"`
	Instruction string `json:"instruction,omitempty"`
}

// AppState is the persisted local UI & workflow state.
type AppState struct {
	Version      int                      `json:"version"`
	Accounts     map[string]*AccountState `json:"accounts"`
	Presets      []Preset                 `json:"presets"`
	LastDispatch LastDispatch             `json:"lastDispatch"`
}

// DefaultPresets returns starter instruction templates.
func DefaultPresets() []Preset {
	return []Preset{
		{ID: "p-diagnose", Text: "仅排查定位原因，先不要改代码"},
		{ID: "p-plan", Text: "先给出分析和修改方案，等我确认后再动手"},
		{ID: "p-fix-test", Text: "直接修复并补充/运行相关测试"},
		{ID: "p-breakdown", Text: "分析需求并拆解需要修改的模块与文件清单"},
	}
}

func defaultAppState() *AppState {
	return &AppState{
		Version:  1,
		Accounts: make(map[string]*AccountState),
		Presets:  DefaultPresets(),
		LastDispatch: LastDispatch{
			TargetMode:  "new",
			SpawnLayout: "right",
			AutoEnter:   false,
			FocusAfter:  true,
		},
	}
}

// Account returns (creating if needed) the per-account state bucket.
func (s *AppState) Account(accountID string) *AccountState {
	if s.Accounts == nil {
		s.Accounts = make(map[string]*AccountState)
	}
	st, ok := s.Accounts[accountID]
	if !ok || st == nil {
		st = &AccountState{
			Dispatches: make(map[string]DispatchRecord),
			Flags:      make(map[string]bool),
			Hidden:     make(map[string]bool),
		}
		s.Accounts[accountID] = st
	}
	if st.Dispatches == nil {
		st.Dispatches = make(map[string]DispatchRecord)
	}
	if st.Flags == nil {
		st.Flags = make(map[string]bool)
	}
	if st.Hidden == nil {
		st.Hidden = make(map[string]bool)
	}
	return st
}

// AddPreset adds a deduplicated preset (capped at MaxPresets, evicting oldest).
func (s *AppState) AddPreset(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	for _, p := range s.Presets {
		if p.Text == t {
			return false
		}
	}
	s.Presets = append(s.Presets, Preset{
		ID:   fmt.Sprintf("p-%d", time.Now().UnixNano()),
		Text: t,
	})
	if len(s.Presets) > MaxPresets {
		s.Presets = s.Presets[len(s.Presets)-MaxPresets:]
	}
	return true
}

// RemovePreset deletes a preset by ID.
func (s *AppState) RemovePreset(id string) {
	out := make([]Preset, 0, len(s.Presets))
	for _, p := range s.Presets {
		if p.ID != id {
			out = append(out, p)
		}
	}
	s.Presets = out
}

// LoadState reads ~/.config/zentao-tui/state.json or returns defaults if absent.
func LoadState() (*AppState, error) {
	data, err := os.ReadFile(StatePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaultAppState(), nil
		}
		return defaultAppState(), err
	}
	st := defaultAppState()
	if err := json.Unmarshal(data, st); err != nil {
		return defaultAppState(), err
	}
	if st.Accounts == nil {
		st.Accounts = make(map[string]*AccountState)
	}
	if len(st.Presets) == 0 {
		st.Presets = DefaultPresets()
	}
	if st.LastDispatch.TargetMode == "" || st.LastDispatch.TargetMode == "existing" {
		st.LastDispatch.TargetMode = "new"
	}
	if st.LastDispatch.SpawnLayout == "" {
		st.LastDispatch.SpawnLayout = "right"
	}
	return st, nil
}

// SaveState atomically persists state.json with 0600 permissions.
func SaveState(st *AppState) error {
	if st == nil {
		return nil
	}
	if err := os.MkdirAll(HomeDir(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dest := StatePath()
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
