package httpui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
)

// Destinations from the settings: the options each Radarr and Sonarr has
// (a service that doesn't answer said so), a destination added, changed
// and removed; a folder and a profile of two services, a folder or a
// profile the service doesn't have, and an index that isn't refused.
func TestDestinations(t *testing.T) {
	arr := func(folder string, profiles string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v3/rootfolder":
				w.Write([]byte(`[{"path":"` + folder + `"}]`))
			case "/api/v3/qualityprofile":
				w.Write([]byte(profiles))
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()
	cfg := config.Config{Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", Name: "Movies", URL: arr("/movies", `[{"id":1,"name":"HD"},{"id":4,"name":"4K"}]`), APIKey: "k"},
		{ID: "sonarr-1", Type: "sonarr", Name: "Series", URL: arr("/tv", `[{"id":2,"name":"Any"}]`), APIKey: "k"},
		{ID: "radarr-2", Type: "radarr", Name: "Away", URL: downURL, APIKey: "k"},
	}}
	server := &Server{inv: inventory.New(cfg, nil)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/destinations/options", server.destinationOptions)
	mux.HandleFunc("POST /api/destinations", server.destinationSave)
	mux.HandleFunc("PUT /api/destinations/{index}", server.destinationSave)
	mux.HandleFunc("DELETE /api/destinations/{index}", server.destinationRemove)
	do := func(method, path, body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}

	code, body := do("GET", "/api/destinations/options", "")
	var opts struct {
		Folders, Profiles []struct{ Value, Label string }
		Unreachable       []string
		Current           *destinationForm
	}
	json.Unmarshal([]byte(body), &opts)
	if code != 200 || len(opts.Folders) != 2 || len(opts.Profiles) != 3 || len(opts.Unreachable) != 1 || opts.Unreachable[0] != "Away" || opts.Current != nil {
		t.Fatalf("options: %d %s", code, body)
	}
	if opts.Folders[0].Value != "radarr-1|/movies" || !strings.Contains(opts.Folders[0].Label, "Movies") {
		t.Errorf("a folder: %+v", opts.Folders[0])
	}

	for name, in := range map[string]string{
		"two services":      `{"folder":"radarr-1|/movies","profile":"sonarr-1|2"}`,
		"no such folder":    `{"folder":"radarr-1|/elsewhere","profile":"radarr-1|1"}`,
		"no such profile":   `{"folder":"radarr-1|/movies","profile":"radarr-1|9"}`,
		"no profile":        `{"folder":"radarr-1|/movies","profile":"radarr-1|"}`,
		"a service not arr": `{"folder":"qbit|/x","profile":"qbit|1"}`,
		"unknown member":    `{"folder":"radarr-1|/movies","profile":"radarr-1|1","x":1}`,
	} {
		if code, body := do("POST", "/api/destinations", in); code != 400 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if n := len(server.inv.Config().Adding.Destinations); n != 0 {
		t.Fatalf("refused destinations kept: %d", n)
	}

	if code, body := do("POST", "/api/destinations", `{"category":"kids","folder":"radarr-1|/movies","profile":"radarr-1|4"}`); code/100 != 2 {
		t.Fatalf("add: %d %s", code, body)
	}
	d := server.inv.Config().Adding.Destinations
	if len(d) != 1 || d[0] != (config.Destination{Category: "kids", ServiceID: "radarr-1", RootFolder: "/movies", QualityProfileID: 4}) {
		t.Fatalf("added: %+v", d)
	}
	if code, body := do("GET", "/api/destinations/options?index=0", ""); code != 200 || !strings.Contains(body, `"profile":"radarr-1|4"`) {
		t.Errorf("options of 0: %d %s", code, body)
	}
	if code, body := do("PUT", "/api/destinations/0", `{"folder":"sonarr-1|/tv","profile":"sonarr-1|2"}`); code/100 != 2 {
		t.Fatalf("change: %d %s", code, body)
	}
	if d := server.inv.Config().Adding.Destinations; len(d) != 1 || d[0].ServiceID != "sonarr-1" || d[0].Category != "" {
		t.Errorf("changed: %+v", d)
	}
	for _, index := range []string{"1", "-1", "x", "01x"} {
		if code, _ := do("PUT", "/api/destinations/"+index, `{"folder":"sonarr-1|/tv","profile":"sonarr-1|2"}`); code != 404 {
			t.Errorf("PUT %s: %d", index, code)
		}
		if code, _ := do("DELETE", "/api/destinations/"+index, ""); code != 404 {
			t.Errorf("DELETE %s: %d", index, code)
		}
		if code, _ := do("GET", "/api/destinations/options?index="+index, ""); code != 404 {
			t.Errorf("options %s: %d", index, code)
		}
	}
	if code, body := do("DELETE", "/api/destinations/0", ""); code/100 != 2 {
		t.Fatalf("remove: %d %s", code, body)
	}
	if d := server.inv.Config().Adding.Destinations; len(d) != 0 {
		t.Errorf("after remove: %+v", d)
	}
}
