package tui

import (
	"testing"
	"time"

	"github.com/big-li99/zentao-tui/internal/store"
	"github.com/big-li99/zentao-tui/internal/zentao"
)

func TestFilterAndSmartSort(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	p1, p3 := 1, 3
	cards := []zentao.Card{
		{Kind: zentao.KindTask, ID: 1, Title: "常规任务", Status: "doing", Pri: &p3},
		{Kind: zentao.KindBug, ID: 2, Title: "紧急逾期 Bug", Status: "active", Pri: &p1, Deadline: "2026-12-27"},
		{Kind: zentao.KindBug, ID: 3, Title: "已解决旧 Bug", Status: "resolved", Pri: &p1, Deadline: "2026-12-20"},
		{Kind: zentao.KindStory, ID: 4, Title: "明天到期需求", Status: "active", Pri: &p3, Deadline: "2026-12-30"},
	}
	st := &store.AccountState{
		Flags:      map[string]bool{},
		Hidden:     map[string]bool{},
		Dispatches: map[string]store.DispatchRecord{},
	}

	got := filterAndSortCards(cards, st, tabAll, filterNone, "", sortSmart, false, now)
	if len(got) != 4 {
		t.Fatalf("expected 4 cards, got %d", len(got))
	}
	// Order: overdue (2) > due soon (4) > normal (1) > terminal (3)
	if got[0].ID != 2 || got[1].ID != 4 || got[2].ID != 1 || got[3].ID != 3 {
		t.Fatalf("unexpected smart sort order: %d, %d, %d, %d", got[0].ID, got[1].ID, got[2].ID, got[3].ID)
	}

	// Search multi-keyword AND match
	searched := filterAndSortCards(cards, st, tabAll, filterNone, "逾期 #2", sortSmart, false, now)
	if len(searched) != 1 || searched[0].ID != 2 {
		t.Fatalf("expected only #2 for search, got %+v", searched)
	}
}
