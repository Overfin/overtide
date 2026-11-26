package inventory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
)

// recorder is a service that records the requests it gets and answers
// them with answer.
type recorder struct {
	mu     sync.Mutex
	calls  []string
	answer func(r *http.Request) string
	url    string
}

func newRecorder(t *testing.T, answer func(r *http.Request) string) *recorder {
	t.Helper()
	rec := &recorder{answer: answer}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.calls = append(rec.calls, r.Method+" "+r.URL.Path)
		answer := rec.answer
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		body := "{}"
		if answer != nil {
			body = answer(r)
		}
		if body == "404" {
			w.WriteHeader(404)
			body = "{}"
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	rec.url = srv.URL
	return rec
}

func (r *recorder) set(answer func(r *http.Request) string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answer = answer
}

func (r *recorder) took() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.calls
	r.calls = nil
	return c
}

// A managed file is removed by the very instance that owns it (two
// Radarrs, two Sonarrs); without its file ID, or for an instance or an
// owner that isn't one, nothing is asked.
func TestManagedFileRemovedByItsOwner(t *testing.T) {
	r1, r2 := newRecorder(t, nil), newRecorder(t, nil)
	s1, s2 := newRecorder(t, nil), newRecorder(t, nil)
	service := New(config.Config{Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", URL: r1.url, APIKey: "k"}, {ID: "radarr-2", Type: "radarr", URL: r2.url, APIKey: "k"},
		{ID: "sonarr-1", Type: "sonarr", URL: s1.url, APIKey: "k"}, {ID: "sonarr-2", Type: "sonarr", URL: s2.url, APIKey: "k"},
	}}, nil)
	ctx := context.Background()
	if err := service.RemoveManagedFile(ctx, model.MediaFileRef{Source: "Radarr", ServiceID: "radarr-2", SourceFileID: 7}); err != nil {
		t.Fatal(err)
	}
	if err := service.RemoveManagedFile(ctx, model.MediaFileRef{Source: "sonarr", ServiceID: "sonarr-1", SourceFileID: 9}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []model.MediaFileRef{
		{Source: "radarr", ServiceID: "radarr-1"},
		{Source: "sonarr", ServiceID: "sonarr-2", SourceFileID: -1},
		{Source: "radarr", ServiceID: "radarr-9", SourceFileID: 7},
		{Source: "sonarr", ServiceID: "radarr-1", SourceFileID: 7},
		{Source: "lidarr", ServiceID: "radarr-1", SourceFileID: 7},
	} {
		if err := service.RemoveManagedFile(ctx, bad); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
	if got := r2.took(); !slices.Equal(got, []string{"DELETE /api/v3/moviefile/7"}) {
		t.Errorf("radarr-2: %v", got)
	}
	if got := s1.took(); !slices.Equal(got, []string{"DELETE /api/v3/episodefile/9"}) {
		t.Errorf("sonarr-1: %v", got)
	}
	for name, rec := range map[string]*recorder{"radarr-1": r1, "sonarr-2": s2} {
		if got := rec.took(); len(got) != 0 {
			t.Errorf("%s asked: %v", name, got)
		}
	}
}

// Kept now: the title's own instance asked, its tags read there (a keep
// tag put on since the last refresh counts).
func TestKeptNowAsksTheInstance(t *testing.T) {
	tags := func(path string) func(r *http.Request) string {
		return func(r *http.Request) string {
			switch r.URL.Path {
			case "/api/v3/tag":
				return `[{"id":1,"label":"Overtide-Keep"},{"id":2,"label":"other"}]`
			case path + "/5":
				return `{"tags":[1]}`
			case path + "/6":
				return `{"tags":[2]}`
			}
			return "404"
		}
	}
	rad, son := newRecorder(t, tags("/api/v3/movie")), newRecorder(t, tags("/api/v3/series"))
	service := New(config.Config{Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", URL: rad.url, APIKey: "k"}, {ID: "sonarr-1", Type: "sonarr", URL: son.url, APIKey: "k"},
	}}, nil)
	ctx := context.Background()
	for _, c := range []struct {
		kind    model.MediaType
		svc     string
		id      int
		kept    bool
		failing bool
	}{
		{model.Movie, "radarr-1", 5, true, false},
		{model.Movie, "radarr-1", 6, false, false},
		{model.Series, "sonarr-1", 5, true, false},
		{model.Series, "sonarr-1", 6, false, false},
		{model.Movie, "radarr-1", 404, false, true},
		{model.Movie, "sonarr-1", 5, false, true},
		{"music", "radarr-1", 5, false, true},
	} {
		kept, err := service.KeptNow(ctx, c.kind, c.svc, c.id)
		if kept != c.kept || (err != nil) != c.failing {
			t.Errorf("%s %s %d: %v %v", c.kind, c.svc, c.id, kept, err)
		}
	}
}

// Claimed by others, across every qBittorrent: of the torrent's own
// client, those not excepted; of another, any (the same hash there is
// another torrent); a client that can't say fails the whole answer; an
// unknown client, an error.
func TestClaimedAcrossClients(t *testing.T) {
	qb := func(hash string) func(r *http.Request) string {
		return func(r *http.Request) string {
			switch r.URL.Path {
			case "/api/v2/torrents/info":
				b, _ := json.Marshal([]any{map[string]any{"hash": hash, "name": "x", "save_path": "/d", "content_path": "/d/x"}})
				return string(b)
			case "/api/v2/torrents/files":
				return `[{"index":0,"name":"x/a.mkv","size":1}]`
			}
			return "{}"
		}
	}
	q1, q2 := newRecorder(t, qb("aa")), newRecorder(t, qb("aa"))
	service := New(config.Config{Services: []config.Service{
		{ID: "qbittorrent-1", Type: "qbittorrent", Name: "One", URL: q1.url, APIKey: "k"},
		{ID: "qbittorrent-2", Type: "qbittorrent", Name: "Two", URL: q2.url, APIKey: "k"},
	}}, nil)
	ctx := context.Background()
	got, err := service.TorrentPathsClaimedByOthers(ctx, "qbittorrent-1", []string{"/d/x/a.mkv"}, map[string]bool{"aa": true})
	if err != nil || !slices.Equal(got, []string{"/d/x/a.mkv"}) {
		t.Errorf("the same hash in another client: %v %v", got, err)
	}
	q2.set(func(r *http.Request) string { return `[]` }) // no torrents there
	got, err = service.TorrentPathsClaimedByOthers(ctx, "qbittorrent-1", []string{"/d/x/a.mkv"}, map[string]bool{"aa": true})
	if err != nil || len(got) != 0 {
		t.Errorf("excepted in its own client, none elsewhere: %v %v", got, err)
	}
	q2.set(func(r *http.Request) string { return "404" })
	if _, err := service.TorrentPathsClaimedByOthers(ctx, "qbittorrent-1", []string{"/d/x/a.mkv"}, nil); err == nil || !strings.Contains(err.Error(), "Two") {
		t.Errorf("a client that can't say: %v", err)
	}
	if _, err := service.TorrentPathsClaimedByOthers(ctx, "qbittorrent-9", nil, nil); err == nil {
		t.Error("an unknown client: no error")
	}
}
