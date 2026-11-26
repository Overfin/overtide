package httpui

import (
	"context"
	"encoding/json"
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

// A film and its release torrent, hardlinked, both chosen for removal:
// when Radarr refuses to remove the film, the torrent is kept (never
// asked of qBittorrent), and the result says why. Removing the torrent
// alone would free nothing and lose the seed.
func TestTorrentKeptWhenTheFilmStays(t *testing.T) {
	const hash = "fedcba9876543210fedcba9876543210fedcba98"
	var mu sync.Mutex
	var changes []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s"})
			w.Write([]byte("Ok."))
			return
		}
		if r.Method != http.MethodGet {
			mu.Lock()
			changes = append(changes, r.Method+" "+r.URL.Path)
			mu.Unlock()
		}
		if r.Method == http.MethodDelete {
			http.Error(w, "refused", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("[]"))
	}))
	defer fake.Close()

	dir := t.TempDir()
	moviePath, releasePath := filepath.Join(dir, "movie.mkv"), filepath.Join(dir, "release.mkv")
	if err := os.WriteFile(moviePath, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(moviePath, releasePath); err != nil {
		t.Fatal(err)
	}
	stat := func(p string) model.File {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		st := info.Sys().(*syscall.Stat_t)
		return model.File{Path: p, SizeBytes: 4, Exists: true, IdentityKnown: true, Device: uint64(st.Dev), Inode: st.Ino, Links: uint64(st.Nlink)}
	}
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mediaRefs := []model.MediaFileRef{{ServiceID: "radarr-1", ServiceName: "Movies", MediaType: model.Movie, MediaID: 1, Source: "radarr", SourceFileID: 10, Path: moviePath}}
	torrentRefs := []model.TorrentFileRef{{ServiceID: "qbittorrent-1", Client: "Downloader", Hash: hash, Path: releasePath}}
	torrents := []model.Torrent{{Hash: hash, Name: "The Release", AssociationStatus: model.TorrentCurrent, MediaHardlinkKnown: true,
		MediaHardlinked: true, ServiceID: "qbittorrent-1", Client: "Downloader", Progress: 1}}
	media := []model.Media{{Type: model.Movie, SourceID: 1, Title: "Test Movie", ServiceID: "radarr-1", ServiceName: "Movies"}}
	if err := database.PublishReconciliation(1, []model.File{stat(moviePath), stat(releasePath)}, mediaRefs, torrentRefs, nil, torrents, media); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Removal: config.RemovalConfig{DryRun: false}, Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", Name: "Movies", URL: fake.URL, APIKey: "k"},
		{ID: "qbittorrent-1", Type: "qbittorrent", Name: "Downloader", URL: fake.URL},
	}}
	server := &Server{inv: inventory.New(cfg, database)}

	form := url.Values{"kind": {"media"}, "media_type": {"movie"}, "media_id": {"1"}, "service_id": {"radarr-1"},
		"managed_file": {managedFileKey(mediaRefs[0])}, "torrent": {hash}}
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
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if out.Status != "failed" || len(out.Results) != 0 {
		t.Errorf("result: %+v", out)
	}
	if !strings.Contains(strings.Join(out.Errors, "\n"), "torrent The Release: kept, as the library's file couldn't be removed") {
		t.Errorf("errors don't say the torrent was kept: %q", out.Errors)
	}
	mu.Lock()
	for _, c := range changes {
		if strings.Contains(c, "/api/v2/torrents/") {
			t.Errorf("qBittorrent was asked: %s", c)
		}
	}
	mu.Unlock()
	for _, p := range []string{moviePath, releasePath} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s gone: %v", p, err)
		}
	}
}
