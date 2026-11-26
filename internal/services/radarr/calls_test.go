package radarr

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRadarr answers by "METHOD path", records each request (with its
// query) and the bodies sent.
type fakeRadarr struct {
	mu     sync.Mutex
	answer func(r *http.Request) (int, string)
	calls  []string
	bodies []map[string]any
}

func (f *fakeRadarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
	if b, _ := io.ReadAll(r.Body); len(b) > 0 {
		var m map[string]any
		json.Unmarshal(b, &m)
		f.bodies = append(f.bodies, m)
	}
	status, body := f.answer(r)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, body)
}

func (f *fakeRadarr) took() ([]string, []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, b := f.calls, f.bodies
	f.calls, f.bodies = nil, nil
	return c, b
}

func radarr(t *testing.T, answer func(r *http.Request) (int, string)) (*Client, *fakeRadarr) {
	t.Helper()
	f := &fakeRadarr{answer: answer}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return New(srv.URL, "k"), f
}

// Files asks for many films' files in chunks of 100, each film repeated
// as movieId; none asked, no request.
func TestFilesInChunks(t *testing.T) {
	c, f := radarr(t, func(r *http.Request) (int, string) {
		ids := r.URL.Query()["movieId"]
		var out []string
		for _, id := range ids {
			out = append(out, `{"id":`+id+`,"movieId":`+id+`}`)
		}
		return 200, "[" + strings.Join(out, ",") + "]"
	})
	if got, err := c.Files(nil); err != nil || got != nil {
		t.Errorf("none: %v %v", got, err)
	}
	if calls, _ := f.took(); len(calls) != 0 {
		t.Errorf("requests for none: %v", calls)
	}
	ids := make([]int, 250)
	for i := range ids {
		ids[i] = i + 1
	}
	got, err := c.Files(ids)
	if err != nil || len(got) != 250 || got[249].MovieID != 250 {
		t.Fatalf("files: %d %v", len(got), err)
	}
	calls, _ := f.took()
	if len(calls) != 3 || strings.Count(calls[0], "movieId=") != 100 || strings.Count(calls[2], "movieId=") != 50 {
		t.Errorf("requests: %d, %v", len(calls), calls)
	}
}

// Tagging a film reads it whole and saves it with the tag added, its
// other fields as they were; one tagged already isn't saved.
func TestTagMovie(t *testing.T) {
	c, f := radarr(t, func(r *http.Request) (int, string) {
		return 200, `{"id":7,"title":"Heat","tags":[1,3],"qualityProfileId":4}`
	})
	if err := c.TagMovie(7, 5); err != nil {
		t.Fatal(err)
	}
	calls, bodies := f.took()
	if !slices.Equal(calls, []string{"GET /api/v3/movie/7", "PUT /api/v3/movie/7"}) {
		t.Fatalf("calls: %v", calls)
	}
	if fmt.Sprint(bodies[0]["tags"]) != "[1 3 5]" || bodies[0]["qualityProfileId"] != float64(4) || bodies[0]["title"] != "Heat" {
		t.Errorf("saved: %v", bodies[0])
	}
	if err := c.TagMovie(7, 3); err != nil {
		t.Fatal(err)
	}
	if calls, _ := f.took(); !slices.Equal(calls, []string{"GET /api/v3/movie/7"}) {
		t.Errorf("tagged already: %v", calls)
	}
	if err := c.SetMonitored(7, false); err != nil {
		t.Fatal(err)
	}
	if _, bodies := f.took(); bodies[0]["monitored"] != false || bodies[0]["qualityProfileId"] != float64(4) {
		t.Errorf("monitored: %v", bodies)
	}
}

// The editor's calls: many films in one; none, no call.
func TestEditor(t *testing.T) {
	c, f := radarr(t, func(*http.Request) (int, string) { return 202, `{}` })
	c.EditTags(nil, 5, true)
	c.SetManyMonitored(nil, true)
	if calls, _ := f.took(); len(calls) != 0 {
		t.Errorf("calls for none: %v", calls)
	}
	if err := c.EditTags([]int{1, 2}, 5, false); err != nil {
		t.Fatal(err)
	}
	if err := c.SetManyMonitored([]int{3}, true); err != nil {
		t.Fatal(err)
	}
	calls, bodies := f.took()
	if !slices.Equal(calls, []string{"PUT /api/v3/movie/editor", "PUT /api/v3/movie/editor"}) ||
		fmt.Sprint(bodies[0]) != "map[applyTags:remove movieIds:[1 2] tags:[5]]" || fmt.Sprint(bodies[1]) != "map[monitored:true movieIds:[3]]" {
		t.Errorf("editor: %v %v", calls, bodies)
	}
}

// Below cutoff: the unmonitored films, page after page until the total;
// an empty page ends it whatever the total says.
func TestBelowCutoff(t *testing.T) {
	total := 2500
	c, f := radarr(t, func(r *http.Request) (int, string) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if r.URL.Query().Get("monitored") != "false" || r.URL.Query().Get("pageSize") != "1000" {
			return 400, ""
		}
		var recs []string
		for i := (page-1)*1000 + 1; i <= min(page*1000, total); i++ {
			recs = append(recs, fmt.Sprintf(`{"id":%d}`, i))
		}
		return 200, fmt.Sprintf(`{"totalRecords":%d,"records":[%s]}`, total, strings.Join(recs, ","))
	})
	got, err := c.BelowCutoff()
	if err != nil || len(got) != 2500 || got[2499] != 2500 {
		t.Fatalf("%d %v", len(got), err)
	}
	if calls, _ := f.took(); len(calls) != 3 {
		t.Errorf("pages: %d", len(calls))
	}
	// Says more than it has: page 2 is empty, and the end.
	c2, f2 := radarr(t, func(r *http.Request) (int, string) {
		if r.URL.Query().Get("page") == "1" {
			return 200, `{"totalRecords":5000,"records":[{"id":1}]}`
		}
		return 200, `{"totalRecords":5000,"records":[]}`
	})
	if got, err := c2.BelowCutoff(); err != nil || len(got) != 1 {
		t.Errorf("an empty page: %v %v", got, err)
	}
	if calls, _ := f2.took(); len(calls) != 2 {
		t.Errorf("pages after an empty one: %d", len(calls))
	}
}

// What the rest reads: exclusions by TMDB ID (none without one), whether
// a film has its file, the queue, a search's command, imports.
func TestReads(t *testing.T) {
	c, f := radarr(t, func(r *http.Request) (int, string) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/exclusions":
			return 200, `[{"tmdbId":42},{"tmdbId":0},{"tmdbId":7}]`
		case "GET /api/v3/movie/7":
			return 200, `{"hasFile":true}`
		case "GET /api/v3/movie/8":
			return 404, `{}`
		case "GET /api/v3/queue/details":
			return 200, `[{"id":1,"downloadId":"ABC","movieId":7,"status":"downloading","size":100,"sizeleft":40,"estimatedCompletionTime":"2026-11-26T10:00:00Z"}]`
		case "POST /api/v3/command":
			return 201, `{"id":99}`
		case "GET /api/v3/history":
			return 200, `{"totalRecords":3,"records":[
				{"id":3,"movieId":7,"downloadId":"ABC","eventType":"downloadFolderImported","date":"2026-11-25T10:00:00Z","sourceTitle":"Heat.1995","data":{"importedPath":"/films/Heat.mkv","size":"1234"}},
				{"id":2,"movieId":0,"downloadId":"DEF","eventType":"downloadFolderImported","date":"2026-11-24T10:00:00Z"},
				{"id":1,"movieId":8,"downloadId":"GHI","eventType":"downloadFolderImported","date":"2026-11-01T10:00:00Z"}]}`
		}
		return 404, ``
	})
	if ex, err := c.Exclusions(); err != nil || len(ex) != 2 || !ex[42] || !ex[7] || ex[0] {
		t.Errorf("exclusions: %v %v", ex, err)
	}
	if has, err := c.MovieHasFile(7); err != nil || !has {
		t.Errorf("has its file: %v %v", has, err)
	}
	if _, err := c.MovieHasFile(8); err == nil {
		t.Error("a film gone: no error")
	}
	q, err := c.FullQueue()
	if err != nil || len(q) != 1 || q[0].SizeLeft != 40 || q[0].EstimatedCompletion == nil || q[0].DownloadID != "ABC" {
		t.Errorf("queue: %+v %v", q, err)
	}
	f.took()
	if id, err := c.SearchMovie(7); err != nil || id != 99 {
		t.Errorf("search: %d %v", id, err)
	}
	if _, bodies := f.took(); fmt.Sprint(bodies[0]) != "map[movieIds:[7] name:MoviesSearch]" {
		t.Errorf("search command: %v", bodies)
	}
	events, newest, err := c.ImportEventsSince(time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC))
	if err != nil || len(events) != 1 || !newest.Equal(time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("imports: %+v %v %v", events, newest, err)
	}
	if e := events[0]; e.MovieID != 7 || e.DownloadID != "abc" || e.Path != "/films/Heat.mkv" || e.SizeBytes != 1234 || e.RecordID != 3 || e.SourceTitle != "Heat.1995" {
		t.Errorf("import: %+v", e)
	}
}
