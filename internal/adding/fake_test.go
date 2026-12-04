package adding

import (
	"context"
	"encoding/json"
	"fmt"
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

// fake is a Radarr (/radarr), a Sonarr (/sonarr) and an Overfin
// (/overfin) in one server: what adding reads of them, and what it asks.
type fake struct {
	mu sync.Mutex
	// films and series by their ID in Radarr and Sonarr.
	films  map[int]map[string]any
	series map[int]map[string]any
	// queued: film or series IDs with a download in the queue.
	queuedFilms, queuedSeries map[int]bool
	nextID                    int
	// What Overfin answers: wishes, suggestions (its /apps/v1/titles rows),
	// what left the libraries; the wish states told.
	wishes, suggestions []map[string]any
	left                []map[string]any
	told                []map[string]any
	// held: the series (by TVDB ID) Overfin holds for a last watch.
	held map[string]bool
	// addFails: an add is made, but answered with an error (too late, say).
	addFails bool
	// webhooks: Connect entries per app.
	webhooks map[string][]map[string]any
	// calls: every call but reads, "app METHOD path".
	calls []string
}

func newFake() *fake {
	return &fake{films: map[int]map[string]any{}, series: map[int]map[string]any{}, queuedFilms: map[int]bool{}, queuedSeries: map[int]bool{}, nextID: 100, webhooks: map[string][]map[string]any{}}
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	app, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	var body map[string]any
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, app+" "+r.Method+" "+path)
	}
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	// list is every item, or those with the ID the query asks (?tmdbId=,
	// ?tvdbId=).
	list := func(m map[int]map[string]any) []map[string]any {
		out := []map[string]any{}
		for id := 0; id <= f.nextID; id++ {
			item, ok := m[id]
			if !ok {
				continue
			}
			for _, field := range []string{"tmdbId", "tvdbId"} {
				if q := r.URL.Query().Get(field); q != "" && strconv.Itoa(int(toFloat(item[field]))) != q {
					ok = false
				}
			}
			if ok {
				out = append(out, item)
			}
		}
		return out
	}
	added := func() {
		if f.addFails {
			http.Error(w, "too late", http.StatusGatewayTimeout)
			return
		}
		write(map[string]any{"id": f.nextID})
	}
	queue := func(queued map[int]bool, field string) []map[string]any {
		out := []map[string]any{}
		for id := range queued {
			out = append(out, map[string]any{"id": id, field: id, "status": "downloading"})
		}
		return out
	}
	switch {
	case app == "overfin" && path == "/apps/v1/wishes":
		write(map[string]any{"titles": f.wishes})
	case app == "overfin" && path == "/apps/v1/titles":
		write(map[string]any{"titles": f.suggestions})
	case app == "overfin" && path == "/apps/v1/history":
		write(map[string]any{"events": f.left})
	case app == "overfin" && path == "/apps/v1/departures":
		titles, _ := body["titles"].([]any)
		for _, t := range titles {
			if m, ok := t.(map[string]any); ok && f.held[fmt.Sprint(m["tvdbId"])] {
				m["holdUntil"] = "2099-01-01T00:00:00Z"
			}
		}
		write(map[string]any{"titles": titles})
	case app == "overfin" && path == "/apps/v1/wishes/status":
		f.told = append(f.told, body)
		w.WriteHeader(http.StatusNoContent)
	case path == "/api/v3/tag" && r.Method == http.MethodGet:
		write([]map[string]any{{"id": 1, "label": "overtide-added"}, {"id": 2, "label": "overtide-requested"}, {"id": 3, "label": "Overtide-Keep"}})
	case path == "/api/v3/notification" && r.Method == http.MethodGet:
		write(f.webhooks[app])
	case strings.HasPrefix(path, "/api/v3/notification/") && r.Method == http.MethodDelete:
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v3/notification/"))
		kept := []map[string]any{}
		for _, entry := range f.webhooks[app] {
			if int(entry["id"].(float64)) != id {
				kept = append(kept, entry)
			}
		}
		f.webhooks[app] = kept
	case path == "/api/v3/command":
		write(map[string]any{"id": 1})
	case app == "radarr" && path == "/api/v3/movie/lookup/tmdb":
		tmdb, _ := strconv.Atoi(r.URL.Query().Get("tmdbId"))
		write(map[string]any{"title": fmt.Sprintf("Film %d", tmdb), "year": 2020, "tmdbId": tmdb})
	case app == "radarr" && path == "/api/v3/movie" && r.Method == http.MethodGet:
		write(list(f.films))
	case app == "radarr" && path == "/api/v3/movie" && r.Method == http.MethodPost:
		f.nextID++
		body["id"] = f.nextID
		f.films[f.nextID] = body
		added()
	case app == "radarr" && strings.HasPrefix(path, "/api/v3/movie/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v3/movie/"))
		if r.Method == http.MethodPut {
			f.films[id] = body
		}
		write(f.films[id])
	case app == "radarr" && path == "/api/v3/queue/details":
		write(queue(f.queuedFilms, "movieId"))
	case app == "sonarr" && path == "/api/v3/series/lookup":
		tvdb, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Query().Get("term"), "tvdb:"))
		write([]map[string]any{{"title": fmt.Sprintf("Series %d", tvdb), "year": 2010, "tvdbId": tvdb}})
	case app == "sonarr" && path == "/api/v3/series" && r.Method == http.MethodGet:
		write(list(f.series))
	case app == "sonarr" && path == "/api/v3/series" && r.Method == http.MethodPost:
		f.nextID++
		body["id"] = f.nextID
		body["seasons"] = []any{season(1, 0, 10, true), season(2, 0, 10, true)}
		f.series[f.nextID] = body
		added()
	case app == "sonarr" && strings.HasPrefix(path, "/api/v3/series/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v3/series/"))
		switch r.Method {
		case http.MethodPut:
			f.series[id] = body
		case http.MethodDelete:
			delete(f.series, id)
		}
		write(f.series[id])
	case app == "sonarr" && path == "/api/v3/queue/details":
		write(queue(f.queuedSeries, "seriesId"))
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

// season is a season as Sonarr's series list has it.
func season(number, files, wanted int, monitored bool) map[string]any {
	return map[string]any{"seasonNumber": number, "monitored": monitored, "statistics": map[string]any{"episodeFileCount": files, "episodeCount": wanted}}
}

// took returns the calls made since the last took.
func (f *fake) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

// setSeason sets a season's files in a series.
func (f *fake) setSeason(seriesID, number, files, wanted int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seasons, _ := f.series[seriesID]["seasons"].([]any)
	for i, raw := range seasons {
		if s, _ := raw.(map[string]any); int(toFloat(s["seasonNumber"])) == number {
			seasons[i] = season(number, files, wanted, true)
		}
	}
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

func film(tmdb int, name string) map[string]any {
	return map[string]any{"kind": "movie", "name": name, "tmdbId": strconv.Itoa(tmdb)}
}

func show(tmdb, tvdb int, name string, seasons ...int) []map[string]any {
	var rows []map[string]any
	for _, n := range seasons {
		rows = append(rows, map[string]any{"kind": "season", "name": name, "tmdbId": strconv.Itoa(tmdb), "tvdbId": strconv.Itoa(tvdb), "season": n})
	}
	return rows
}

// setup is adding over the fake, in mode, at the clock's time; Radarr's
// and Sonarr's destinations set, so nothing asks for theirs.
type setup struct {
	t       *testing.T
	fake    *fake
	service *Service
	clock   time.Time
}

func newSetup(t *testing.T, mode string, change ...func(*config.Config)) *setup {
	t.Helper()
	f := newFake()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := config.Config{Services: []config.Service{
		{ID: "r", Name: "Radarr", Type: "radarr", URL: srv.URL + "/radarr", APIKey: "k"},
		{ID: "s", Name: "Sonarr", Type: "sonarr", URL: srv.URL + "/sonarr", APIKey: "k"},
		{ID: "o", Name: "Overfin", Type: "overfin", URL: srv.URL + "/overfin", APIKey: "k"},
	}}
	cfg.Overfin = config.Connection{URL: srv.URL + "/overfin", APIKey: "k"}
	cfg.Adding.Mode = mode
	cfg.Adding.Destinations = []config.Destination{
		{ServiceID: "r", RootFolder: "/data/Films", QualityProfileID: 1},
		{ServiceID: "s", RootFolder: "/data/Series", QualityProfileID: 1},
	}
	for _, c := range change {
		c(&cfg)
	}
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	s := &setup{t: t, fake: f, clock: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	s.service = New(inventory.New(cfg, database))
	s.service.now = func() time.Time { return s.clock }
	return s
}

// run is one run; it fails the test on an error.
func (s *setup) run() {
	s.t.Helper()
	if err := s.service.Run(context.Background()); err != nil {
		s.t.Fatalf("run: %v", err)
	}
}

// later moves the clock on.
func (s *setup) later(d time.Duration) { s.clock = s.clock.Add(d) }

// titles are the titles kept, by name.
func (s *setup) titles() map[string]Title {
	s.t.Helper()
	titles, err := s.service.load()
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string]Title{}
	for _, title := range titles {
		out[title.Name] = title
	}
	return out
}

// reconfigure is adding over the same store with the settings changed.
func (s *setup) reconfigure(change func(*config.Config)) {
	cfg := s.service.inv.Config()
	cfg.Services = slices.Clone(cfg.Services)
	cfg.Adding.Destinations = slices.Clone(cfg.Adding.Destinations)
	change(&cfg)
	s.service = New(inventory.New(cfg, s.service.inv.Store()))
	s.service.now = func() time.Time { return s.clock }
}
