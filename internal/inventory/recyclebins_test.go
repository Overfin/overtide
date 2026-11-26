package inventory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/config"
)

// The recycle bins that stop automatic removal (removing there frees no
// space): each Radarr and Sonarr asked; one with a bin named, by app; one
// without (or only spaces) not; one that doesn't answer said in the
// error, the others' answers kept.
func TestRecycleBins(t *testing.T) {
	arr := func(bin string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v3/config/mediamanagement" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"recycleBin":"` + bin + `"}`))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()

	service := New(config.Config{Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", Name: "Movies", URL: arr("/data/recycle"), APIKey: "k"},
		{ID: "sonarr-1", Type: "sonarr", Name: "Series", URL: arr("  "), APIKey: "k"},
	}}, nil)
	bins, err := service.RecycleBins(context.Background())
	if err != nil || len(bins) != 1 || bins["Radarr"] != "/data/recycle" {
		t.Errorf("bins: %v %v", bins, err)
	}

	service = New(config.Config{Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", Name: "Movies", URL: downURL, APIKey: "k"},
		{ID: "sonarr-1", Type: "sonarr", Name: "Series", URL: arr("/tv/.recycle"), APIKey: "k"},
	}}, nil)
	bins, err = service.RecycleBins(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Radarr") || bins["Sonarr"] != "/tv/.recycle" {
		t.Errorf("one down: %v %v", bins, err)
	}
}
