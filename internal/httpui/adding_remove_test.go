package httpui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/adding"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/pacing"
	"github.com/overfin/overtide/internal/services/prowlarr"
)

// Taking something out of Adding's lists: what isn't there (any kind,
// even without a Sonarr) is "no longer in the list"; another kind, or a
// body that isn't a request, is refused; clearing an empty list is fine.
func TestAddingRemoveAnswers(t *testing.T) {
	server, handler := libraryServer(t, config.Config{})
	server.SetAdding(adding.New(server.inv), pacing.New(func() *prowlarr.Client { return nil }))
	post := func(path, body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	for _, body := range []string{
		`{"kind":"title","id":"movie:603"}`,
		`{"kind":"upgrade","id":"movie:603"}`,
		`{"kind":"season","id":"series:121361:1"}`,
		`{"kind":"episode","id":"series:121361:1:1"}`,
	} {
		if code, out := post("/api/adding/remove", body); code != http.StatusNotFound || !strings.Contains(out, "no longer in the list") {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	for _, body := range []string{`{"kind":"film","id":"movie:603"}`, `{"kind":""}`, `not json`, `{"kind":"title","id":"x","more":1}`} {
		if code, out := post("/api/adding/remove", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	if code, out := post("/api/adding/clear", ``); code/100 != 2 {
		t.Errorf("clearing an empty list: %d %s", code, out)
	}
}
