package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

var (
	colorPrimary = lipgloss.AdaptiveColor{Light: "#2563EB", Dark: "#60A5FA"}
	colorTask    = lipgloss.AdaptiveColor{Light: "#2563EB", Dark: "#60A5FA"}
	colorBug     = lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	colorStory   = lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#C084FC"}
	colorWarn    = lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FBBF24"}
	colorDanger  = lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	colorSuccess = lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"}
	colorMuted   = lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#9CA3AF"}
	colorSubtle  = lipgloss.AdaptiveColor{Light: "#D1D5DB", Dark: "#374151"}
	colorText    = lipgloss.AdaptiveColor{Light: "#111827", Dark: "#F3F4F6"}
	colorSelect  = lipgloss.AdaptiveColor{Light: "#EFF6FF", Dark: "#1E293B"}

	styleHeader = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText).
			Padding(0, 1)

	styleTabActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(colorPrimary).
			Padding(0, 1)

	styleTabInactive = lipgloss.NewStyle().
				Foreground(colorMuted).
				Padding(0, 1)

	styleFilterChip = lipgloss.NewStyle().
			Foreground(colorWarn).
			Bold(true)

	stylePaneBorder = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorSubtle)

	stylePaneFocused = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorPrimary)

	styleRowSelected = lipgloss.NewStyle().
				Background(colorSelect).
				Bold(true)

	styleTaskBadge  = lipgloss.NewStyle().Foreground(colorTask).Bold(true)
	styleBugBadge   = lipgloss.NewStyle().Foreground(colorBug).Bold(true)
	styleStoryBadge = lipgloss.NewStyle().Foreground(colorStory).Bold(true)

	styleOverdue  = lipgloss.NewStyle().Foreground(colorDanger).Bold(true)
	styleDueSoon  = lipgloss.NewStyle().Foreground(colorWarn).Bold(true)
	styleWarn     = lipgloss.NewStyle().Foreground(colorWarn).Bold(true)
	styleSuccess  = lipgloss.NewStyle().Foreground(colorSuccess).Bold(true)
	styleMuted    = lipgloss.NewStyle().Foreground(colorMuted)
	styleDanger   = lipgloss.NewStyle().Foreground(colorDanger).Bold(true)
	styleSection  = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true)
	styleFlagged  = lipgloss.NewStyle().Foreground(colorWarn).Bold(true)
	styleChecked  = lipgloss.NewStyle().Foreground(colorSuccess).Bold(true)
	styleP1       = lipgloss.NewStyle().Foreground(colorDanger).Bold(true)
	styleP2       = lipgloss.NewStyle().Foreground(colorWarn).Bold(true)

	styleModalBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorPrimary).
			Padding(1, 2)

	styleStatusBar = lipgloss.NewStyle().
			Foreground(colorMuted).
			Padding(0, 1)

	styleToastOK = lipgloss.NewStyle().
			Foreground(colorSuccess).
			Bold(true).
			Padding(0, 1)

	styleToastErr = lipgloss.NewStyle().
			Foreground(colorDanger).
			Bold(true).
			Padding(0, 1)
)

// truncWidth truncates a string cleanly by visual terminal cell width (handles CJK wide runes).
func truncWidth(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, "\n", " ")
	if runewidth.StringWidth(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	return runewidth.Truncate(s, maxWidth, "…")
}

// padWidth right-pads or truncates a string to an exact terminal cell width.
func padWidth(s string, width int) string {
	t := truncWidth(s, width)
	w := runewidth.StringWidth(t)
	if w < width {
		return t + strings.Repeat(" ", width-w)
	}
	return t
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
