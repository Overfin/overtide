package qbittorrent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"sync"
	"testing"
)

// claimServer has three torrents: "aa" in /d/new, "bb" in /d/new2 (a
// sibling with the same prefix), "cc" without a content path; each holds
// one file. It records which torrents' files were asked.
func claimServer(t *testing.T) (*Client, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/torrents/info":
			json.NewEncoder(w).Encode([]any{
				map[string]any{"hash": "AA", "name": "new", "save_path": "/d", "content_path": "/d/new"},
				map[string]any{"hash": "bb", "name": "new2", "save_path": "/d", "content_path": "/d/new2"},
				map[string]any{"hash": "cc", "name": "old", "save_path": "/d"},
			})
		case "/api/v2/torrents/files":
			h := r.URL.Query().Get("hash")
			mu.Lock()
			asked = append(asked, h)
			mu.Unlock()
			name := map[string]string{"aa": "new/a.mkv", "AA": "new/a.mkv", "bb": "new2/b.mkv", "cc": "old/c.mkv"}[h]
			json.NewEncoder(w).Encode([]any{map[string]any{"index": 0, "name": name, "size": 1}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return New("qb", srv.URL, "", "", "k"), func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), asked...)
		asked = nil
		sort.Strings(out)
		return out
	}
}

// A path no torrent holds passes; only torrents that could hold it are
// asked for their files (one without a content path always is), a
// sibling folder sharing a prefix isn't "inside"; one held, refused.
func TestNotClaimed(t *testing.T) {
	c, asked := claimServer(t)
	if err := c.VerifyPathsUnmanaged([]string{"/d/new/other.mkv"}); err != nil {
		t.Errorf("a free path: %v", err)
	}
	if got := asked(); len(got) != 2 || slices.Contains(got, "bb") {
		t.Errorf("asked for files: %v, want aa's and cc's", got)
	}
	if err := c.VerifyPathsUnmanaged([]string{"/d/new2/b.mkv"}); err == nil {
		t.Error("a held file passed")
	}
	if err := c.VerifyPathsUnmanaged([]string{"/d/old/c.mkv"}); err == nil {
		t.Error("a file of a torrent without content path passed")
	}
	if err := c.VerifyPathsUnmanaged([]string{"/d/new/../new2/b.mkv"}); err == nil {
		t.Error("a held file, written another way, passed")
	}
}

// Claimed by others: the torrents in except (case aside) left out.
func TestClaimedByOthersLeavesOutTheExcepted(t *testing.T) {
	c, _ := claimServer(t)
	got, err := c.ClaimedByOthers([]string{"/d/new/a.mkv", "/d/new2/b.mkv", "/d/free.mkv"}, map[string]bool{"aa": true})
	if err != nil || !slices.Equal(got, []string{"/d/new2/b.mkv"}) {
		t.Errorf("claimed by others: %v %v", got, err)
	}
	got, err = c.ClaimedByOthers([]string{"/d/new/a.mkv"}, nil)
	if err != nil || !slices.Equal(got, []string{"/d/new/a.mkv"}) {
		t.Errorf("with no exception: %v %v", got, err)
	}
}
