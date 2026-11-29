// Package arrfake is a Radarr and a Sonarr for tests.
package arrfake

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Arrs is a Radarr and a Sonarr in one server (/radarr, /sonarr),
// answering their tags, and each film and series by its ID.
type Arrs struct {
	mu     sync.Mutex
	Now    time.Time
	Tags   map[string]map[int]string // per app
	Films  map[int]map[string]any
	Series map[int]map[string]any
}

// New is an empty Radarr and Sonarr, at now.
func New(now time.Time) *Arrs {
	return &Arrs{Now: now, Tags: map[string]map[int]string{"radarr": {}, "sonarr": {}},
		Films: map[int]map[string]any{}, Series: map[int]map[string]any{}}
}

// TagID is the ID of the app's tag, made if need be.
func (f *Arrs) TagID(app, label string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, l := range f.Tags[app] {
		if l == label {
			return id
		}
	}
	id := len(f.Tags[app]) + 1
	f.Tags[app][id] = label
	return id
}

func (f *Arrs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	app, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	write := func(v any) { json.NewEncoder(w).Encode(v) }
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch {
	case path == "/api/v3/tag":
		var out []map[string]any
		for id, label := range f.Tags[app] {
			out = append(out, map[string]any{"id": id, "label": label})
		}
		write(out)
	case strings.HasPrefix(path, "/api/v3/movie/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v3/movie/"))
		write(f.Films[id])
	case strings.HasPrefix(path, "/api/v3/series/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v3/series/"))
		write(f.Series[id])
	default:
		write(map[string]any{})
	}
}

// AddSeries adds a series to Sonarr, with those tags.
func (f *Arrs) AddSeries(id int, tags []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Series[id] = map[string]any{"id": id, "title": "Series " + strconv.Itoa(id), "tags": tags}
}

// Day is midnight UTC of a 2006-01-02 date.
func Day(s string) *time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return &t
}
