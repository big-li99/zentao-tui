package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/big-li99/zentao-tui/internal/store"
	"github.com/big-li99/zentao-tui/internal/zentao"
)

type categoryTab int

const (
	tabAll categoryTab = iota
	tabTask
	tabBug
	tabStory
)

type quickFilter int

const (
	filterNone quickFilter = iota
	filterOverdue
	filterToday
	filterDispatched
	filterFlagged
)

func (f quickFilter) Label() string {
	switch f {
	case filterOverdue:
		return "逾期"
	case filterToday:
		return "今天到期"
	case filterDispatched:
		return "已派发"
	case filterFlagged:
		return "已标星"
	default:
		return "全部"
	}
}

type sortMode int

const (
	sortSmart sortMode = iota
	sortDeadline
	sortPriority
	sortID
)

func (s sortMode) Label() string {
	switch s {
	case sortDeadline:
		return "按截止"
	case sortPriority:
		return "按优先级"
	case sortID:
		return "按ID"
	default:
		return "智能排序"
	}
}

func matchesSearch(c zentao.Card, query string) bool {
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		fmt.Sprintf("#%d", c.ID),
		fmt.Sprintf("%d", c.ID),
		c.Title,
		string(c.Kind),
		zentao.KindLabel(c.Kind),
		c.Status,
		zentao.StatusLabel(c.Status),
		c.OpenedBy,
		c.AssignedTo,
		c.BelongingSummary(),
	}, " "))
	for _, tok := range strings.Fields(q) {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func filterAndSortCards(
	cards []zentao.Card,
	acctState *store.AccountState,
	tab categoryTab,
	qf quickFilter,
	query string,
	mode sortMode,
	showHidden bool,
	now time.Time,
) []zentao.Card {
	out := make([]zentao.Card, 0, len(cards))
	for _, c := range cards {
		k := c.Key()
		if !showHidden && acctState != nil && acctState.Hidden[k] {
			continue
		}
		// When a quick filter is active, show across all categories (matching dsh-zentao-panel).
		if qf == filterNone {
			switch tab {
			case tabTask:
				if c.Kind != zentao.KindTask {
					continue
				}
			case tabBug:
				if c.Kind != zentao.KindBug {
					continue
				}
			case tabStory:
				if c.Kind != zentao.KindStory {
					continue
				}
			}
		} else {
			days, hasDL := c.DeadlineDays(now)
			term := zentao.IsTerminalStatus(c.Status)
			switch qf {
			case filterOverdue:
				if term || !hasDL || days >= 0 {
					continue
				}
			case filterToday:
				if term || !hasDL || days != 0 {
					continue
				}
			case filterDispatched:
				if acctState == nil {
					continue
				}
				if _, ok := acctState.Dispatches[k]; !ok {
					continue
				}
			case filterFlagged:
				if acctState == nil || !acctState.Flags[k] {
					continue
				}
			}
		}
		if !matchesSearch(c, query) {
			continue
		}
		out = append(out, c)
	}

	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch mode {
		case sortDeadline:
			return compareDeadline(a, b, now)
		case sortPriority:
			pa, pb := priRank(a.Pri), priRank(b.Pri)
			if pa != pb {
				return pa < pb
			}
			return a.ID > b.ID
		case sortID:
			return a.ID > b.ID
		default: // sortSmart
			ra := smartRank(a, acctState, now)
			rb := smartRank(b, acctState, now)
			if ra != rb {
				return ra < rb
			}
			da, okA := a.DeadlineDays(now)
			db, okB := b.DeadlineDays(now)
			if okA && okB && da != db {
				return da < db
			}
			pa, pb := priRank(a.Pri), priRank(b.Pri)
			if pa != pb {
				return pa < pb
			}
			return a.ID > b.ID
		}
	})
	return out
}

func smartRank(c zentao.Card, st *store.AccountState, now time.Time) int {
	if zentao.IsTerminalStatus(c.Status) {
		return 90
	}
	flagged := st != nil && st.Flags[c.Key()]
	days, hasDL := c.DeadlineDays(now)
	if flagged && hasDL && days < 0 {
		return 5
	}
	if hasDL && days < 0 {
		return 10 // overdue
	}
	if flagged {
		return 15
	}
	if hasDL && days <= 3 {
		return 20 // due soon
	}
	if hasDL {
		return 30
	}
	return 40
}

func compareDeadline(a, b zentao.Card, now time.Time) bool {
	da, okA := a.DeadlineDays(now)
	db, okB := b.DeadlineDays(now)
	if okA != okB {
		return okA
	}
	if okA && da != db {
		return da < db
	}
	return a.ID > b.ID
}

func priRank(pri *int) int {
	if pri == nil || *pri <= 0 {
		return 99
	}
	return *pri
}

func formatDeadlineTag(c zentao.Card, now time.Time) (text string, style lipglossStyleKind) {
	days, ok := c.DeadlineDays(now)
	if !ok {
		return "", styleKindMuted
	}
	term := zentao.IsTerminalStatus(c.Status)
	switch {
	case days < 0:
		if term {
			return fmt.Sprintf("%s", c.Deadline[:minInt(10, len(c.Deadline))]), styleKindMuted
		}
		return fmt.Sprintf("逾期%d天", -days), styleKindOverdue
	case days == 0:
		if term {
			return "今天", styleKindMuted
		}
		return "今天", styleKindDueSoon
	case days == 1:
		return "明天", styleKindDueSoon
	case days <= 3:
		return fmt.Sprintf("%d天后", days), styleKindDueSoon
	default:
		if len(c.Deadline) >= 10 {
			return c.Deadline[5:10], styleKindMuted
		}
		return c.Deadline, styleKindMuted
	}
}

type lipglossStyleKind int

const (
	styleKindMuted lipglossStyleKind = iota
	styleKindDueSoon
	styleKindOverdue
)
