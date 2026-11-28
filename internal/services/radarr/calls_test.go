package radarr

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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

// The editor's calls: many films in one; none, no call.
func TestEditor(t *testing.T) {
	c, f := radarr(t, func(*http.Request) (int, string) { return 202, `{}` })
	c.EditTags(nil, 5, true)
	if calls, _ := f.took(); len(calls) != 0 {
		t.Errorf("calls for none: %v", calls)
	}
	if err := c.EditTags([]int{1, 2}, 5, false); err != nil {
		t.Fatal(err)
	}
	calls, bodies := f.took()
	if !slices.Equal(calls, []string{"PUT /api/v3/movie/editor"}) ||
		fmt.Sprint(bodies[0]) != "map[applyTags:remove movieIds:[1 2] tags:[5]]" {
		t.Errorf("editor: %v %v", calls, bodies)
	}
}

// What the rest reads: the films, the queue, a film wanted (monitored,
// then searched), imports.
func TestReads(t *testing.T) {
	c, f := radarr(t, func(r *http.Request) (int, string) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/movie":
			return 200, `[{"id":7,"tmdbId":949,"hasFile":true,"isAvailable":true},{"id":8,"tmdbId":5,"digitalRelease":"2027-02-01T00:00:00Z","physicalRelease":"2027-01-10T00:00:00Z"}]`
		case "GET /api/v3/movie/8":
			return 200, `{"id":8,"monitored":false,"title":"Later"}`
		case "PUT /api/v3/movie/8":
			return 202, `{}`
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
	movies, err := c.Movies()
	if err != nil || len(movies) != 2 || !movies[0].HasFile || movies[0].TMDBID != 949 || movies[1].IsAvailable ||
		!movies[1].Release().Equal(time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)) || !movies[0].Release().IsZero() {
		t.Errorf("films: %+v %v", movies, err)
	}
	q, err := c.FullQueue()
	if err != nil || len(q) != 1 || q[0].SizeLeft != 40 || q[0].EstimatedCompletion == nil || q[0].DownloadID != "ABC" {
		t.Errorf("queue: %+v %v", q, err)
	}
	f.took()
	if err := c.WantMovie(8); err != nil {
		t.Errorf("want: %v", err)
	}
	if calls, bodies := f.took(); !slices.Equal(calls, []string{"GET /api/v3/movie/8", "PUT /api/v3/movie/8", "POST /api/v3/command"}) ||
		bodies[0]["monitored"] != true || bodies[0]["title"] != "Later" || fmt.Sprint(bodies[1]) != "map[movieIds:[8] name:MoviesSearch]" {
		t.Errorf("want: %v %v", calls, bodies)
	}
	events, newest, err := c.ImportEventsSince(time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC))
	if err != nil || len(events) != 1 || !newest.Equal(time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("imports: %+v %v %v", events, newest, err)
	}
	if e := events[0]; e.MovieID != 7 || e.DownloadID != "abc" || e.Path != "/films/Heat.mkv" || e.SizeBytes != 1234 || e.RecordID != 3 || e.SourceTitle != "Heat.1995" {
		t.Errorf("import: %+v", e)
	}
}
