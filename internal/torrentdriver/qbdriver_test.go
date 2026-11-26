package torrentdriver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/model"
)

// qBittorrent through its driver: named "qBittorrent" unless told; a
// torrent it no longer has, the driver's ErrNotFound; its files and the
// folder they're relative to; its health; the paths it holds or another
// torrent does.
func TestQBittorrentDriver(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/torrents/info":
			if h := r.URL.Query().Get("hashes"); h == "gone" {
				w.Write([]byte(`[]`))
				return
			}
			w.Write([]byte(`[{"hash":"aa","name":"Film","save_path":"/d","content_path":"/d/Film"}]`))
		case "/api/v2/torrents/files":
			w.Write([]byte(`[{"index":0,"name":"Film/film.mkv","size":100,"progress":1}]`))
		case "/api/v2/transfer/info":
			w.Write([]byte(`{"connection_status":"connected"}`))
		case "/api/v2/app/version":
			w.Write([]byte(`v5.1.2`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	if QBittorrent("", srv.URL, "", "", "k").Name() != "qBittorrent" || QBittorrent("Seedbox", srv.URL, "", "", "k").Name() != "Seedbox" {
		t.Error("names")
	}
	d := QBittorrent("qb", srv.URL, "", "", "k").WithContext(context.Background())
	if _, err := d.Detail("gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("gone: %v", err)
	}
	tor, err := d.Detail("aa")
	if err != nil || tor.ContentPath != "/d/Film" {
		t.Fatalf("detail: %+v %v", tor, err)
	}
	files, err := d.Files(map[string]model.Torrent{"aa": tor})
	if err != nil || len(files["aa"]) != 1 || files["aa"][0].Name != "Film/film.mkv" || files["aa"][0].Size != 100 {
		t.Fatalf("files: %+v %v", files, err)
	}
	if root := FileRoot(tor, files["aa"]); root != "/d" {
		t.Errorf("their folder: %q", root)
	}
	healthy, ok := d.(interface {
		Health() (string, string, error)
	})
	if !ok {
		t.Fatal("no health")
	}
	if version, state, err := healthy.Health(); err != nil || !strings.Contains(version, "5.1.2") || state != "connected" {
		t.Errorf("health: %q %q %v", version, state, err)
	}
	if err := d.NotClaimed([]string{"/d/Film/film.mkv"}); err == nil {
		t.Error("a held file not claimed")
	}
	if err := d.NotClaimed([]string{"/d/Other/x.mkv"}); err != nil {
		t.Errorf("a free file: %v", err)
	}
	if got, err := d.ClaimedByOthers([]string{"/d/Film/film.mkv"}, map[string]bool{"aa": true}); err != nil || len(got) != 0 {
		t.Errorf("only its own: %v %v", got, err)
	}
}
