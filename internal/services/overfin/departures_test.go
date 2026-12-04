package overfin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// overfinApp answers one route with status and body, and keeps the
// requests' bodies.
func overfinApp(t *testing.T, path string, status *int, body *string) (*Client, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var sent []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer ofapp_k" ||
			r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		mu.Lock()
		sent = append(sent, m)
		mu.Unlock()
		w.WriteHeader(*status)
		io.WriteString(w, *body)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "ofapp_k"), func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		out := sent
		sent = nil
		return out
	}
}

// The titles planned for removal asked of Overfin: each sent by kind and
// TMDB ID (a season with its number); each comes back, held until a time
// when someone wants it; none planned, nothing asked; a key without the
// right, said so; Overfin failing, or answering nonsense, an error (the
// holds already known then stay, the rest may go: httpui.holdDepartures).
func TestDepartures(t *testing.T) {
	status, body := 200, `{"titles":[{"kind":"movie","tmdbId":"10","holdUntil":"2026-12-01T00:00:00Z"},{"kind":"season","tmdbId":"20","season":2}]}`
	c, sent := overfinApp(t, "/apps/v1/departures", &status, &body)
	two := 2
	got, err := c.Departures([]Departure{{Kind: "movie", TMDB: "10"}, {Kind: "season", TMDB: "20", Season: &two}})
	if err != nil || len(got) != 2 || !got[0].HoldUntil.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || !got[1].HoldUntil.IsZero() {
		t.Fatalf("departures: %+v %v", got, err)
	}
	s := sent()
	titles, _ := s[0]["titles"].([]any)
	first, _ := titles[0].(map[string]any)
	second, _ := titles[1].(map[string]any)
	if len(titles) != 2 || first["tmdbId"] != "10" || first["season"] != nil || first["holdUntil"] != nil || second["season"] != float64(2) {
		t.Errorf("sent: %v", s)
	}
	if got, err := c.Departures(nil); got != nil || err != nil || len(sent()) != 0 {
		t.Errorf("none planned: %v %v", got, err)
	}
	for st, want := range map[int]string{401: "What came and went", 500: "500", 404: "404"} {
		status = st
		if _, err := c.Departures([]Departure{{Kind: "movie", TMDB: "10"}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: %v", st, err)
		}
	}
	status, body = 200, `not json`
	if _, err := c.Departures([]Departure{{Kind: "movie", TMDB: "10"}}); err == nil {
		t.Error("nonsense: no error")
	}
}

// What became of a wish told to Overfin: a film or a season; not found
// with when it's tried next (in UTC); unreleased with its date; no one
// wishing for it any more, ErrNotWished; a key without the right, said so.
func TestWishStatus(t *testing.T) {
	status, body := 204, ``
	c, sent := overfinApp(t, "/apps/v1/wishes/status", &status, &body)
	next := time.Date(2026, 12, 1, 5, 0, 0, 0, time.FixedZone("x", -5*3600))
	if err := c.WishStatus(10, nil, WishNotFound, next, ""); err != nil {
		t.Fatal(err)
	}
	three := 3
	if err := c.WishStatus(20, &three, WishUnreleased, time.Time{}, "2027-03-01"); err != nil {
		t.Fatal(err)
	}
	if err := c.WishStatus(30, nil, WishDownloading, next, "2027-03-01"); err != nil {
		t.Fatal(err)
	}
	s := sent()
	if s[0]["kind"] != "movie" || s[0]["tmdbId"] != "10" || s[0]["nextTry"] != "2026-12-01T10:00:00Z" || s[0]["releaseDate"] != nil {
		t.Errorf("not found: %v", s[0])
	}
	if s[1]["kind"] != "season" || s[1]["season"] != float64(3) || s[1]["releaseDate"] != "2027-03-01" || s[1]["nextTry"] != nil {
		t.Errorf("unreleased: %v", s[1])
	}
	if s[2]["nextTry"] != nil || s[2]["releaseDate"] != nil {
		t.Errorf("downloading carries neither: %v", s[2])
	}
	status = 404
	if err := c.WishStatus(10, nil, WishDownloading, time.Time{}, ""); !errors.Is(err, ErrNotWished) {
		t.Errorf("not wished: %v", err)
	}
	status = 401
	if err := c.WishStatus(10, nil, WishDownloading, time.Time{}, ""); err == nil || !strings.Contains(err.Error(), "Wishes to fetch") {
		t.Errorf("refused key: %v", err)
	}
	if (&Client{}).Configured() || New("http://x", "").Configured() || !New("http://x", "k").Configured() {
		t.Error("configured")
	}
}

// More titles than Overfin takes at once (500) are asked in parts, the
// answers in the same order.
func TestDeparturesInParts(t *testing.T) {
	status := 200
	var body string
	c, sent := overfinApp(t, "/apps/v1/departures", &status, &body)
	titles := make([]Departure, 501)
	for i := range titles {
		titles[i] = Departure{Kind: "movie", TMDB: strconv.Itoa(i + 1)}
	}
	// The fake answers each part with its own titles, read back.
	c.hc.Transport = echoDepartures{next: c.hc.Transport}
	got, err := c.Departures(titles)
	if err != nil || len(got) != 501 || got[500].TMDB != "501" {
		t.Fatalf("%d answers, %v", len(got), err)
	}
	if s := sent(); len(s) != 2 {
		t.Errorf("%d asks, want 2", len(s))
	}
}

// echoDepartures answers a departures ask with the titles it asked about,
// after the real server has seen it.
type echoDepartures struct{ next http.RoundTripper }

func (e echoDepartures) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(b))
	if next := e.next; next != nil {
		if res, err := next.RoundTrip(r); err == nil {
			res.Body.Close()
		}
	} else if res, err := http.DefaultTransport.RoundTrip(r); err == nil {
		res.Body.Close()
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
}
