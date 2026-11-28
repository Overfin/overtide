package radarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Adding sends the lookup back with the folder and profile, tagged,
// monitored, with Radarr's own search on add.
func TestAddingCalls(t *testing.T) {
	var added map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/movie/lookup/tmdb":
			_, _ = w.Write([]byte(`{"title":"Film","year":2026,"tmdbId":5,"images":[]}`))
		case r.URL.Path == "/api/v3/movie" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&added)
			_, _ = w.Write([]byte(`{"id":42}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client := New(server.URL, "key")

	lookup, err := client.LookupMovie(5)
	if err != nil || lookup.Title != "Film" || lookup.Year != 2026 {
		t.Fatalf("lookup: %#v %v", lookup, err)
	}
	id, err := client.AddMovie(lookup, "/data/Films", 7, 3)
	if err != nil || id != 42 {
		t.Fatalf("add: %d %v", id, err)
	}
	options, _ := added["addOptions"].(map[string]any)
	if added["rootFolderPath"] != "/data/Films" || added["qualityProfileId"] != float64(7) || added["monitored"] != true ||
		options["searchForMovie"] != true || added["minimumAvailability"] != "released" || added["title"] != "Film" || added["tmdbId"] != float64(5) {
		t.Fatalf("added with %#v", added)
	}
	if tags, _ := added["tags"].([]any); len(tags) != 1 || tags[0] != float64(3) {
		t.Fatalf("tags: %#v", added["tags"])
	}
}

// A title goes to Radarr's root folder with its quality profile; with
// several of either, Overtide doesn't pick one.
func TestDestination(t *testing.T) {
	folders := `[{"path":"/data/Films"}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/rootfolder":
			_, _ = w.Write([]byte(folders))
		case "/api/v3/qualityprofile":
			_, _ = w.Write([]byte(`[{"id":7,"name":"Default"}]`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client := New(server.URL, "key")
	if root, profile, err := client.Destination(); err != nil || root != "/data/Films" || profile != 7 {
		t.Fatalf("%q %d %v", root, profile, err)
	}
	folders = `[{"path":"/data/Films"},{"path":"/data/Other"}]`
	if _, _, err := client.Destination(); err == nil {
		t.Fatal("picked one of two root folders")
	}
}
