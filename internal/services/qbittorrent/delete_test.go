package qbittorrent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A delete sends one real info hash only (40 or 64 hex digits, case and
// spaces aside): "all" or a "|" list, which qBittorrent reads as every
// torrent or several, never leave; deleteFiles as asked; a refusal is a
// StatusError with its code.
func TestDeleteSendsOneHashOnly(t *testing.T) {
	var mu sync.Mutex
	var forms []string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/api/v2/torrents/delete" {
			forms = append(forms, r.PostForm.Encode()+" "+r.Header.Get("Authorization"))
			w.WriteHeader(status)
		}
	}))
	defer srv.Close()
	c := New("qb", srv.URL, "", "", "key")
	v1 := strings.Repeat("ab", 20)
	v2 := strings.Repeat("0f", 32)
	for _, bad := range []string{"all", "", v1 + "|" + v1, v1[:39], v1 + "0", strings.Repeat("g", 40), "../" + v1[:37]} {
		if err := c.Delete(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if len(forms) != 0 {
		t.Fatalf("sent: %v", forms)
	}
	if err := c.Delete(" " + strings.ToUpper(v1) + " "); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteKeepFiles(v2); err != nil {
		t.Fatal(err)
	}
	if len(forms) != 2 || forms[0] != "deleteFiles=true&hashes="+v1+" Bearer key" || forms[1] != "deleteFiles=false&hashes="+v2+" Bearer key" {
		t.Errorf("sent: %q", forms)
	}
	status = http.StatusForbidden
	err := c.Delete(v1)
	if s, ok := err.(*StatusError); !ok || s.Code != 403 {
		t.Errorf("refused: %v", err)
	}
	if err := New("qb", "", "", "", "").Delete(v1); err == nil {
		t.Error("not set up: no error")
	}
}
