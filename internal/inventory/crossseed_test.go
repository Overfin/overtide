package inventory

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/store"
)

func file(path string, inode, links uint64, size int64) model.File {
	return model.File{Path: path, SizeBytes: size, Exists: true, IdentityKnown: true, Device: 1, Inode: inode, Links: links}
}

// A superseded torrent and its cross-seed share their file: each alone
// frees nothing, the two together free it.
func TestShareGroupOfLoneTorrents(t *testing.T) {
	files := []model.File{file("/dl/a.mkv", 10, 2, 1000), file("/xs/a.mkv", 10, 2, 1000)}
	refs := []model.TorrentFileRef{{Hash: "AAA", Path: "/dl/a.mkv"}, {Hash: "BBB", Path: "/xs/a.mkv"}}
	torrents := []model.Torrent{
		{Hash: "AAA", AssociationStatus: model.TorrentSuperseded},
		{Hash: "BBB", AssociationStatus: model.TorrentUnassociated},
	}
	applyTorrentFileEstimates(torrents, files, refs)
	applyTorrentMediaHardlinks(torrents, nil, files, nil, refs)
	for _, tr := range torrents {
		if tr.ReclaimableBytes != 0 || len(tr.SharesFilesWith) != 1 || !tr.GroupReclaimableKnown || tr.GroupReclaimableBytes != 1000 {
			t.Fatalf("%s: %+v", tr.Hash, tr)
		}
	}
	if torrents[1].AssociationStatus != model.TorrentUnassociated {
		t.Fatalf("a lone group stays lone: %+v", torrents[1])
	}
}

// A cross-seed of a torrent that backs a title joins that title's bundle.
func TestCrossSeedOfCurrentTorrentJoinsItsTitle(t *testing.T) {
	files := []model.File{
		file("/media/Film/film.mkv", 20, 3, 5000),
		file("/dl/film.mkv", 20, 3, 5000),
		file("/xs/film.mkv", 20, 3, 5000),
	}
	torrentRefs := []model.TorrentFileRef{{Hash: "cur", Path: "/dl/film.mkv"}, {Hash: "xs", Path: "/xs/film.mkv"}}
	mediaRefs := []model.MediaFileRef{{MediaType: model.Movie, ServiceID: "r1", MediaID: 7, Path: "/media/Film/film.mkv"}}
	media := []model.Media{{Type: model.Movie, ServiceID: "r1", SourceID: 7, Title: "Film"}}
	torrents := []model.Torrent{
		{Hash: "cur", AssociationStatus: model.TorrentCurrent, MediaItems: []model.MediaRef{{Type: model.Movie, ServiceID: "r1", SourceID: 7}}},
		{Hash: "xs", AssociationStatus: model.TorrentUnassociated},
	}
	applyTorrentFileEstimates(torrents, files, torrentRefs)
	applyTorrentMediaHardlinks(torrents, media, files, mediaRefs, torrentRefs)
	xs := torrents[1]
	if xs.AssociationStatus != model.TorrentCurrent || len(xs.HardlinkedMediaItems) != 1 {
		t.Fatalf("the cross-seed should back the title too: %+v", xs)
	}
	applyMediaBundleEstimates(media, torrents, files, mediaRefs, torrentRefs)
	if !media[0].BundleReclaimableKnown || media[0].BundleReclaimableBytes != 5000 {
		t.Fatalf("the title's bundle should free the file with both torrents: %+v", media[0])
	}
}

// Files reconciled and gone: the torrent takes no space.
func TestTorrentWithFilesGone(t *testing.T) {
	files := []model.File{{Path: "/dl/gone.mkv", Exists: false}}
	refs := []model.TorrentFileRef{{Hash: "gone", Path: "/dl/gone.mkv"}}
	torrents := []model.Torrent{{Hash: "gone", SizeBytes: 2000, Progress: 1, AssociationStatus: model.TorrentSuperseded}}
	applyTorrentFileEstimates(torrents, files, refs)
	if !torrents[0].FilesMissing || torrents[0].ReclaimableBytes != 0 || torrents[0].StorageError != "" {
		t.Fatalf("%+v", torrents[0])
	}
}

// A download not done has no files to miss at its final path: nothing yet,
// or its data in qBittorrent's folder for incomplete downloads. Only
// qBittorrent saying its files are missing counts then.
func TestDownloadUnderWayIsNotMissingItsFiles(t *testing.T) {
	files := []model.File{{Path: "/dl/new.mkv", Exists: false}}
	refs := []model.TorrentFileRef{{Hash: "new", Path: "/dl/new.mkv"}, {Hash: "half", Path: "/dl/new.mkv"}, {Hash: "lost", Path: "/dl/new.mkv"}}
	torrents := []model.Torrent{
		{Hash: "new", SizeBytes: 2000, State: "stalledDL", AssociationStatus: model.TorrentCurrent},
		{Hash: "half", SizeBytes: 2000, Progress: 0.5, State: "downloading", AssociationStatus: model.TorrentCurrent},
		{Hash: "lost", SizeBytes: 2000, Progress: 0.5, State: "missingFiles", AssociationStatus: model.TorrentCurrent},
	}
	applyTorrentFileEstimates(torrents, files, refs)
	if torrents[0].FilesMissing || torrents[1].FilesMissing || !torrents[2].FilesMissing {
		t.Fatalf("new %t, half %t, lost %t", torrents[0].FilesMissing, torrents[1].FilesMissing, torrents[2].FilesMissing)
	}
}

// Under a reachable root, a torrent file the walk didn't find is recorded
// as missing; one under a root that isn't reachable isn't judged.
func TestMissingTorrentFiles(t *testing.T) {
	root := t.TempDir()
	refs := []model.TorrentFileRef{
		{Hash: "a", Path: filepath.Join(root, "gone.mkv")},
		{Hash: "b", Path: filepath.Join(root, "found.mkv")},
		{Hash: "c", Path: "/nowhere/elsewhere.mkv"},
	}
	found := map[string]bool{filepath.Join(root, "found.mkv"): true}
	missing := missingTorrentFiles(refs, found, []storageRoot{{Path: root}, {Path: "/nowhere"}})
	if len(missing) != 1 || missing[0].Path != filepath.Join(root, "gone.mkv") || missing[0].Exists {
		t.Fatalf("%#v", missing)
	}
}

// A root where the walk found nothing (an unmounted share's empty mount
// point) marks nothing missing.
func TestMissingTorrentFilesIgnoresAnEmptyRoot(t *testing.T) {
	root := t.TempDir()
	refs := []model.TorrentFileRef{{Hash: "a", Path: filepath.Join(root, "gone.mkv")}}
	if missing := missingTorrentFiles(refs, map[string]bool{}, []storageRoot{{Path: root}}); len(missing) != 0 {
		t.Fatalf("%#v", missing)
	}
}

// Before removing a torrent whose files are missing, they're checked again:
// back on disk, or under an empty root, it's left alone.
func TestFilesStillMissing(t *testing.T) {
	root := t.TempDir()
	roots := []storageRoot{{Path: root}}
	gone := filepath.Join(root, "gone.mkv")
	if got := filesStillMissing([]string{gone}, roots); !strings.Contains(got, "is it mounted") {
		t.Fatalf("empty root: %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, "other.mkv"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := filesStillMissing([]string{gone}, roots); got != "" {
		t.Fatalf("gone under a root with files: %q", got)
	}
	if err := os.WriteFile(gone, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := filesStillMissing([]string{gone}, roots); got != "its files are back on disk" {
		t.Fatalf("back: %q", got)
	}
}

// The same torrent in two clients, at the same path, shares its file with
// itself in the other: each names the other by client and hash. Its copy
// in a third client, at a path of its own, shares nothing.
func TestShareGroupAcrossClients(t *testing.T) {
	files := []model.File{file("/dl/a.mkv", 10, 1, 1000), file("/other/a.mkv", 11, 1, 1000)}
	refs := []model.TorrentFileRef{{ServiceID: "q1", Hash: "AAA", Path: "/dl/a.mkv"}, {ServiceID: "q2", Hash: "AAA", Path: "/dl/a.mkv"}, {ServiceID: "q3", Hash: "AAA", Path: "/other/a.mkv"}}
	torrents := []model.Torrent{
		{ServiceID: "q1", Hash: "AAA", AssociationStatus: model.TorrentUnassociated},
		{ServiceID: "q2", Hash: "AAA", AssociationStatus: model.TorrentUnassociated},
		{ServiceID: "q3", Hash: "AAA", AssociationStatus: model.TorrentUnassociated},
	}
	applyTorrentFileEstimates(torrents, files, refs)
	applyTorrentMediaHardlinks(torrents, nil, files, nil, refs)
	want := map[string][]string{"q1": {"q2|aaa"}, "q2": {"q1|aaa"}, "q3": nil}
	for _, tr := range torrents {
		got := tr.ShareKeys()
		if len(got) != len(want[tr.ServiceID]) || (len(got) == 1 && got[0] != want[tr.ServiceID][0]) {
			t.Errorf("%s shares with %v, want %v", tr.ServiceID, got, want[tr.ServiceID])
		}
		if tr.ServiceID != "q3" && (!tr.GroupReclaimableKnown || tr.GroupReclaimableBytes != 1000) {
			t.Errorf("%s: the pair frees the file together: %+v", tr.ServiceID, tr)
		}
	}
}

// What removing a torrent frees, on its page: a file another torrent uses
// at the same path stays (a removal keeps it), so it isn't counted, and
// its copy in another client at another path isn't its own.
func TestRemovingATorrentFreesOnlyWhatNoOtherUses(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	files := []model.File{file("/dl/shared.mkv", 10, 1, 1000), file("/dl/own.mkv", 11, 1, 300), file("/other/shared.mkv", 12, 1, 1000)}
	refs := []model.TorrentFileRef{
		{ServiceID: "q1", Client: "One", Hash: "aaa", FileIndex: 0, Path: "/dl/shared.mkv"}, {ServiceID: "q1", Client: "One", Hash: "aaa", FileIndex: 1, Path: "/dl/own.mkv"},
		{ServiceID: "q2", Client: "Two", Hash: "aaa", Path: "/dl/shared.mkv"},
		{ServiceID: "q3", Client: "Three", Hash: "aaa", Path: "/other/shared.mkv"},
	}
	torrents := []model.Torrent{{ServiceID: "q1", Client: "One", Hash: "aaa"}, {ServiceID: "q2", Client: "Two", Hash: "aaa"}, {ServiceID: "q3", Client: "Three", Hash: "aaa"}}
	if err := database.PublishReconciliation(1, files, nil, refs, nil, torrents, nil); err != nil {
		t.Fatal(err)
	}
	service := New(config.Config{}, database)
	// Named by hash alone, as one client's torrent: its own files are its.
	if err := database.PublishReconciliation(2, files[1:2], nil, refs[1:2], nil, torrents[:1], nil); err != nil {
		t.Fatal(err)
	}
	if view, _, _ := New(config.Config{}, database).TorrentStorage("", "aaa"); view.RemoveTorrent.ReclaimableBytes != 300 {
		t.Errorf("by hash alone: frees %d, want 300", view.RemoveTorrent.ReclaimableBytes)
	}
	if err := database.PublishReconciliation(3, files, nil, refs, nil, torrents, nil); err != nil {
		t.Fatal(err)
	}
	for client, want := range map[string]int64{"q1": 300, "q2": 0, "q3": 1000} {
		view, _, err := service.TorrentStorage(client, "aaa")
		if err != nil {
			t.Fatal(err)
		}
		if !view.RemoveTorrent.Known || view.RemoveTorrent.ReclaimableBytes != want {
			t.Errorf("%s frees %d (known %t), want %d", client, view.RemoveTorrent.ReclaimableBytes, view.RemoveTorrent.Known, want)
		}
	}
}

// The same torrent in two clients backing a title: the title has both,
// each in its client, not one of them taken for the other.
func TestTitleKeepsTheSameTorrentOfEachClient(t *testing.T) {
	ref := model.MediaRef{Type: model.Movie, ServiceID: "r1", SourceID: 7}
	media := []model.Media{{Type: model.Movie, ServiceID: "r1", SourceID: 7, Title: "Film"}}
	torrents := []model.Torrent{
		{ServiceID: "q1", Hash: "aaa", MediaItems: []model.MediaRef{ref}},
		{ServiceID: "q2", Hash: "aaa", MediaItems: []model.MediaRef{ref}},
	}
	projectTorrentRelations(media, torrents)
	if len(media[0].Torrents) != 2 || media[0].Torrents[0].ServiceID == media[0].Torrents[1].ServiceID {
		t.Fatalf("%+v", media[0].Torrents)
	}
}

// A removal of a torrent another client has too (the same hash) asks for a
// full reconciliation: the targeted one goes by hash, and would take the
// other client's out of the pages, its file shown unmanaged.
func TestRemovingATorrentInTwoClientsReconcilesInFull(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	torrents := []model.Torrent{{ServiceID: "q1", Client: "One", Hash: "aaa"}, {ServiceID: "q2", Client: "Two", Hash: "aaa"}, {ServiceID: "q1", Client: "One", Hash: "bbb"}}
	if err := database.PublishReconciliation(1, nil, nil, nil, nil, torrents, nil); err != nil {
		t.Fatal(err)
	}
	service := New(config.Config{}, database)
	if err := service.QueueReconciliation(ReconciliationScope{Paths: []string{"/dl/b.mkv"}, Torrents: []string{"bbb"}}); err != nil {
		t.Fatal(err)
	}
	if scope, _ := service.reconciliationScope(); scope.Full {
		t.Fatal("a torrent in one client: targeted is enough")
	}
	if err := service.QueueReconciliation(ReconciliationScope{Paths: []string{"/dl/a.mkv"}, Torrents: []string{"AAA"}}); err != nil {
		t.Fatal(err)
	}
	if scope, _ := service.reconciliationScope(); !scope.Full {
		t.Fatalf("the same torrent in two clients: %+v", scope)
	}
}

// The same torrent in another client at a path of its own is an
// independent copy: it doesn't back the title the first client's copy is
// hardlinked to, and doesn't join that title's bundle.
func TestIndependentCopyInAnotherClientIsNotTheTitles(t *testing.T) {
	film := model.MediaRef{Type: model.Movie, ServiceID: "r1", SourceID: 7}
	media := []model.Media{{Type: model.Movie, ServiceID: "r1", SourceID: 7, Title: "Film"}}
	files := []model.File{
		file("/movies/Film.mkv", 10, 2, 1000),
		file("/dl/film.mkv", 10, 2, 1000),
		{Path: "/seedbox/film.mkv", SizeBytes: 1000, Exists: true, IdentityKnown: true, Device: 2, Inode: 20, Links: 1},
	}
	mediaRefs := []model.MediaFileRef{{MediaType: model.Movie, ServiceID: "r1", MediaID: 7, Path: "/movies/Film.mkv"}}
	torrentRefs := []model.TorrentFileRef{
		{ServiceID: "q1", Hash: "aaa", Path: "/dl/film.mkv"},
		{ServiceID: "q3", Hash: "aaa", Path: "/seedbox/film.mkv"},
	}
	torrents := []model.Torrent{
		{ServiceID: "q1", Hash: "aaa", AssociationStatus: model.TorrentUnassociated},
		{ServiceID: "q3", Hash: "aaa", AssociationStatus: model.TorrentUnassociated},
	}
	applyTorrentFileEstimates(torrents, files, torrentRefs)
	applyTorrentMediaHardlinks(torrents, media, files, mediaRefs, torrentRefs)
	if torrents[0].AssociationStatus != model.TorrentCurrent || !containsMediaRef(torrents[0].HardlinkedMediaItems, film) {
		t.Fatalf("q1's copy backs the film: %+v", torrents[0])
	}
	if torrents[1].AssociationStatus == model.TorrentCurrent || len(torrents[1].MediaItems) > 0 || len(torrents[1].HardlinkedMediaItems) > 0 {
		t.Fatalf("q3's copy is taken for the film's: %+v", torrents[1])
	}
	applyMediaBundleEstimates(media, torrents, files, mediaRefs, torrentRefs)
	if !media[0].BundleReclaimableKnown || media[0].BundleReclaimableBytes != 1000 {
		t.Fatalf("the film's bundle frees %d (known %t), want 1000: q3's copy isn't in it", media[0].BundleReclaimableBytes, media[0].BundleReclaimableKnown)
	}
}

// A torrent lands on the disk of its own files, not on that of the same
// hash in another client.
func TestTorrentsByDeviceByClient(t *testing.T) {
	dir := t.TempDir()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	device := uint64(info.Sys().(*syscall.Stat_t).Dev)
	service := New(config.Config{}, nil)
	service.storageRoots = []storageRoot{{Path: dir}}
	// q1's copy is on a disk Overtide doesn't track, q3's on dir's.
	service.files = []model.File{
		{Path: "/elsewhere/film.mkv", Exists: true, IdentityKnown: true, Device: device + 1, Inode: 1, Links: 1},
		{Path: filepath.Join(dir, "film.mkv"), Exists: true, IdentityKnown: true, Device: device, Inode: 2, Links: 1},
	}
	service.torrentFileRefs = []model.TorrentFileRef{
		{ServiceID: "q1", Hash: "aaa", Path: "/elsewhere/film.mkv"},
		{ServiceID: "q3", Hash: "aaa", Path: filepath.Join(dir, "film.mkv")},
	}
	byDevice := service.TorrentsByDevice([]model.Torrent{{ServiceID: "q1", Hash: "aaa"}, {ServiceID: "q3", Hash: "aaa"}})
	if list := byDevice[dir]; len(list) != 1 || list[0].ServiceID != "q3" {
		t.Fatalf("dir's disk has q3's torrent alone: %+v", byDevice)
	}
}
