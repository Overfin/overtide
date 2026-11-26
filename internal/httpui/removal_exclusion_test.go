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

// A film removed for real: Radarr removes its file, the film is
// unmonitored (it isn't fetched again); with "exclude" ticked,
// the film goes to Radarr's import-list exclusions by its TMDB ID (an
// import list won't add it back), without, nothing is excluded.
func TestRemovalImportListExclusion(t *testing.T) {
	for _, exclude := range []bool{true, false} {
		var mu sync.Mutex
		var changes []string
		var excluded map[string]any
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.Method != http.MethodGet {
				changes = append(changes, r.Method+" "+r.URL.Path)
			}
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/exclusions":
				b, _ := io.ReadAll(r.Body)
				json.Unmarshal(b, &excluded)
				w.WriteHeader(http.StatusCreated)
				w.Write([]byte(`{}`))
			case r.URL.Path == "/api/v3/movie/1":
				w.Write([]byte(`{"id":1,"monitored":true,"title":"Test Movie"}`))
			default:
				w.Write([]byte(`{}`))
			}
		}))

		dir := t.TempDir()
		moviePath := filepath.Join(dir, "movie.mkv")
		os.WriteFile(moviePath, []byte("data"), 0o600)
		info, _ := os.Lstat(moviePath)
		st := info.Sys().(*syscall.Stat_t)
		file := model.File{Path: moviePath, SizeBytes: 4, Exists: true, IdentityKnown: true, Device: uint64(st.Dev), Inode: st.Ino, Links: 1}
		database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		mediaRefs := []model.MediaFileRef{{ServiceID: "radarr-1", ServiceName: "Movies", MediaType: model.Movie, MediaID: 1, Source: "radarr", SourceFileID: 10, Path: moviePath}}
		media := []model.Media{{Type: model.Movie, SourceID: 1, Title: "Test Movie", Year: 1999, TMDBID: 603, ServiceID: "radarr-1", ServiceName: "Movies"}}
		if err := database.PublishReconciliation(1, []model.File{file}, mediaRefs, nil, nil, nil, media); err != nil {
			t.Fatal(err)
		}
		cfg := config.Config{Removal: config.RemovalConfig{DryRun: false}, Services: []config.Service{
			{ID: "radarr-1", Type: "radarr", Name: "Movies", URL: fake.URL, APIKey: "k"},
		}}
		server := &Server{inv: inventory.New(cfg, database)}
		form := url.Values{"kind": {"media"}, "media_type": {"movie"}, "media_id": {"1"}, "service_id": {"radarr-1"},
			"managed_file": {managedFileKey(mediaRefs[0])}}
		if exclude {
			form.Set("exclude_movies", "1")
		}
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
		mu.Lock()
		got := strings.Join(changes, ", ")
		mu.Unlock()
		if out.Status != "success" || len(out.Errors) != 0 {
			t.Errorf("exclude=%v: %d %+v", exclude, w.Code, out)
		}
		if !strings.Contains(got, "DELETE /api/v3/moviefile/10") {
			t.Errorf("exclude=%v: the file wasn't asked of Radarr: %s", exclude, got)
		}
		if !strings.Contains(got, "PUT /api/v3/movie/1") || !strings.Contains(strings.Join(out.Results, "\n"), "movie unmonitored: 1") {
			t.Errorf("exclude=%v: the film wasn't unmonitored: %s", exclude, got)
		}
		if has := strings.Contains(got, "POST /api/v3/exclusions"); has != exclude {
			t.Errorf("exclude=%v: exclusion asked %v: %s", exclude, has, got)
		}
		if exclude && (excluded["tmdbId"] != 603.0 || excluded["movieTitle"] != "Test Movie" || excluded["movieYear"] != 1999.0) {
			t.Errorf("the exclusion sent: %v", excluded)
		}
		if exclude && !strings.Contains(strings.Join(out.Results, "\n"), "import-list exclusions: Test Movie") {
			t.Errorf("results don't say it: %q", out.Results)
		}
		database.Close()
		fake.Close()
	}
}
