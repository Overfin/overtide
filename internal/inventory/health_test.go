package inventory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/config"
)

// fakeService answers its paths with fixed bodies; any other path is 404.
func fakeService(t *testing.T, routes map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s"})
			w.Write([]byte("Ok."))
			return
		}
		body, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(body, "{") || strings.HasPrefix(body, "[") {
			w.Header().Set("Content-Type", "application/json")
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Each service's state as it says it: running with nothing failing;
// warnings with its own failing checks (info-level ones aren't problems);
// Sonarr's multi-episode style that Jellyfin can't read, said as one; a
// qBittorrent firewalled or disconnected; an Overfin too old to say its
// version, running all the same; one that doesn't answer, down; one
// not set up (no URL) not asked.
func TestCheckHealth(t *testing.T) {
	radarr := fakeService(t, map[string]string{
		"/api/v3/system/status": `{"version":"5.20.1"}`,
		"/api/v3/health":        `[{"type":"warning","message":"Indexers unavailable"},{"type":"notice","message":"Update available"}]`,
	})
	sonarr := fakeService(t, map[string]string{
		"/api/v3/system/status": `{"version":"4.0.15"}`,
		"/api/v3/health":        `[]`,
		"/api/v3/config/naming": `{"multiEpisodeStyle":0}`,
	})
	sonarrOK := fakeService(t, map[string]string{
		"/api/v3/system/status": `{"version":"4.0.15"}`,
		"/api/v3/health":        `[]`,
		"/api/v3/config/naming": `{"multiEpisodeStyle":5}`,
	})
	qbit := fakeService(t, map[string]string{
		"/api/v2/transfer/info": `{"connection_status":"firewalled"}`,
		"/api/v2/app/version":   `v5.1.2`,
	})
	qbitOff := fakeService(t, map[string]string{
		"/api/v2/transfer/info": `{"connection_status":"disconnected"}`,
	})
	overfinOld := fakeService(t, map[string]string{"/apps/v1/titles": `{"items":[]}`})
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()

	cfg := config.Config{Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", Name: "Movies", URL: radarr, APIKey: "k"},
		{ID: "sonarr-1", Type: "sonarr", Name: "Series", URL: sonarr, APIKey: "k"},
		{ID: "sonarr-2", Type: "sonarr", Name: "Anime", URL: sonarrOK, APIKey: "k"},
		{ID: "qbittorrent-1", Type: "qbittorrent", Name: "Downloader", URL: qbit},
		{ID: "qbittorrent-2", Type: "qbittorrent", Name: "Offline", URL: qbitOff},
		{ID: "overfin", Type: "overfin", Name: "Overfin", URL: overfinOld, APIKey: "ofapp_k"},
		{ID: "radarr-2", Type: "radarr", Name: "Gone", URL: downURL, APIKey: "k"},
		{ID: "radarr-3", Type: "radarr", Name: "Off", APIKey: "k"}, // no URL: not set up
	}}
	service := New(cfg, nil)
	service.CheckHealth(context.Background())
	h := service.Health()

	want := map[string]struct {
		state, version, problem string
	}{
		"radarr-1":      {StateWarnings, "5.20.1", "Indexers unavailable"},
		"sonarr-1":      {StateWarnings, "4.0.15", "Multi-episode style"},
		"sonarr-2":      {StateRunning, "4.0.15", ""},
		"qbittorrent-1": {StateWarnings, "5.1.2", "Firewalled"},
		"qbittorrent-2": {StateWarnings, "", "Disconnected"},
		"overfin":       {StateRunning, "", ""},
		"radarr-2":      {StateDown, "", ""},
	}
	for id, w := range want {
		got, ok := h[id]
		if !ok {
			t.Errorf("%s: not asked", id)
			continue
		}
		problems := strings.Join(got.Problems, " | ")
		if got.State != w.state || got.Version != w.version || (w.problem != "" && !strings.Contains(problems, w.problem)) ||
			got.CheckedAt.IsZero() {
			t.Errorf("%s: %+v, want %s %q %q", id, got, w.state, w.version, w.problem)
		}
		if w.state == StateRunning && len(got.Problems) != 0 {
			t.Errorf("%s: running with problems %q", id, problems)
		}
		if strings.Contains(problems, "Update available") {
			t.Errorf("%s: a notice taken for a problem", id)
		}
	}
	if _, asked := h["radarr-3"]; asked {
		t.Error("a disabled service was asked")
	}
}
