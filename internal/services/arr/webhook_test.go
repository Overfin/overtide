package arr

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The app's Connect entries: a new Webhook as the app makes one (its
// schema, found whatever its case; none, said); a field set in place or
// added, read back, nil when missing; an entry saved new (POST) or over
// its ID (PUT); its test event sent.
func TestWebhookEntries(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	schemas := `[{"implementation":"Email"},{"implementation":"webhook","fields":[{"name":"url","value":""},{"name":"method","value":1}]}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(b))
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v3/notification/schema":
			w.Write([]byte(schemas))
		case "/api/v3/notification":
			w.Write([]byte(`[{"id":3,"name":"Overtide"}]`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	c := New("Sonarr", srv.URL, "k")
	entry, err := c.WebhookSchema()
	if err != nil {
		t.Fatal(err)
	}
	SetField(entry, "url", "https://overtide.example.org/hook")
	SetField(entry, "secret", "s")
	if Field(entry, "url") != "https://overtide.example.org/hook" || Field(entry, "method") != float64(1) || Field(entry, "secret") != "s" || Field(entry, "nope") != nil {
		t.Errorf("fields: %v", entry["fields"])
	}
	calls = nil
	if err := c.SaveNotification(entry); err != nil {
		t.Fatal(err)
	}
	entry["id"] = float64(7)
	c.SaveNotification(entry)
	c.TestNotification(entry)
	if len(calls) != 3 || !strings.HasPrefix(calls[0], "POST /api/v3/notification {") || !strings.HasPrefix(calls[1], "PUT /api/v3/notification/7 ") ||
		!strings.HasPrefix(calls[2], "POST /api/v3/notification/test ") {
		t.Errorf("calls: %q", calls)
	}
	var sent map[string]any
	json.Unmarshal([]byte(strings.SplitN(calls[0], " ", 3)[2]), &sent)
	if Field(sent, "url") != "https://overtide.example.org/hook" {
		t.Errorf("saved: %v", sent)
	}
	if list, err := c.Notifications(); err != nil || len(list) != 1 || list[0]["id"] != float64(3) {
		t.Errorf("entries: %v %v", list, err)
	}
	schemas = `[{"implementation":"Email"}]`
	if _, err := c.WebhookSchema(); err == nil || !strings.Contains(err.Error(), "Sonarr has no Webhook") {
		t.Errorf("no webhook: %v", err)
	}
}

// A download given up: off the queue and the client with its data, its
// release blocklisted so a search finds another; one only removed keeps
// its release allowed. An import's size as the app writes it, 0 when it
// doesn't say.
func TestGiveUpAndSizes(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.RequestURI())
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := New("Radarr", srv.URL, "k")
	c.GiveUpQueueItem(5)
	c.RemoveQueueItem(6)
	if len(got) != 2 || got[0] != "DELETE /api/v3/queue/5?removeFromClient=true&blocklist=true&skipRedownload=false" ||
		got[1] != "DELETE /api/v3/queue/6?removeFromClient=true&blocklist=false" {
		t.Errorf("calls: %q", got)
	}
	for size, want := range map[string]int64{"1234": 1234, " 99 ": 99, "": 0, "x": 0, "-5": 0} {
		var r HistoryRecord
		r.Data.Size = size
		if r.SizeBytes() != want {
			t.Errorf("%q: %d", size, r.SizeBytes())
		}
	}
	if !c.Configured() || New("Radarr", "", "k").Configured() || c.App() != "Radarr" {
		t.Error("configured, app")
	}
}

// Health: the version, and only the failing checks (warnings, errors);
// without its checks, the version alone says it runs.
func TestHealthChecks(t *testing.T) {
	checks := `[{"type":"notice","message":"a"},{"type":"warning","message":"b"},{"type":"error","message":"c"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/status":
			w.Write([]byte(`{"version":"1.2.3"}`))
		case "/api/v1/health":
			if checks == "" {
				w.WriteHeader(500)
				return
			}
			w.Write([]byte(checks))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := New("Prowlarr", srv.URL, "k")
	v, problems, err := c.Health("v1")
	if err != nil || v != "1.2.3" || len(problems) != 2 || problems[0].Message != "b" {
		t.Errorf("health: %q %v %v", v, problems, err)
	}
	checks = ""
	if v, problems, err := c.Health("v1"); err != nil || v != "1.2.3" || problems != nil {
		t.Errorf("without checks: %q %v %v", v, problems, err)
	}
	if _, _, err := c.Health("v3"); err == nil {
		t.Error("no status: no error")
	}
}
