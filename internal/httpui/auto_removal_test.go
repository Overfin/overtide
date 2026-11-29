package httpui

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/overfin/overtide/internal/cleanup"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/removal"
	"github.com/overfin/overtide/internal/store"
	"github.com/overfin/overtide/internal/tasks"
)

// TestActionIsUnassociatedTorrentTreatsFormerRelationshipAsKnown guards the
// distinction between "Overtide has never had any relationship for this
// torrent at all" (the case automatic removal excludes by default, since it
// may be a personal download or from an untracked service) and "this
// torrent was managed once but its relationship is now historical" — the
// same kind of provenance a Superseded torrent already relies on, not the
// unknown case this gate targets.
func TestActionIsUnassociatedTorrentTreatsFormerRelationshipAsKnown(t *testing.T) {
	cases := []struct {
		name   string
		action cleanup.Action
		want   bool
	}{
		{
			name:   "truly unassociated, no history at all",
			action: cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AssociationStatus: model.TorrentUnassociated}}},
			want:   true,
		},
		{
			// Orphaned means import provenance exists (FormerMediaItems
			// records what) but nothing proves a specific replacement — a
			// distinct, named state from Unassociated precisely so this case
			// isn't lumped in with "no relationship at all."
			name:   "orphaned: has a former media relationship, no specific replacement",
			action: cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AssociationStatus: model.TorrentOrphaned, FormerMediaItems: []model.MediaRef{{Title: "Old Show"}}}}},
			want:   false,
		},
		{
			name:   "superseded",
			action: cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AssociationStatus: model.TorrentSuperseded}}},
			want:   false,
		},
		{
			name:   "current, independent copy",
			action: cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AssociationStatus: model.TorrentCurrent, MediaHardlinkKnown: true, MediaHardlinked: false}}},
			want:   false,
		},
		{
			name:   "not a torrent action at all",
			action: cleanup.Action{Kind: cleanup.StandaloneMedia, Media: model.Media{}},
			want:   false,
		},
	}
	for _, tc := range cases {
		if got := actionIsUnassociatedTorrent(tc.action); got != tc.want {
			t.Errorf("%s: actionIsUnassociatedTorrent = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestActionIsIncompleteTorrent(t *testing.T) {
	cases := []struct {
		name   string
		action cleanup.Action
		want   bool
	}{
		{
			name:   "incomplete, bytes still left to download",
			action: cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AmountLeftBytes: 100}}},
			want:   true,
		},
		{
			name:   "complete, nothing left to download",
			action: cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AmountLeftBytes: 0}}},
			want:   false,
		},
		{
			name:   "not a torrent action at all",
			action: cleanup.Action{Kind: cleanup.StandaloneMedia, Media: model.Media{}},
			want:   false,
		},
	}
	for _, tc := range cases {
		if got := actionIsIncompleteTorrent(tc.action); got != tc.want {
			t.Errorf("%s: actionIsIncompleteTorrent = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRunAutoRemovalEvaluationNoOpsWhenGloballyDisabled(t *testing.T) {
	for _, mode := range []string{config.RemovalAutoDisabled, "", "bogus-value"} {
		server := &Server{inv: inventory.New(config.Config{Removal: config.RemovalConfig{AutoMode: mode}}, nil)}
		if err := server.runAutoRemovalEvaluation(context.TODO()); err != nil {
			t.Fatalf("mode=%q: expected disabled (including empty/unrecognized) to short-circuit cleanly, got %v", mode, err)
		}
	}
}

func newTestInventoryWithReconciledState(t *testing.T) *inventory.Service {
	t.Helper()
	return newTestInventoryWithConfig(t, config.Config{})
}

func newTestInventoryWithConfig(t testing.TB, cfg config.Config) *inventory.Service {
	t.Helper()
	database, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	files := []model.File{
		{Path: "/movies/a.mkv", Exists: true, IdentityKnown: true, Device: 1, Inode: 1, Links: 1, SizeBytes: 100},
	}
	mediaRefs := []model.MediaFileRef{
		{ServiceID: "radarr-1", ServiceName: "Movies", MediaType: model.Movie, MediaID: 1, Source: "radarr", SourceFileID: 10, Path: "/movies/a.mkv"},
	}
	score := 20.0
	media := []model.Media{{Type: model.Movie, SourceID: 1, Title: "Test Movie", ServiceID: "radarr-1", ServiceName: "Movies", OverfinScore: &score}}
	added := time.Now().AddDate(-1, 0, 0).Unix()
	torrents := []model.Torrent{
		{Hash: "bundlehash", Name: "Bundled Release", AssociationStatus: model.TorrentCurrent, MediaHardlinkKnown: true, MediaHardlinked: true, ServiceID: "qbittorrent-1", Client: "Downloader", AddedOn: added},
		{Hash: "oldhash", Name: "Old Release", AssociationStatus: model.TorrentSuperseded, ServiceID: "qbittorrent-1", Client: "Downloader", AddedOn: added},
	}
	if err := database.PublishReconciliation(1, files, mediaRefs, nil, nil, torrents, media); err != nil {
		t.Fatal(err)
	}
	return inventory.New(cfg, database)
}

func TestFormForActionStandaloneMediaRoundTripsThroughAdmitRemoval(t *testing.T) {
	server := &Server{inv: newTestInventoryWithReconciledState(t)}
	action := cleanup.Action{Kind: cleanup.StandaloneMedia, Media: model.Media{Type: model.Movie, SourceID: 1, Title: "Test Movie"}}
	form, err := server.formForAction(action)
	if err != nil {
		t.Fatal(err)
	}
	if form.Get("kind") != "media" || form.Get("media_type") != "movie" || form.Get("media_id") != "1" || form.Get("managed_file") != "radarr:10" {
		t.Fatalf("unexpected form: %#v", form)
	}
	admission, err := server.admitRemoval(form)
	if err != nil {
		t.Fatalf("constructed form was rejected by admitRemoval: %v", err)
	}
	if admission.Kind != removal.MediaObject || admission.Key != "movie:1:radarr-1" || admission.Label != "Test Movie" {
		t.Fatalf("unexpected admission: %#v", admission)
	}
	if admission.ServiceName != "Movies" {
		t.Fatalf("expected ServiceName to carry through to admission, got %q", admission.ServiceName)
	}
}

func TestFormForActionHardlinkedBundleIncludesTorrentAndRoundTrips(t *testing.T) {
	server := &Server{inv: newTestInventoryWithReconciledState(t)}
	torrent := model.Torrent{Hash: "bundlehash", Name: "Bundled Release"}
	action := cleanup.Action{Kind: cleanup.HardlinkedBundle, Media: model.Media{Type: model.Movie, SourceID: 1, Title: "Test Movie"}, Torrents: []model.Torrent{torrent}}
	form, err := server.formForAction(action)
	if err != nil {
		t.Fatal(err)
	}
	if form.Get("kind") != "media" || form.Get("torrent") != torrentRemovalKey(torrent) || form.Get("managed_file") != "radarr:10" {
		t.Fatalf("unexpected bundle form: %#v", form)
	}
	if _, err := server.admitRemoval(form); err != nil {
		t.Fatalf("constructed bundle form was rejected by admitRemoval: %v", err)
	}
}

func TestFormForActionStandaloneTorrentRoundTripsThroughAdmitRemoval(t *testing.T) {
	server := &Server{inv: newTestInventoryWithReconciledState(t)}
	action := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{Hash: "OldHash", Name: "Old Release"}}}
	form, err := server.formForAction(action)
	if err != nil {
		t.Fatal(err)
	}
	if form.Get("kind") != "torrent" || form.Get("hash") != "oldhash" || form.Get("target") != "1" {
		t.Fatalf("unexpected torrent form: %#v", form)
	}
	admission, err := server.admitRemoval(form)
	if err != nil {
		t.Fatalf("constructed form was rejected by admitRemoval: %v", err)
	}
	if admission.Kind != removal.TorrentObject || admission.Key != "oldhash" {
		t.Fatalf("unexpected admission: %#v", admission)
	}
	if admission.ServiceName != "Downloader" {
		t.Fatalf("expected the torrent's Client to carry through as ServiceName, got %q", admission.ServiceName)
	}
}

func TestFormForActionErrorsWhenMediaHasNoManagedFiles(t *testing.T) {
	server := &Server{inv: newTestInventoryWithReconciledState(t)}
	action := cleanup.Action{Kind: cleanup.StandaloneMedia, Media: model.Media{Type: model.Movie, SourceID: 999, Title: "Missing"}}
	if _, err := server.formForAction(action); err == nil {
		t.Fatal("expected an error for a media action with no managed files")
	}
}

// A group of torrents sharing files is one removal: the first is its
// target, the others go with it.
func TestFormForGroup(t *testing.T) {
	server := &Server{}
	group := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{Hash: "A", ServiceID: "qb"}, {Hash: "B", ServiceID: "qb"}, {Hash: "C", ServiceID: "qb"}}}
	form, err := server.formForAction(group)
	if err != nil {
		t.Fatal(err)
	}
	if form.Get("kind") != "torrent" || form.Get("hash") != "a" || form.Get("target") != "1" || strings.Join(form["torrent"], ",") != "qb|b,qb|c" {
		t.Fatalf("%v", form)
	}
}

// A group counts as having no known owner only if none of its torrents has
// one.
func TestUnassociatedGroup(t *testing.T) {
	mixed := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AssociationStatus: model.TorrentSuperseded}, {AssociationStatus: model.TorrentUnassociated}}}
	if actionIsUnassociatedTorrent(mixed) {
		t.Fatal("a superseded torrent gives the group a known owner")
	}
	alone := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{AssociationStatus: model.TorrentUnassociated}, {AssociationStatus: model.TorrentUnassociated}}}
	if !actionIsUnassociatedTorrent(alone) {
		t.Fatal("expected no known owner")
	}
}

// What a removal is checked against just before it runs: the title and
// torrents it names must still be there.
func TestCleanupStillEligible(t *testing.T) {
	// No service in the configuration allows removal, so nothing may go.
	server := &Server{inv: newTestInventoryWithReconciledState(t)}
	if err := server.cleanupStillEligible(url.Values{"kind": {"torrent"}, "hash": {"oldhash"}}); err == nil {
		t.Fatal("a torrent whose service doesn't allow removal was eligible")
	}

	server = &Server{inv: newTestInventoryWithConfig(t, config.Config{Services: []config.Service{
		{ID: "radarr-1", Type: "radarr", Name: "Movies", AllowAutomaticRemoval: true},
		{ID: "qbittorrent-1", Type: "qbittorrent", Name: "Downloader", AllowAutomaticRemoval: true},
	}})}
	cases := []struct {
		name string
		form url.Values
		ok   bool
	}{
		{"title still there", url.Values{"kind": {"media"}, "media_type": {"movie"}, "media_id": {"1"}, "torrent": {"bundlehash"}}, true},
		{"title gone", url.Values{"kind": {"media"}, "media_type": {"movie"}, "media_id": {"2"}}, false},
		{"one of its torrents gone", url.Values{"kind": {"media"}, "media_type": {"movie"}, "media_id": {"1"}, "torrent": {"nohash"}}, false},
		{"lone torrent still there", url.Values{"kind": {"torrent"}, "hash": {"oldhash"}}, true},
		{"lone torrent gone", url.Values{"kind": {"torrent"}, "hash": {"nohash"}}, false},
	}
	for _, tc := range cases {
		err := server.cleanupStillEligible(tc.form)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok = %v", tc.name, err, tc.ok)
		}
	}
}

// A removal admitted in dry run runs in dry run, through the scheduler's
// journal; a flag smuggled into the admitted form is never kept.
func TestScheduledRemovalKeepsItsDryRun(t *testing.T) {
	admitted := scheduledRemovalCommand{HistoryID: 7, Form: url.Values{"kind": {"torrent"}}, DryRun: true, Cleanup: true}
	payload, err := json.Marshal(admitted)
	if err != nil {
		t.Fatal(err)
	}
	var queued scheduledRemovalCommand
	if err := json.Unmarshal(payload, &queued); err != nil {
		t.Fatal(err)
	}
	form := queued.runForm()
	if form.Get(formDryRun) != "1" || form.Get(formCleanup) != "1" || form.Get(formHistoryID) != "7" {
		t.Fatalf("%#v", form)
	}

	live := scheduledRemovalCommand{HistoryID: 8, Form: url.Values{"kind": {"torrent"}, formDryRun: {"1"}, formCleanup: {"1"}}}
	form = live.runForm()
	if form.Has(formDryRun) || form.Has(formCleanup) {
		t.Fatalf("form fields must not stand in for the command's: %#v", form)
	}
}

// A cross-seed group's figure counts once, on its lowest hash.
func TestReclaimableOnce(t *testing.T) {
	a := model.Torrent{Hash: "aaa", SharesFilesWith: []string{"bbb"}, GroupReclaimableKnown: true, GroupReclaimableBytes: 1000}
	b := model.Torrent{Hash: "bbb", SharesFilesWith: []string{"aaa"}, GroupReclaimableKnown: true, GroupReclaimableBytes: 1000}
	gone := model.Torrent{Hash: "ccc", FilesMissing: true, ReclaimableBytes: 50}
	if reclaimableOnce(a)+reclaimableOnce(b)+reclaimableOnce(gone) != 1000 {
		t.Fatalf("%d %d %d", reclaimableOnce(a), reclaimableOnce(b), reclaimableOnce(gone))
	}
}

// Clean removes only the rows that were on screen, as they were.
func TestShownActions(t *testing.T) {
	movie := cleanup.Action{Kind: cleanup.StandaloneMedia, Media: model.Media{Type: model.Movie, ServiceID: "r", SourceID: 1}}
	group := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{Hash: "aa", ServiceID: "q"}, {Hash: "bb", ServiceID: "q"}}}
	shown := []string{shownKey(movie), shownKey(group)}

	grown := group
	grown.Torrents = append(append([]model.Torrent(nil), group.Torrents...), model.Torrent{Hash: "cc", ServiceID: "q"})
	newcomer := cleanup.Action{Kind: cleanup.StandaloneMedia, Media: model.Media{Type: model.Movie, ServiceID: "r", SourceID: 2}}

	kept, gone := shownActions([]cleanup.Action{movie, grown, newcomer}, shown)
	if len(kept) != 1 || kept[0].Media.SourceID != 1 || gone != 1 {
		t.Fatalf("kept %#v, gone %d", kept, gone)
	}
}

// What automatic removal submits of a plan: nothing in Confirm mode; in
// Auto mode, everything but unassociated and incomplete torrents, unless
// each is allowed.
func TestAutoActions(t *testing.T) {
	media := cleanup.Action{Kind: cleanup.StandaloneMedia, Media: model.Media{Title: "Film"}}
	superseded := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{Name: "superseded", AssociationStatus: model.TorrentSuperseded}}}
	unassociated := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{Name: "unassociated", AssociationStatus: model.TorrentUnassociated}}}
	incomplete := cleanup.Action{Kind: cleanup.StandaloneTorrent, Torrents: []model.Torrent{{Name: "incomplete", AssociationStatus: model.TorrentSuperseded, AmountLeftBytes: 100}}}
	plan := []cleanup.Action{media, superseded, unassociated, incomplete}
	names := func(actions []cleanup.Action) []string {
		var out []string
		for _, a := range actions {
			if a.Kind == cleanup.StandaloneMedia {
				out = append(out, a.Media.Title)
			} else {
				out = append(out, a.Torrents[0].Name)
			}
		}
		return out
	}
	for _, tc := range []struct {
		name string
		cfg  config.RemovalConfig
		want []string
	}{
		{"confirm", config.RemovalConfig{AutoMode: config.RemovalAutoConfirm, AutoRemoveUnassociatedTorrents: true, AutoRemoveIncompleteTorrents: true}, nil},
		{"disabled", config.RemovalConfig{AutoMode: config.RemovalAutoDisabled}, nil},
		{"auto", config.RemovalConfig{AutoMode: config.RemovalAutoAuto}, []string{"Film", "superseded"}},
		{"auto, unassociated allowed", config.RemovalConfig{AutoMode: config.RemovalAutoAuto, AutoRemoveUnassociatedTorrents: true}, []string{"Film", "superseded", "unassociated"}},
		{"auto, incomplete allowed", config.RemovalConfig{AutoMode: config.RemovalAutoAuto, AutoRemoveIncompleteTorrents: true}, []string{"Film", "superseded", "incomplete"}},
	} {
		got := names(autoActions(plan, config.Config{Removal: tc.cfg}))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A removal automatic mode queued doesn't run once the mode is turned off.
func TestAutomaticRemovalStopsWithItsMode(t *testing.T) {
	server := &Server{inv: inventory.New(config.Config{Removal: config.RemovalConfig{AutoMode: config.RemovalAutoConfirm}}, nil)}
	form := scheduledRemovalCommand{Form: url.Values{"kind": {"torrent"}}, Automatic: true}.runForm()
	if err := server.cleanupNotKeptNow(context.Background(), form); err == nil {
		t.Error("ran with the mode off")
	}
	form = scheduledRemovalCommand{Form: url.Values{"kind": {"torrent"}}}.runForm()
	if err := server.cleanupNotKeptNow(context.Background(), form); err != nil {
		t.Errorf("a manual one: %v", err)
	}
	server = &Server{inv: inventory.New(config.Config{Removal: config.RemovalConfig{AutoMode: config.RemovalAutoAuto}}, nil)}
	form = scheduledRemovalCommand{Form: url.Values{"kind": {"torrent"}}, Automatic: true}.runForm()
	if err := server.cleanupNotKeptNow(context.Background(), form); err != nil {
		t.Errorf("with the mode on: %v", err)
	}
}

// A lone torrent automatic mode may not touch doesn't count toward the need:
// a title after it is what goes (seen on real arrs: nothing went, for good).
func TestAutomaticRemovalPassesWhatItMayNotTouch(t *testing.T) {
	lone := cleanup.Action{Kind: cleanup.StandaloneTorrent, ReclaimableBytes: 100, Torrents: []model.Torrent{{Hash: "a", AssociationStatus: model.TorrentUnassociated}}}
	title := cleanup.Action{Kind: cleanup.StandaloneMedia, ReclaimableBytes: 50, Media: model.Media{Title: "T"}}
	plan := cleanup.Plan{NeedBytes: 40, Ordered: []cleanup.Action{lone, title}}
	cfg := config.Config{Removal: config.RemovalConfig{AutoMode: config.RemovalAutoAuto}}
	got := plan.Enough(autoActions(plan.Ordered, cfg))
	if len(got) != 1 || got[0].Kind != cleanup.StandaloneMedia {
		t.Errorf("got %+v, want the title", got)
	}
}

// A title a cleanup plan removes records its value, for the removal line;
// a torrent records none.
func TestCleanupRecordsTheTitlesValue(t *testing.T) {
	inv := newTestInventoryWithReconciledState(t)
	manager, err := tasks.NewPersistent(inv.Store())
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{inv: inv, tasks: manager}
	action := cleanup.Action{Kind: cleanup.StandaloneMedia, Value: 33, Media: model.Media{Type: model.Movie, SourceID: 1, Title: "Test Movie"}}
	_ = server.queueCleanup([]cleanup.Action{action}, inv.Config(), "Manual cleanup: ")
	events, err := inv.Store().HistoryEvents(10)
	if err != nil || len(events) != 1 || events[0].PlanValue != 33 {
		t.Fatalf("history: %+v, %v", events, err)
	}
}

// The same torrent in two clients sharing its file: its figure counts once,
// and each lists the other in its group, the one in another client too.
func TestTheSameTorrentInTwoClients(t *testing.T) {
	a := model.Torrent{ServiceID: "q1", Hash: "aaa", SharesFilesWith: []string{"q2|aaa"}, GroupReclaimableKnown: true, GroupReclaimableBytes: 1000}
	b := model.Torrent{ServiceID: "q2", Hash: "aaa", SharesFilesWith: []string{"q1|aaa"}, GroupReclaimableKnown: true, GroupReclaimableBytes: 1000}
	if got := reclaimableOnce(a) + reclaimableOnce(b); got != 1000 {
		t.Errorf("counted %d, want 1000", got)
	}
	group := sharingGroup(a, []model.Torrent{a, b})
	if len(group) != 1 || group[0].ServiceID != "q2" {
		t.Errorf("a's group: %+v", group)
	}
}
