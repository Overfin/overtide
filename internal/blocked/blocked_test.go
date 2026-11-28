package blocked

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/store"
)

// arrs is a Sonarr (/sonarr) and a Radarr (/radarr): their queues, a
// series (5) and its episodes, films, a download's files; what's imported
// and forgotten.
type arrs struct {
	mu sync.Mutex
	// sonarrQueue and radarrQueue are their queue records.
	sonarrQueue, radarrQueue []map[string]any
	episodes                 []map[string]any
	episodeFiles             []map[string]any
	films                    map[int]map[string]any
	// files: a download's files as manual import lists them.
	files map[string][]map[string]any
	// imported: each import asked, "app path→episodes|film".
	imported []string
	forgot   []string
}

func (f *arrs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	app, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	var body map[string]any
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case path == "/api/v3/queue":
		if app == "sonarr" {
			write(map[string]any{"records": f.sonarrQueue})
		} else {
			write(map[string]any{"records": f.radarrQueue})
		}
	case path == "/api/v3/queue/bulk" && r.Method == http.MethodDelete:
		ids := body["ids"].([]any)
		queue := &f.sonarrQueue
		if app == "radarr" {
			queue = &f.radarrQueue
		}
		for _, id := range ids {
			*queue = slices.DeleteFunc(*queue, func(rec map[string]any) bool { return rec["id"] == id })
			f.forgot = append(f.forgot, app+" "+strconv.Itoa(int(id.(float64))))
		}
		if !strings.Contains(r.URL.RawQuery, "removeFromClient=false") || !strings.Contains(r.URL.RawQuery, "blocklist=false") {
			http.Error(w, "forgetting must keep the download", 400)
		}
	case path == "/api/v3/series/5":
		write(map[string]any{"id": 5, "title": "Show", "path": "/tv/Show", "seriesType": "standard"})
	case path == "/api/v3/episode":
		write(f.episodes)
	case path == "/api/v3/episodefile":
		write(f.episodeFiles)
	case path == "/api/v3/wanted/missing":
		var missing []map[string]any
		for _, e := range f.episodes {
			if e["hasFile"] != true {
				missing = append(missing, e)
			}
		}
		write(map[string]any{"totalRecords": len(missing), "records": missing})
	case strings.HasPrefix(path, "/api/v3/movie/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v3/movie/"))
		write(f.films[id])
	case path == "/api/v3/manualimport" && r.URL.Query().Get("folder") != "":
		write(f.files["folder:"+r.URL.Query().Get("folder")])
	case path == "/api/v3/manualimport":
		write(f.files[r.URL.Query().Get("downloadId")])
	case path == "/api/v3/command" && r.Method == http.MethodPost:
		for _, raw := range body["files"].([]any) {
			file := raw.(map[string]any)
			if app == "sonarr" {
				var ids []string
				for _, id := range file["episodeIds"].([]any) {
					ids = append(ids, strconv.Itoa(int(id.(float64))))
					for _, e := range f.episodes {
						if e["id"] == int(id.(float64)) {
							e["hasFile"] = true
						}
					}
				}
				f.imported = append(f.imported, "sonarr "+file["path"].(string)+"→"+strings.Join(ids, ",")+" "+body["importMode"].(string))
			} else {
				id := int(file["movieId"].(float64))
				f.films[id]["hasFile"] = true
				f.imported = append(f.imported, "radarr "+file["path"].(string)+"→"+strconv.Itoa(id))
			}
		}
		write(map[string]any{"id": 9})
	case strings.HasPrefix(path, "/api/v3/command/"):
		write(map[string]any{"status": "completed"})
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, 404)
	}
}

func (f *arrs) took() (imported, forgot []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	imported, forgot = f.imported, f.forgot
	f.imported, f.forgot = nil, nil
	return
}

type setup struct {
	t       *testing.T
	arrs    *arrs
	service *Service
	// torrents: each download's files as the torrent client lists them;
	// one missing isn't in the client.
	torrents map[string][]string
}

func newSetup(t *testing.T, mode string) *setup {
	t.Helper()
	f := &arrs{films: map[int]map[string]any{}, files: map[string][]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := config.Config{Services: []config.Service{
		{ID: "s", Name: "Sonarr", Type: "sonarr", URL: srv.URL + "/sonarr", APIKey: "k"},
		{ID: "r", Name: "Radarr", Type: "radarr", URL: srv.URL + "/radarr", APIKey: "k"},
	}}
	cfg.Imports.Mode = mode
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	s := &setup{t: t, arrs: f, torrents: map[string][]string{}}
	s.service = New(inventory.New(cfg, database))
	s.service.poll = time.Millisecond
	s.service.torrentFiles = func(_ context.Context, hash string) ([]string, bool, error) {
		names, ok := s.torrents[hash]
		return names, ok, nil
	}
	return s
}

func (s *setup) run() {
	s.t.Helper()
	if err := s.service.Run(context.Background()); err != nil {
		s.t.Fatalf("run: %v", err)
	}
}

// A blocked season pack: Show, S01, three episodes, E01 with its file.
func (s *setup) pack() {
	s.arrs.episodes = []map[string]any{
		{"id": 11, "seriesId": 5, "seasonNumber": 1, "episodeNumber": 1, "title": "The Beginning", "hasFile": true},
		{"id": 12, "seriesId": 5, "seasonNumber": 1, "episodeNumber": 2, "title": "The Middle", "hasFile": false},
		{"id": 13, "seriesId": 5, "seasonNumber": 1, "episodeNumber": 3, "title": "The End", "hasFile": false},
	}
	for i, ep := range []int{11, 12, 13} {
		s.arrs.sonarrQueue = append(s.arrs.sonarrQueue, map[string]any{"id": 100 + i, "downloadId": "PACK", "seriesId": 5, "episodeId": ep,
			"title": "Show.S01.1080p", "trackedDownloadState": "importBlocked"})
	}
	file := func(name string) map[string]any {
		return map[string]any{"path": "/downloads/Saison 1/" + name, "folderName": "Saison 1"}
	}
	s.arrs.files["PACK"] = []map[string]any{
		file("Show.S01E01.The.Beginning.mkv"), file("Show.S01E02.The.Middle.mkv"), file("Show.S01E03.The.End.mkv"),
		// Another series' file, in a folder of the same name.
		file("Other.S01E04.Elsewhere.mkv"),
	}
	s.torrents["PACK"] = []string{"Saison 1/Show.S01E01.The.Beginning.mkv", "Saison 1/Show.S01E02.The.Middle.mkv", "Saison 1/Show.S01E03.The.End.mkv"}
}

// The files that settle and whose episodes lack a file are imported, the
// download's own only; once nothing's left, it leaves the queue, the
// download staying in the client.
func TestSeriesSettled(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.pack()
	s.run()
	imported, forgot := s.arrs.took()
	if !slices.Equal(imported, []string{"sonarr /downloads/Saison 1/Show.S01E02.The.Middle.mkv→12 auto", "sonarr /downloads/Saison 1/Show.S01E03.The.End.mkv→13 auto"}) || len(forgot) != 0 {
		t.Fatalf("first run: %v %v", imported, forgot)
	}
	s.run()
	imported, forgot = s.arrs.took()
	if len(imported) != 0 || !slices.Equal(forgot, []string{"sonarr 100", "sonarr 101", "sonarr 102"}) {
		t.Fatalf("second run: %v %v", imported, forgot)
	}
	if w := s.service.Waiting(); len(w.Downloads) != 0 {
		t.Fatalf("waiting: %+v", w.Downloads)
	}
}

// A file nothing settles waits; the operator says which episode it is, and
// the next run imports it there. A download the client doesn't have waits,
// none of its files imported.
func TestSeriesWaitsThenChosen(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.pack()
	s.arrs.files["PACK"][2]["path"] = "/downloads/Saison 1/Show.Bonus.mkv"
	s.torrents["PACK"][2] = "Saison 1/Show.Bonus.mkv"
	s.run()
	s.arrs.took()
	w := s.service.Waiting()
	if len(w.Downloads) != 1 || len(w.Downloads[0].Files) != 1 || w.Downloads[0].Files[0].Path != "/downloads/Saison 1/Show.Bonus.mkv" || w.Downloads[0].Name != "Show" {
		t.Fatalf("waiting: %+v", w.Downloads)
	}
	if err := s.service.Choose(Choice{ServiceID: "s", DownloadID: "PACK", Files: map[string][]int{"/downloads/Saison 1/Show.Bonus.mkv": {13}}}); err != nil {
		t.Fatal(err)
	}
	s.run()
	if imported, _ := s.arrs.took(); !slices.Equal(imported, []string{"sonarr /downloads/Saison 1/Show.Bonus.mkv→13 auto"}) {
		t.Fatalf("chosen: %v", imported)
	}
	if err := s.service.Choose(Choice{ServiceID: "s", DownloadID: "NOPE", Ignore: true}); err != ErrUnknown {
		t.Fatalf("an unknown download: %v", err)
	}

	lost := newSetup(t, config.AddingOn)
	lost.pack()
	delete(lost.torrents, "PACK")
	lost.run()
	if imported, forgot := lost.arrs.took(); len(imported)+len(forgot) != 0 {
		t.Fatalf("not in the client: %v %v", imported, forgot)
	}
	if w := lost.service.Waiting(); len(w.Downloads) != 1 || !w.Downloads[0].NotInClient {
		t.Fatalf("not in the client: %+v", w.Downloads)
	}
}

// Ignored, a download leaves the queue at the next run, nothing imported.
func TestIgnore(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.pack()
	s.arrs.files["PACK"][2]["path"] = "/downloads/Saison 1/Show.Bonus.mkv"
	s.torrents["PACK"][2] = "Saison 1/Show.Bonus.mkv"
	s.run()
	s.arrs.took()
	if err := s.service.Choose(Choice{ServiceID: "s", DownloadID: "PACK", Ignore: true}); err != nil {
		t.Fatal(err)
	}
	s.run()
	if imported, forgot := s.arrs.took(); len(imported) != 0 || len(forgot) != 3 {
		t.Fatalf("ignored: %v %v", imported, forgot)
	}
}

// Dry run imports and forgets nothing, and says what it would import.
func TestDryRun(t *testing.T) {
	s := newSetup(t, config.AddingDryRun)
	s.pack()
	s.run()
	s.run()
	if imported, forgot := s.arrs.took(); len(imported)+len(forgot) != 0 {
		t.Fatalf("dry run: %v %v", imported, forgot)
	}
	w := s.service.Waiting()
	if len(w.Downloads) != 1 || len(w.Downloads[0].WouldImport) != 2 {
		t.Fatalf("dry run: %+v", w.Downloads)
	}
}

// Off, nothing is asked.
func TestOff(t *testing.T) {
	s := newSetup(t, config.AddingOff)
	s.pack()
	s.run()
	if imported, forgot := s.arrs.took(); len(imported)+len(forgot) != 0 {
		t.Fatalf("off: %v %v", imported, forgot)
	}
}

// A blocked film: its one video file goes to its film (a sample left out);
// once the film has a file, the download leaves the queue. With several
// video files, it waits for the operator to say which is the film.
func TestFilm(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.arrs.films[7] = map[string]any{"id": 7, "title": "Heat", "hasFile": false}
	s.arrs.radarrQueue = []map[string]any{{"id": 70, "downloadId": "FILM", "movieId": 7, "title": "Heat.1995.1080p", "trackedDownloadState": "importBlocked"}}
	s.arrs.files["FILM"] = []map[string]any{{"path": "/downloads/Heat/Heat.1995.mkv"}, {"path": "/downloads/Heat/sample.mkv"}, {"path": "/downloads/Heat/Heat.nfo"}}
	s.torrents["FILM"] = []string{"Heat/Heat.1995.mkv", "Heat/sample.mkv", "Heat/Heat.nfo"}
	s.run()
	if imported, _ := s.arrs.took(); !slices.Equal(imported, []string{"radarr /downloads/Heat/Heat.1995.mkv→7"}) {
		t.Fatalf("film: %v", imported)
	}
	s.run()
	if _, forgot := s.arrs.took(); !slices.Equal(forgot, []string{"radarr 70"}) {
		t.Fatalf("settled: %v", forgot)
	}

	two := newSetup(t, config.AddingOn)
	two.arrs.films[8] = map[string]any{"id": 8, "title": "Kill Bill", "hasFile": false}
	two.arrs.radarrQueue = []map[string]any{{"id": 80, "downloadId": "TWO", "movieId": 8, "title": "Kill.Bill", "trackedDownloadState": "importBlocked"}}
	two.arrs.files["TWO"] = []map[string]any{{"path": "/d/Kill.Bill.Vol1.mkv"}, {"path": "/d/Kill.Bill.Vol2.mkv"}}
	two.torrents["TWO"] = []string{"Kill.Bill.Vol1.mkv", "Kill.Bill.Vol2.mkv"}
	two.run()
	if imported, _ := two.arrs.took(); len(imported) != 0 {
		t.Fatalf("two files: %v", imported)
	}
	if w := two.service.Waiting(); len(w.Downloads) != 1 || len(w.Downloads[0].Files) != 2 {
		t.Fatalf("two files: %+v", w.Downloads)
	}
	if err := two.service.Choose(Choice{ServiceID: "r", DownloadID: "TWO", Files: map[string][]int{"/d/Kill.Bill.Vol1.mkv": {8}}}); err != nil {
		t.Fatal(err)
	}
	two.run()
	if imported, _ := two.arrs.took(); !slices.Equal(imported, []string{"radarr /d/Kill.Bill.Vol1.mkv→8"}) {
		t.Fatalf("chosen: %v", imported)
	}
}

// A file nothing settles that Sonarr says it imported already doesn't
// wait: with nothing else left, the download leaves the queue.
func TestAlreadyImported(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.pack()
	s.arrs.files["PACK"][2]["path"] = "/downloads/Saison 1/Show.Bonus.mkv"
	s.torrents["PACK"][2] = "Saison 1/Show.Bonus.mkv"
	s.arrs.sonarrQueue[0]["statusMessages"] = []any{map[string]any{"title": "Show.Bonus.mkv", "messages": []any{"Episode file already imported at 11/04/2026 06:52:01"}}}
	s.run()
	s.run()
	if _, forgot := s.arrs.took(); len(forgot) != 3 {
		t.Fatalf("forgot: %v", forgot)
	}
	if w := s.service.Waiting(); len(w.Downloads) != 0 {
		t.Fatalf("waiting: %+v", w.Downloads)
	}
}

// A file's name holds a range of episodes, or doesn't.
func TestHeldRange(t *testing.T) {
	for file, want := range map[string][3]int{
		"/d/Prison Break S04E01 & 2 (Scylla) (Breaking and Entering).mkv": {4, 1, 2},
		"/d/Show.S01E01-02.Pilot.mkv":                                     {1, 1, 2},
		"/d/Show.S01E01E02.mkv":                                           {1, 1, 2},
		"/d/Show - S02E05-E06 - Two.mkv":                                  {2, 5, 6},
		"/d/Show.S01E01.1080p.mkv":                                        {},
		"/d/Show.S01E01.2019.mkv":                                         {},
		"/d/Show.S01E03-01.mkv":                                           {},
	} {
		season, first, last, ok := heldRange(file)
		if got := [3]int{season, first, last}; ok != (want != [3]int{}) || (ok && got != want) {
			t.Errorf("%s: %v %v", file, got, ok)
		}
	}
}

// A double episode Sonarr filed as its first alone, the next without a
// file: its torrent's file is imported again with both, as a copy (the
// torrent seeds on). Not when its name holds one episode, nor in dry run.
func TestDoubleEpisode(t *testing.T) {
	for _, c := range []struct {
		name, mode string
		want       []string
	}{
		{"Show S01E01 & 2 (The Beginning) (The Middle).mkv", config.AddingOn, []string{"sonarr /downloads/Show S01E01 & 2 (The Beginning) (The Middle).mkv→11,12 copy"}},
		{"Show.S01E01.The.Beginning.mkv", config.AddingOn, nil},
		// One title, the first's: a double-length episode, not two.
		{"Show - S01E01 - E02 - The Beginning.mkv", config.AddingOn, nil},
		{"Show.S01E01-02.1080p.mkv", config.AddingOn, []string{"sonarr /downloads/Show.S01E01-02.1080p.mkv→11,12 copy"}},
		{"Show S01E01 & 2 (The Beginning) (The Middle).mkv", config.AddingDryRun, nil},
	} {
		s := newSetup(t, c.mode)
		s.arrs.episodes = []map[string]any{
			{"id": 11, "seriesId": 5, "seasonNumber": 1, "episodeNumber": 1, "title": "The Beginning", "hasFile": true, "episodeFileId": 501},
			{"id": 12, "seriesId": 5, "seasonNumber": 1, "episodeNumber": 2, "title": "The Middle", "hasFile": false},
		}
		s.arrs.episodeFiles = []map[string]any{{"id": 501, "seriesId": 5, "seasonNumber": 1, "relativePath": "Season 1/Show - S01E01 - The Beginning.mkv"}}
		s.arrs.files["folder:/downloads"] = []map[string]any{{"path": "/downloads/" + c.name, "folderName": "downloads"}}
		s.service.twins = func(paths []string) map[string]torrentTwin {
			out := map[string]torrentTwin{}
			for _, p := range paths {
				if p == "/tv/Show/Season 1/Show - S01E01 - The Beginning.mkv" {
					out[p] = torrentTwin{Path: "/downloads/" + c.name, Hash: "abc"}
				}
			}
			return out
		}
		s.run()
		if imported, _ := s.arrs.took(); !slices.Equal(imported, c.want) {
			t.Errorf("%s (%s): %v", c.name, c.mode, imported)
		}
	}
}
