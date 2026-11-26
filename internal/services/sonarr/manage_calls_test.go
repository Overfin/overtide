package sonarr

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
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

func (f *fakeSonarr) monitoredEpisodes() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int
	for _, e := range f.episodes {
		if e.Monitored {
			out = append(out, e.ID)
		}
	}
	sort.Ints(out)
	return out
}

// A series' monitoring read, then the series taken (nothing for Sonarr to
// grab on its own, the series still monitored), then put back exactly:
// the series, its new seasons, each season, the episodes monitored then
// and only those; a season it didn't have then left as it is.
func TestTakeAndRestoreMonitoring(t *testing.T) {
	c, f := sonarrWith(t)
	m, err := c.ReadMonitoring(5)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Monitored || m.MonitorNewItems != "all" || !m.Seasons[1] || m.Seasons[2] || !slices.Equal(m.Episodes, []int{11, 21}) {
		t.Fatalf("read: %+v", m)
	}
	if err := c.TakeSeries(5); err != nil {
		t.Fatal(err)
	}
	if f.series["monitored"] != true || f.series["monitorNewItems"] != "none" || f.seasonMonitored(1) != false || f.series["qualityProfileId"] != float64(3) {
		t.Errorf("taken: %v", f.series)
	}
	var taken Title
	b, _ := json.Marshal(f.series)
	json.Unmarshal(b, &taken)
	if !taken.Taken() {
		t.Error("a taken series isn't Taken")
	}

	// Meanwhile: other episodes monitored, a season 3 added.
	f.mu.Lock()
	f.episodes[0].Monitored, f.episodes[1].Monitored = false, true
	f.series["seasons"] = append(f.series["seasons"].([]any), map[string]any{"seasonNumber": 3, "monitored": true})
	f.mu.Unlock()
	f.took()
	if err := c.RestoreMonitoring(5, m); err != nil {
		t.Fatal(err)
	}
	if f.series["monitorNewItems"] != "all" || f.seasonMonitored(1) != true || f.seasonMonitored(2) != false || f.seasonMonitored(3) != true {
		t.Errorf("restored series: %v", f.series)
	}
	if got := f.monitoredEpisodes(); !slices.Equal(got, []int{11, 21}) {
		t.Errorf("restored episodes: %v", got)
	}
	// One call to monitor, one to stop: nothing else touched.
	monitorCalls := 0
	for _, call := range f.took() {
		if strings.HasPrefix(call, "PUT /api/v3/episode/monitor") {
			monitorCalls++
		}
	}
	if monitorCalls != 2 {
		t.Errorf("monitor calls: %d", monitorCalls)
	}
	// Already as read: no episode call.
	c.RestoreMonitoring(5, m)
	for _, call := range f.took() {
		if strings.HasPrefix(call, "PUT /api/v3/episode/monitor") {
			t.Errorf("a call with nothing to change: %s", call)
		}
	}
}

// Taken: no season monitored and new ones not to be.
func TestTaken(t *testing.T) {
	var s Title
	json.Unmarshal([]byte(`{"monitorNewItems":"none","seasons":[{"seasonNumber":1,"monitored":false}]}`), &s)
	if !s.Taken() {
		t.Error("taken: not")
	}
	json.Unmarshal([]byte(`{"monitorNewItems":"none","seasons":[{"seasonNumber":1,"monitored":true}]}`), &s)
	if s.Taken() {
		t.Error("a season monitored: taken")
	}
	json.Unmarshal([]byte(`{"monitorNewItems":"all","seasons":[]}`), &s)
	if s.Taken() {
		t.Error("new seasons monitored: taken")
	}
}

// From a series' history: the episodes whose file was deleted since a
// date (an upgrade aside); and when the latest season pack each episode
// was imported from was grabbed.
func TestHistoryReadings(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC) }
	events := []HistoryEvent{
		{EpisodeID: 1, EventType: "episodeFileDeleted", Date: day(10), Data: map[string]string{"reason": "Manual"}},
		{EpisodeID: 2, EventType: "episodeFileDeleted", Date: day(10), Data: map[string]string{"reason": "upgrade"}},
		{EpisodeID: 3, EventType: "episodeFileDeleted", Date: day(1)},
		{EpisodeID: 4, EventType: "grabbed", Date: day(5)},
		// Pack A, grabbed on the 3rd; pack B on the 8th; a single, C.
		{EventType: "grabbed", DownloadID: "A", Date: day(3), Data: map[string]string{"releaseType": "SeasonPack"}},
		{EventType: "grabbed", DownloadID: "B", Date: day(8), Data: map[string]string{"releaseType": "seasonpack"}},
		{EventType: "grabbed", DownloadID: "C", Date: day(9), Data: map[string]string{"releaseType": "SingleEpisode"}},
		{EpisodeID: 1, EventType: "downloadFolderImported", DownloadID: "A"},
		{EpisodeID: 1, EventType: "downloadFolderImported", DownloadID: "B"},
		{EpisodeID: 2, EventType: "downloadFolderImported", DownloadID: "A"},
		{EpisodeID: 3, EventType: "downloadFolderImported", DownloadID: "C"},
	}
	if got := DeletedSince(events, day(5)); len(got) != 1 || !got[1] {
		t.Errorf("deleted: %v", got)
	}
	packs := PacksImported(events)
	if len(packs) != 2 || !packs[1].Equal(day(8)) || !packs[2].Equal(day(3)) {
		t.Errorf("packs: %v", packs)
	}
}

// The cutoff list by season, each once, page after page; leaving
// downloads in the client; the queue's episodes; which naming styles
// Jellyfin reads.
func TestCutoffQueueAndNaming(t *testing.T) {
	c, f := sonarrWith(t)
	f.extra = func(r *http.Request) (int, string, bool) {
		switch r.URL.Path {
		case "/api/v3/wanted/cutoff":
			if r.URL.Query().Get("page") == "1" {
				var recs []string
				for i := 0; i < 1000; i++ {
					recs = append(recs, fmt.Sprintf(`{"seriesId":5,"seasonNumber":%d}`, i%2+1))
				}
				return 200, `{"totalRecords":1001,"records":[` + strings.Join(recs, ",") + `]}`, true
			}
			return 200, `{"totalRecords":1001,"records":[{"seriesId":6,"seasonNumber":1}]}`, true
		case "/api/v3/queue/details":
			return 200, `[{"id":1,"episodeId":11},{"id":2,"episodeId":21}]`, true
		case "/api/v3/queue/bulk":
			return 200, `{}`, true
		}
		return 0, "", false
	}
	got, err := c.BelowCutoff()
	if err != nil || !slices.Equal(got, []SeasonRef{{5, 1}, {5, 2}, {6, 1}}) {
		t.Errorf("below cutoff: %v %v", got, err)
	}
	if q, err := c.QueuedEpisodes(); err != nil || len(q) != 2 || !q[11] || !q[21] {
		t.Errorf("queued: %v %v", q, err)
	}
	f.took()
	if err := c.ForgetDownloads([]int{1, 2}); err != nil {
		t.Fatal(err)
	}
	calls := f.took()
	if len(calls) != 1 || !strings.Contains(calls[0], "removeFromClient=false") || !strings.Contains(calls[0], "blocklist=false") {
		t.Errorf("forget: %v", calls)
	}
	for style, readable := range map[int]bool{0: false, 1: false, 2: true, 3: true, 4: false, 5: true} {
		if ReadableMultiEpisode(style) != readable {
			t.Errorf("style %d: %v", style, !readable)
		}
	}
}

// A series' quality profile ranked from its least preferred: a group's
// qualities share its rank; a season's files' qualities.
func TestQualities(t *testing.T) {
	c, f := sonarrWith(t)
	f.extra = func(r *http.Request) (int, string, bool) {
		switch r.URL.Path {
		case "/api/v3/qualityprofile/3":
			return 200, `{"items":[{"quality":{"id":1}},{"items":[{"quality":{"id":4}},{"quality":{"id":9}}]},{"quality":{"id":7}}]}`, true
		case "/api/v3/episodefile":
			return 200, `[{"seasonNumber":1,"quality":{"quality":{"id":4}}},{"seasonNumber":2,"quality":{"quality":{"id":7}}},{"seasonNumber":1,"quality":{"quality":{"id":1}}}]`, true
		}
		return 0, "", false
	}
	ranks, err := c.QualityRanks(5)
	if err != nil || len(ranks) != 4 || ranks[1] != 0 || ranks[4] != 1 || ranks[9] != 1 || ranks[7] != 2 {
		t.Errorf("ranks: %v %v", ranks, err)
	}
	if q, err := c.SeasonQualities(5, 1); err != nil || !slices.Equal(q, []int{4, 1}) {
		t.Errorf("season 1: %v %v", q, err)
	}
}
