package sonarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/services/arr"
)

// Adding sends the lookup back with the folder and profile, tagged, every
// season monitored, seasons to come too, and Sonarr's own search for
// what's missing; an unknown TheTVDB ID is "not found".
func TestAddingCalls(t *testing.T) {
	var added map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/series/lookup" && r.URL.Query().Get("term") == "tvdb:81189":
			_, _ = w.Write([]byte(`[{"title":"Breaking Bad","year":2008,"tvdbId":81189,"seasons":[{"seasonNumber":1,"monitored":false}]}]`))
		case r.URL.Path == "/api/v3/series/lookup":
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/api/v3/series" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&added)
			_, _ = w.Write([]byte(`{"id":42}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client := New(server.URL, "key")
	lookup, err := client.LookupSeries(81189)
	if err != nil || lookup.Title != "Breaking Bad" || lookup.Year != 2008 {
		t.Fatalf("lookup: %#v %v", lookup, err)
	}
	if _, err := client.LookupSeries(1); !arr.IsNotFound(err) {
		t.Fatalf("an unknown series: %v", err)
	}
	id, err := client.AddSeries(lookup, "/data/Series", 7, 4)
	if err != nil || id != 42 {
		t.Fatalf("add: %d %v", id, err)
	}
	options, _ := added["addOptions"].(map[string]any)
	if added["rootFolderPath"] != "/data/Series" || added["qualityProfileId"] != float64(7) || added["monitored"] != true ||
		added["monitorNewItems"] != "all" || added["seasonFolder"] != true || added["tvdbId"] != float64(81189) {
		t.Fatalf("added with %#v", added)
	}
	if options["monitor"] != "all" || options["searchForMissingEpisodes"] != true || options["searchForCutoffUnmetEpisodes"] != false {
		t.Fatalf("add options: %#v", options)
	}
	if tags, _ := added["tags"].([]any); len(tags) != 1 || tags[0] != float64(4) {
		t.Fatalf("tags: %#v", added["tags"])
	}
}

// Seasons wanted of a series already there: those monitored (the others as
// they were), then each searched; the series list with each season's
// files and wanted episodes; a series removed with its files, never put
// in the import list exclusions.
func TestSeriesCalls(t *testing.T) {
	c, f := sonarrWith(t)
	f.extra = func(r *http.Request) (int, string, bool) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v3/command":
			return 201, `{"id":1}`, true
		case "GET /api/v3/series":
			return 200, `[{"id":5,"tvdbId":81189,"status":"ended","seasons":[{"seasonNumber":1,"monitored":true,"statistics":{"episodeFileCount":7,"episodeCount":7}},{"seasonNumber":2,"monitored":true,"statistics":{"episodeFileCount":2,"episodeCount":13,"nextAiring":"2027-01-01T00:00:00Z"}}]}]`, true
		case "DELETE /api/v3/series/5":
			return 200, `{}`, true
		}
		return 0, "", false
	}
	if err := c.WantSeasons(5, []int{2}); err != nil {
		t.Fatal(err)
	}
	if f.seasonMonitored(1) != true || f.seasonMonitored(2) != true {
		t.Errorf("seasons: 1 %v, 2 %v", f.seasonMonitored(1), f.seasonMonitored(2))
	}
	f.mu.Lock()
	last := f.bodies[len(f.bodies)-1]
	f.mu.Unlock()
	calls := f.took()
	if !slices.Equal(calls, []string{"GET /api/v3/series/5", "PUT /api/v3/series/5", "POST /api/v3/command"}) {
		t.Errorf("calls: %v", calls)
	}
	if last["name"] != "SeasonSearch" || last["seriesId"] != float64(5) || last["seasonNumber"] != float64(2) {
		t.Errorf("search: %v", last)
	}
	all, err := c.AllSeries()
	if err != nil || len(all) != 1 || all[0].TVDBID != 81189 || len(all[0].Seasons) != 2 ||
		all[0].Seasons[1].Statistics.Files != 2 || all[0].Seasons[1].Statistics.Wanted != 13 || all[0].Seasons[1].Statistics.NextAiring == nil {
		t.Fatalf("series: %+v %v", all, err)
	}
	f.took()
	if err := c.DeleteSeries(5); err != nil {
		t.Fatal(err)
	}
	calls = f.took()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "DELETE /api/v3/series/5?") || !strings.Contains(calls[0], "deleteFiles=true") || !strings.Contains(calls[0], "addImportListExclusion=false") {
		t.Errorf("delete: %v", calls)
	}
}
