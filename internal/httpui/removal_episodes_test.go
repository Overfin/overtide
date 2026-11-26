package httpui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/store"
)

// A series' files removed for real: each asked of Sonarr, then their
// episodes unmonitored in one call, each once, in order (a file holding
// two episodes gives both), so Sonarr doesn't fetch them again.
func TestRemovalUnmonitorsEpisodes(t *testing.T) {
	var mu sync.Mutex
	var changes []string
	var monitor struct {
		EpisodeIDs []int `json:"episodeIds"`
		Monitored  *bool `json:"monitored"`
	}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			changes = append(changes, r.Method+" "+r.URL.Path)
		}
		if r.Method == http.MethodPut && r.URL.Path == "/api/v3/episode/monitor" {
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &monitor)
		}
		w.Write([]byte(`{}`))
	}))
	defer fake.Close()

	dir := t.TempDir()
	file := func(name string) model.File {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("data"), 0o600)
		info, _ := os.Lstat(p)
		st := info.Sys().(*syscall.Stat_t)
		return model.File{Path: p, SizeBytes: 4, Exists: true, IdentityKnown: true, Device: uint64(st.Dev), Inode: st.Ino, Links: 1}
	}
	e1, e23 := file("S01E01.mkv"), file("S01E02-E03.mkv")
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	refs := []model.MediaFileRef{
		{ServiceID: "sonarr-1", ServiceName: "Series", MediaType: model.Series, MediaID: 7, Source: "sonarr", SourceFileID: 21, Path: e1.Path,
			Parts: []model.MediaFilePart{{Group: "Season 1", Label: "S01E01", Order: 1, SourcePartID: 103}}},
		{ServiceID: "sonarr-1", ServiceName: "Series", MediaType: model.Series, MediaID: 7, Source: "sonarr", SourceFileID: 22, Path: e23.Path,
			Parts: []model.MediaFilePart{{Group: "Season 1", Label: "S01E02", Order: 2, SourcePartID: 102}, {Group: "Season 1", Label: "S01E03", Order: 3, SourcePartID: 101}}},
	}
	media := []model.Media{{Type: model.Series, SourceID: 7, Title: "Test Series", ServiceID: "sonarr-1", ServiceName: "Series"}}
	if err := database.PublishReconciliation(1, []model.File{e1, e23}, refs, nil, nil, nil, media); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Removal: config.RemovalConfig{DryRun: false}, Services: []config.Service{
		{ID: "sonarr-1", Type: "sonarr", Name: "Series", URL: fake.URL, APIKey: "k"},
	}}
	server := &Server{inv: inventory.New(cfg, database)}
	form := url.Values{"kind": {"media"}, "media_type": {"series"}, "media_id": {"7"}, "service_id": {"sonarr-1"},
		"managed_file": {managedFileKey(refs[0]), managedFileKey(refs[1])}}
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Overtide-Overlay", "1")
	r.ParseForm()
	w := httptest.NewRecorder()
	server.executeRemovalNowContext(w, r, context.Background())
	var out struct {
		Status  string
		Results []string
		Errors  []string
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	if out.Status != "success" || !strings.Contains(strings.Join(out.Results, "\n"), "3 episode(s) unmonitored") {
		t.Fatalf("%d %+v", w.Code, out)
	}
	mu.Lock()
	defer mu.Unlock()
	got := strings.Join(changes, ", ")
	if !strings.Contains(got, "DELETE /api/v3/episodefile/21") || !strings.Contains(got, "DELETE /api/v3/episodefile/22") ||
		strings.Count(got, "PUT /api/v3/episode/monitor") != 1 {
		t.Errorf("calls: %s", got)
	}
	if len(monitor.EpisodeIDs) != 3 || monitor.EpisodeIDs[0] != 101 || monitor.EpisodeIDs[2] != 103 || monitor.Monitored == nil || *monitor.Monitored {
		t.Errorf("unmonitored: %+v", monitor)
	}
}
