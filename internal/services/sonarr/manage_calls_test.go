package sonarr

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// fakeSonarr keeps one series (ID 5) and its episodes, answers the calls
// the client makes on them, and records the others.
type fakeSonarr struct {
	mu       sync.Mutex
	series   map[string]any
	episodes []Episode
	calls    []string
	bodies   []map[string]any
	extra    func(r *http.Request) (int, string, bool)
}

func (f *fakeSonarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
	var body map[string]any
	if b, _ := io.ReadAll(r.Body); len(b) > 0 {
		json.Unmarshal(b, &body)
		f.bodies = append(f.bodies, body)
	}
	w.Header().Set("Content-Type", "application/json")
	if f.extra != nil {
		if status, out, ok := f.extra(r); ok {
			w.WriteHeader(status)
			io.WriteString(w, out)
			return
		}
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v3/series/5":
		json.NewEncoder(w).Encode(f.series)
	case "PUT /api/v3/series/5":
		f.series = body
		json.NewEncoder(w).Encode(f.series)
	case "GET /api/v3/episode":
		json.NewEncoder(w).Encode(f.episodes)
	case "PUT /api/v3/episode/monitor":
		ids, _ := body["episodeIds"].([]any)
		for _, raw := range ids {
			for i := range f.episodes {
				if f.episodes[i].ID == int(raw.(float64)) {
					f.episodes[i].Monitored = body["monitored"].(bool)
				}
			}
		}
		w.WriteHeader(202)
		io.WriteString(w, `{}`)
	default:
		w.WriteHeader(404)
		io.WriteString(w, `{}`)
	}
}

func (f *fakeSonarr) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls, f.bodies = nil, nil
	return c
}

func sonarrWith(t *testing.T) (*Client, *fakeSonarr) {
	t.Helper()
	f := &fakeSonarr{
		series: map[string]any{"id": 5, "title": "Dark", "qualityProfileId": 3, "monitored": true, "monitorNewItems": "all",
			"seasons": []any{map[string]any{"seasonNumber": 1, "monitored": true}, map[string]any{"seasonNumber": 2, "monitored": false}}},
		episodes: []Episode{{ID: 11, SeasonNumber: 1, Monitored: true}, {ID: 12, SeasonNumber: 1, Monitored: false}, {ID: 21, SeasonNumber: 2, Monitored: true}},
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return New(srv.URL, "k"), f
}

func (f *fakeSonarr) seasonMonitored(n int) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, raw := range f.series["seasons"].([]any) {
		s := raw.(map[string]any)
		if s["seasonNumber"] == float64(n) || s["seasonNumber"] == n {
			return s["monitored"]
		}
	}
	return nil
}

// Which naming styles Overfin reads as several episodes.
func TestNaming(t *testing.T) {
	for style, readable := range map[int]bool{0: true, 1: false, 2: false, 3: true, 4: true, 5: true} {
		if ReadableMultiEpisode(style) != readable {
			t.Errorf("style %d: %v", style, !readable)
		}
	}
}
