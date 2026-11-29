package store

import (
	"path/filepath"
	"testing"
)

// A database from before keeps removed titles' values in history: opening
// it drops that column, and its events read as before.
func TestOpenDropsPlanValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "overtide.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec(`ALTER TABLE history_events ADD COLUMN plan_value REAL NOT NULL DEFAULT 0`); err != nil {
		t.Fatal(err)
	}
	if err := db.exec(`INSERT INTO history_events(event_type,status,created_at,plan_value) VALUES('removal','success','2026-11-01T00:00:00Z',42)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if found, err := db.hasColumn("history_events", "plan_value"); err != nil || found {
		t.Fatalf("plan_value still there: %v, %v", found, err)
	}
	events, err := db.HistoryEvents(10)
	if err != nil || len(events) != 1 || events[0].Status != "success" {
		t.Fatalf("history: %+v, %v", events, err)
	}
}
