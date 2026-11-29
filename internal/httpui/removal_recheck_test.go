package httpui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/overfin/overtide/internal/cleanup"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/removal"
	"github.com/overfin/overtide/internal/store"
)

// filmFixture is a film in Radarr, its file on disk, and one fake answering
// for Radarr and qBittorrent: it records every change asked of them.
type filmFixture struct {
	server    *Server
	database  *store.Store
	dir       string
	moviePath string
	ref       model.MediaFileRef
	mu        sync.Mutex
	changes   []string
	// torrents is what qBittorrent's torrents/info answers now.
	torrents string
}

// newFilmFixture publishes the film, with links more paths hardlinked to
// its file that Overtide doesn't know, and torrents (their file at the
// film's own path).
func newFilmFixture(t *testing.T, links int, torrents []model.Torrent) *filmFixture {
	t.Helper()
	f := &filmFixture{dir: t.TempDir(), torrents: "[]"}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s"})
			w.Write([]byte("Ok."))
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path == "/api/v2/torrents/delete" {
			f.changes = append(f.changes, r.Method+" "+r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/torrents/info":
			w.Write([]byte(f.torrents))
		case "/api/v2/torrents/files":
			w.Write([]byte(`[{"index":0,"name":"movie.mkv","size":4,"progress":1}]`))
		default:
			w.Write([]byte("[]"))
		}
	}))
	t.Cleanup(fake.Close)
	f.moviePath = filepath.Join(f.dir, "movie.mkv")
	if err := os.WriteFile(f.moviePath, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range links {
		if err := os.Link(f.moviePath, filepath.Join(f.dir, fmt.Sprintf("crossseed-%d.mkv", i))); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Lstat(f.moviePath)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	file := model.File{Path: f.moviePath, SizeBytes: 4, Exists: true, IdentityKnown: true, Device: uint64(st.Dev), Inode: st.Ino, Links: uint64(st.Nlink)}
	f.database, err = store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.database.Close() })
	f.ref = model.MediaFileRef{ServiceID: "radarr-1", ServiceName: "Movies", MediaType: model.Movie, MediaID: 1, Source: "radarr", SourceFileID: 10, Path: f.moviePath}
	var torrentRefs []model.TorrentFileRef
	media := model.Media{Type: model.Movie, SourceID: 1, Title: "Test Movie", ServiceID: "radarr-1", ServiceName: "Movies"}
	for _, torrent := range torrents {
		torrentRefs = append(torrentRefs, model.TorrentFileRef{ServiceID: torrent.ServiceID, Client: torrent.Client, Hash: torrent.Hash, Path: f.moviePath})
		media.Torrents = append(media.Torrents, torrent)
	}
	if err := f.database.PublishReconciliation(1, []model.File{file}, []model.MediaFileRef{f.ref}, torrentRefs, nil, torrents, []model.Media{media}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Removal: config.RemovalConfig{DryRun: false}, Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", Name: "Movies", URL: fake.URL, APIKey: "k"},
		{ID: "qbittorrent-1", Type: "qbittorrent", Name: "Downloader", URL: fake.URL},
	}}
	f.server = &Server{inv: inventory.New(cfg, f.database)}
	return f
}

// form is the film's removal, its file selected, and the given torrents.
func (f *filmFixture) form(torrents ...string) url.Values {
	form := url.Values{"kind": {"media"}, "media_type": {"movie"}, "media_id": {"1"}, "service_id": {"radarr-1"}, "managed_file": {managedFileKey(f.ref)}}
	for _, key := range torrents {
		form.Add("torrent", key)
	}
	return form
}

// run executes form as the scheduler would, and answers its status code
// and body.
func (f *filmFixture) run(t *testing.T, form url.Values) (int, string) {
	t.Helper()
	r := &http.Request{Method: http.MethodPost, Form: form, Header: http.Header{"X-Overtide-Overlay": {"1"}}}
	w := httptest.NewRecorder()
	f.server.executeRemovalNowContext(w, r, context.Background())
	return w.Code, w.Body.String()
}

func (f *filmFixture) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.changes)
}

func (f *filmFixture) fileStays(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(f.moviePath); err != nil {
		t.Errorf("the film's file went: %v", err)
	}
	if changes := f.asked(); len(changes) > 0 {
		t.Errorf("Radarr or qBittorrent were asked: %q", changes)
	}
}

// A cross-seed tool hardlinked the film's file since the plan: removed, the
// film would go and its space stay. It's refused, Radarr never asked.
func TestCleanupRefusedWhenItFreesLessThanPlanned(t *testing.T) {
	f := newFilmFixture(t, 1, nil)
	form := scheduledRemovalCommand{Form: f.form(), Cleanup: true, PlannedBytes: 4}.runForm()
	code, body := f.run(t, form)
	if code != http.StatusConflict || !strings.Contains(body, "Changed since the plan") || !strings.Contains(body, "frees 0.0 B now, 4.0 B when planned") {
		t.Fatalf("%d %s", code, body)
	}
	f.fileStays(t)
}

func TestCleanupStillFrees(t *testing.T) {
	planned := func(n int64) url.Values {
		return scheduledRemovalCommand{Form: url.Values{}, Cleanup: true, PlannedBytes: n}.runForm()
	}
	for _, c := range []struct {
		planned, now int64
		ok           bool
	}{{100, 100, true}, {100, 95, true}, {100, 89, false}, {100, 0, false}, {0, 0, true}, {100, 150, true}} {
		err := cleanupStillFrees(planned(c.planned), removal.RemovalPlan{ReclaimableBytes: c.now})
		if (err == nil) != c.ok {
			t.Errorf("planned %d, frees %d now: %v", c.planned, c.now, err)
		}
	}
}

// A torrent at the very path of the film's file, not ticked: the file is
// kept for it, the removal refused rather than deleting it from under the
// torrent through Radarr.
func TestLibraryFileStaysForATorrentAtItsPath(t *testing.T) {
	const hash = "abababababababababababababababababababab"
	f := newFilmFixture(t, 0, []model.Torrent{{Hash: hash, Name: "In Place", ServiceID: "qbittorrent-1", Client: "Downloader", AssociationStatus: model.TorrentCurrent, Progress: 1}})
	code, body := f.run(t, f.form())
	if code != http.StatusConflict || !strings.Contains(body, "The library's file stays") || !strings.Contains(body, "In Place uses it") {
		t.Fatalf("%d %s", code, body)
	}
	f.fileStays(t)
}

// A torrent qBittorrent started at the film's path since the last refresh:
// asked just before, it keeps the file too.
func TestLibraryFileStaysForATorrentStartedSince(t *testing.T) {
	f := newFilmFixture(t, 0, nil)
	f.torrents = fmt.Sprintf(`[{"hash":"cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd","name":"movie.mkv","save_path":%q,"content_path":%q,"progress":1}]`, f.dir, f.moviePath)
	code, body := f.run(t, f.form())
	if code != http.StatusConflict || !strings.Contains(body, "a torrent not being removed uses it now") {
		t.Fatalf("%d %s", code, body)
	}
	f.fileStays(t)
}

// The season that carried the pack wasn't removed: the next one of its
// group is skipped, as removing it would free nothing while the pack holds
// its files. Once the first is done, it goes on.
func TestGroupMemberSkippedWhenThePackStays(t *testing.T) {
	f := newFilmFixture(t, 0, nil)
	first, err := f.database.SaveHistoryEvent(store.HistoryEvent{EventType: "removal", Status: "failed", RequestedLabel: "Show season 1"})
	if err != nil {
		t.Fatal(err)
	}
	form := scheduledRemovalCommand{Form: f.form(), Cleanup: true, After: []int64{first}}.runForm()
	code, body := f.run(t, form)
	if code != http.StatusConflict || !strings.Contains(body, "Skipped: it goes with Show season 1") {
		t.Fatalf("%d %s", code, body)
	}
	f.fileStays(t)

	if err := f.database.UpdateHistoryEvent(store.HistoryEvent{ID: first, EventType: "removal", Status: "success", RequestedLabel: "Show season 1"}); err != nil {
		t.Fatal(err)
	}
	if _, body := f.run(t, form); strings.Contains(body, "Skipped") {
		t.Errorf("skipped after the first was done: %s", body)
	}
}

// Two titles a pack backs are queued as one group: the one carrying the
// pack first, the other after it; when one can't be admitted, neither is.
func TestQueueCleanupChainsAGroup(t *testing.T) {
	server, database := newTestServerWithRemovalTask(t)
	pack := model.Torrent{Hash: "oldhash", Name: "Old Release", ServiceID: "qbittorrent-1"}
	film := func(id int, torrents ...model.Torrent) cleanup.Action {
		return cleanup.Action{Kind: cleanup.HardlinkedBundle, ReclaimableBytes: int64(10 * id), Media: model.Media{Type: model.Movie, SourceID: id, ServiceID: "radarr-1", Title: "Test Movie"}, Torrents: torrents}
	}
	gone, carrier := film(2), film(1, pack)
	gone.Together, carrier.Together = []string{cleanup.ActionKey(carrier)}, []string{cleanup.ActionKey(gone)}
	if err := server.queueCleanup(removalGroups([]cleanup.Action{gone, carrier})[0], config.Config{}, automaticCause); err == nil {
		t.Fatal("a group with a title gone was queued")
	}
	if events, _ := database.HistoryEvents(10); len(events) != 0 {
		t.Fatalf("queued part of the group: %+v", events)
	}

	// The same title twice stands in for two seasons of one series.
	second := film(1)
	second.Season, second.Together = &model.Season{Number: 2}, []string{cleanup.ActionKey(carrier)}
	carrier.Together = []string{cleanup.ActionKey(second)}
	groups := removalGroups([]cleanup.Action{second, carrier})
	if len(groups) != 1 || len(groups[0]) != 2 || len(groups[0][0].Torrents) != 1 {
		t.Fatalf("groups: %+v", groups)
	}
	second.Season = nil // formForAction keeps a season's own files only
	if err := server.queueCleanup([]cleanup.Action{carrier, second}, config.Config{}, automaticCause); err != nil {
		t.Fatal(err)
	}
	events, err := database.HistoryEvents(10)
	if err != nil || len(events) != 2 {
		t.Fatalf("history: %+v, %v", events, err)
	}
	commands := map[int64]scheduledRemovalCommand{}
	for _, event := range events {
		var queued queuedRemovalPayload
		if err := json.Unmarshal(event.Payload, &queued); err != nil {
			t.Fatal(err)
		}
		commands[event.ID] = queued.Command
	}
	firstID, secondID := min(events[0].ID, events[1].ID), max(events[0].ID, events[1].ID)
	if got := commands[firstID]; len(got.After) != 0 || got.Form.Get("torrent") == "" || got.PlannedBytes != 10 {
		t.Errorf("first: %+v", got)
	}
	if got := commands[secondID]; !slices.Equal(got.After, []int64{firstID}) || got.Form.Get("torrent") != "" {
		t.Errorf("second: %+v", got)
	}
	form := commands[secondID].runForm()
	if !slices.Equal(form[formAfter], []string{fmt.Sprint(firstID)}) || form.Get(formPlanned) != "10" {
		t.Errorf("run form: %v", form)
	}
}

// A browser's form can't carry the scheduler's group and planned fields.
func TestRunFormSetsGroupFieldsFromTheCommand(t *testing.T) {
	form := scheduledRemovalCommand{Form: url.Values{formAfter: {"7"}, formPlanned: {"1"}}}.runForm()
	if len(form[formAfter]) != 0 || form.Get(formPlanned) != "" {
		t.Errorf("kept the browser's: %v", form)
	}
}

// Space a filesystem frees a while after the delete (ZFS) counts as long
// as it shows within the rechecks: no pause.
func TestFreedSpaceShowingLate(t *testing.T) {
	inv := newTestInventoryWithReconciledState(t)
	dir := t.TempDir()
	reads := 0
	server := &Server{inv: inv, freedRecheck: 1, freeSpace: func(string) (uint64, error) {
		reads++
		if reads < 5 {
			return 0, nil
		}
		return 2000, nil
	}}
	if lines := server.checkFreed(context.Background(), []diskFree{{Path: dir, Planned: 2000, Before: 0}}, "Film"); len(lines) != 0 {
		t.Fatalf("paused though the space came on read %d: %q", reads, lines)
	}
	if _, paused := server.autoRemovalPause(dir); paused {
		t.Fatal("paused")
	}
}

// A removal that didn't free half of what it planned, read twice, pauses
// automatic removal on its disk; one that did doesn't.
func TestAutomaticRemovalPausedWhenTheDiskDoesNotGain(t *testing.T) {
	inv := newTestInventoryWithReconciledState(t)
	dir := t.TempDir()
	free := map[string]uint64{dir: 1000}
	reads := 0
	server := &Server{inv: inv, freedRecheck: 1, freeSpace: func(path string) (uint64, error) {
		reads++
		return free[path], nil
	}}
	if lines := server.checkFreed(context.Background(), []diskFree{{Path: dir, Planned: 2000, Before: 0}}, "Film"); len(lines) != 0 {
		t.Fatalf("paused after freeing half: %q", lines)
	}
	if _, paused := server.autoRemovalPause(dir); paused {
		t.Fatal("paused")
	}
	reads = 0
	lines := server.checkFreed(context.Background(), []diskFree{{Path: dir, Planned: 2000, Before: 900}}, "Film")
	if len(lines) != 1 || reads != 1+freedRechecks {
		t.Fatalf("lines %q after %d reads", lines, reads)
	}
	pause, paused := server.autoRemovalPause(dir)
	if !paused || !strings.Contains(pause.Reason, "Film freed 100.0 B of the 2.0 KiB planned") || time.Until(pause.Until) < autoRemovalPause-time.Minute {
		t.Fatalf("pause: %+v %v", pause, paused)
	}
	info, _ := os.Stat(dir)
	plan := removal.RemovalPlan{DeviceImpacts: []removal.DeviceImpact{{Device: uint64(info.Sys().(*syscall.Stat_t).Dev), Bytes: 10}}}
	devices := []inventory.StorageDevice{{RepresentativePath: dir}}
	if err := server.autoRemovalPausedFor(plan, devices); err == nil || !strings.Contains(err.Error(), "Film freed") {
		t.Errorf("a removal on the paused disk: %v", err)
	}
	view := deviceJSON(deviceView{Storage: devices[0], Pause: &pause}, false)
	if view.AutoRemovalPausedUntil.IsZero() || view.AutoRemovalPauseReason == "" {
		t.Errorf("the Storage page doesn't show it: %+v", view)
	}
	if err := server.liftAutoRemovalPause(dir); err != nil {
		t.Fatal(err)
	}
	if err := server.autoRemovalPausedFor(plan, devices); err != nil {
		t.Errorf("still paused once lifted: %v", err)
	}
}

// A pause ends by itself after its time.
func TestAutomaticRemovalPauseEnds(t *testing.T) {
	server := &Server{inv: newTestInventoryWithReconciledState(t)}
	dir := t.TempDir()
	if err := server.pauseAutoRemoval(dir, time.Now().Add(-time.Minute), "old"); err != nil {
		t.Fatal(err)
	}
	if _, paused := server.autoRemovalPause(dir); paused {
		t.Error("an expired pause holds")
	}
}

// Only removals freeing enough on a known disk are measured.
func TestDisksBefore(t *testing.T) {
	dir := t.TempDir()
	info, _ := os.Stat(dir)
	dev := uint64(info.Sys().(*syscall.Stat_t).Dev)
	server := &Server{freeSpace: func(string) (uint64, error) { return 5, nil }}
	plan := removal.RemovalPlan{DeviceImpacts: []removal.DeviceImpact{{Device: dev, Bytes: minMeasuredBytes}, {Device: dev + 1, Bytes: minMeasuredBytes}}}
	got := server.disksBefore(plan, []inventory.StorageDevice{{RepresentativePath: dir}})
	if len(got) != 1 || got[0] != (diskFree{Path: dir, Planned: minMeasuredBytes, Before: 5}) {
		t.Errorf("got %+v", got)
	}
	plan.DeviceImpacts[0].Bytes = minMeasuredBytes - 1
	if got := server.disksBefore(plan, []inventory.StorageDevice{{RepresentativePath: dir}}); len(got) != 0 {
		t.Errorf("a small removal measured: %+v", got)
	}
	// A sparse download: big, but taking little on the disk.
	plan.DeviceImpacts[0] = removal.DeviceImpact{Device: dev, Bytes: 4 * minMeasuredBytes, AllocatedBytes: 4096}
	if got := server.disksBefore(plan, []inventory.StorageDevice{{RepresentativePath: dir}}); len(got) != 0 {
		t.Errorf("a sparse file measured by its size: %+v", got)
	}
}
