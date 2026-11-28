package httpui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/adding"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/store"
)

// The Adding page answers its lists empty, not null, before any run; the
// settings save the mode alone (titles a day kept), and refuse a mode that
// isn't one.
func TestAddingPageAndSettings(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	cfg := config.Config{}
	cfg.Adding.TitlesPerDay = 4
	inv := inventory.New(cfg, database)
	server := &Server{inv: inv}
	server.SetAdding(adding.New(inv))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/adding", server.addingReady(server.addingPage))
	mux.HandleFunc("GET /api/settings/adding", server.addingReady(server.addingSettings))
	mux.HandleFunc("PUT /api/settings/adding", server.addingReady(server.addingSettingsSave))
	mux.HandleFunc("POST /api/adding/skip", server.addingReady(server.addingSkip))
	mux.HandleFunc("POST /api/adding/unskip", server.addingReady(server.addingSkip))
	do := func(method, path, body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}

	code, body := do("GET", "/api/adding", "")
	var page map[string]any
	if err := json.Unmarshal([]byte(body), &page); code != 200 || err != nil {
		t.Fatalf("%d %s", code, body)
	}
	for _, list := range []string{"inProgress", "next", "done", "skipped", "days"} {
		if _, ok := page[list].([]any); !ok {
			t.Errorf("%s: %v", list, page[list])
		}
	}
	if page["mode"] != "off" || page["seriesAtOnce"] != float64(adding.SeriesAtOnce) {
		t.Errorf("page: %v", page)
	}

	if code, body := do("PUT", "/api/settings/adding", `{"mode":"dry_run"}`); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	if got := inv.Config().Adding; got.Mode != config.AddingDryRun || got.PerDay() != 4 {
		t.Fatalf("saved: %+v", got)
	}
	if code, _ := do("PUT", "/api/settings/adding", `{"mode":"sometimes"}`); code != 400 {
		t.Errorf("a wrong mode: %d", code)
	}
	code, body = do("GET", "/api/settings/adding", "")
	if code != 200 || !strings.Contains(body, `"mode":"dry_run"`) || !strings.Contains(body, `"titlesPerDay":4`) {
		t.Errorf("settings: %d %s", code, body)
	}
	// Nothing listed: nothing to skip, nothing to undo.
	if code, _ := do("POST", "/api/adding/skip", `{"id":"r|movie:1"}`); code != 404 {
		t.Errorf("skip: %d", code)
	}
	if code, _ := do("POST", "/api/adding/unskip", `{"id":"r|movie:1"}`); code != 404 {
		t.Errorf("unskip: %d", code)
	}
}
