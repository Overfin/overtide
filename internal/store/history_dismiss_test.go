package store

import (
	"path/filepath"
	"testing"
)

// The operations that didn't go through in full, newest first: dry runs
// and successes aside; one dismissed needs nothing more and leaves the
// list; one that isn't there can't be.
func TestProblemsDismissed(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ids := map[string]int64{}
	for _, e := range []HistoryEvent{
		{Status: "failed", RequestedLabel: "a"},
		{Status: "partial", RequestedLabel: "b"},
		{Status: "interrupted", RequestedLabel: "c"},
		{Status: "attention", RequestedLabel: "d"},
		{Status: "success", RequestedLabel: "e"},
		{Status: "failed", DryRun: true, RequestedLabel: "f"},
	} {
		e.EventType = "removal"
		id, err := db.SaveHistoryEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		ids[e.RequestedLabel] = id
	}
	labels := func() map[string]bool {
		t.Helper()
		list, err := db.ProblemHistoryEvents()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, e := range list {
			out[e.RequestedLabel] = true
		}
		return out
	}
	if got := labels(); len(got) != 4 || got["e"] || got["f"] {
		t.Fatalf("problems: %v", got)
	}
	if err := db.DismissHistoryEvent(ids["b"]); err != nil {
		t.Fatal(err)
	}
	if got := labels(); len(got) != 3 || got["b"] {
		t.Errorf("after dismissing b: %v", got)
	}
	if e, err := db.HistoryEventByID(ids["b"]); err != nil || e.Status != "partial" {
		t.Errorf("b itself: %+v %v", e, err)
	}
	if err := db.DismissHistoryEvent(999999); err == nil {
		t.Error("dismissing what isn't: no error")
	}
}
