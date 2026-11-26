package model

import (
	"slices"
	"testing"
)

// What goes with a title or one of its seasons when it's removed: the
// torrents proven current (legacy names read as such) and proven
// hardlinked to its files; one superseded, one whose hardlink isn't
// known, one known not hardlinked, stay; a season takes only those linked
// to it.
func TestHardlinkedTorrentsGoTogether(t *testing.T) {
	m := Media{Torrents: []Torrent{
		{Hash: "a", AssociationStatus: TorrentCurrent, MediaHardlinkKnown: true, MediaHardlinked: true, HardlinkedSeasons: []int{1}},
		{Hash: "b", AssociationStatus: "ASSOCIATED", MediaHardlinkKnown: true, MediaHardlinked: true, HardlinkedSeasons: []int{1, 2}},
		{Hash: "c", AssociationStatus: TorrentSuperseded, MediaHardlinkKnown: true, MediaHardlinked: true, HardlinkedSeasons: []int{1}},
		{Hash: "d", AssociationStatus: TorrentCurrent, MediaHardlinkKnown: false, MediaHardlinked: true, HardlinkedSeasons: []int{1}},
		{Hash: "e", AssociationStatus: TorrentCurrent, MediaHardlinkKnown: true, MediaHardlinked: false, HardlinkedSeasons: []int{1}},
		{Hash: "f", AssociationStatus: TorrentCurrent, MediaHardlinkKnown: true, MediaHardlinked: true, HardlinkedSeasons: []int{3}},
	}}
	hashes := func(ts []Torrent) []string {
		var out []string
		for _, t := range ts {
			out = append(out, t.Hash)
		}
		return out
	}
	if got := hashes(m.CurrentHardlinkedTorrents()); !slices.Equal(got, []string{"a", "b", "f"}) {
		t.Errorf("with the title: %v", got)
	}
	for season, want := range map[int][]string{1: {"a", "b"}, 2: {"b"}, 3: {"f"}, 4: nil} {
		if got := hashes(m.CurrentHardlinkedTorrentsForSeason(season)); !slices.Equal(got, want) {
			t.Errorf("with season %d: %v, want %v", season, got, want)
		}
	}
}

// A torrent is its client's: the same hash in two clients is two keys,
// case and spaces aside; a bare hash kept before keys had clients is of
// the torrent's own client.
func TestTorrentKeys(t *testing.T) {
	if TorrentKey(" QBit-1 ", "ABC ") != "qbit-1|abc" || TorrentKey("qbit-1", "abc") == TorrentKey("qbit-2", "abc") {
		t.Error("keys")
	}
	tor := Torrent{ServiceID: "qbit-1", SharesFilesWith: []string{"DEF", "qbit-2|GHI", "a|b|JKL"}}
	if got := tor.ShareKeys(); !slices.Equal(got, []string{"qbit-1|def", "qbit-2|ghi", "a|b|jkl"}) {
		t.Errorf("share keys: %v", got)
	}
}

// Overtide's own tags (what it added) apart from what "Manage all" took;
// either is managed; unknown IDs are no tag.
func TestOwnAndManagedLabels(t *testing.T) {
	labels := map[int]string{1: "Overtide-Requested", 2: "overtide-found", 3: "keep-me"}
	if !IsOwnTag("OVERTIDE-ADDED") || IsOwnTag(TagFound) || IsOwnTag(TagIgnore) {
		t.Error("own tags")
	}
	for _, c := range []struct {
		ids          []int
		own, managed bool
	}{{[]int{1}, true, true}, {[]int{2}, false, true}, {[]int{3, 9}, false, false}, {nil, false, false}} {
		if HasOwnLabel(c.ids, labels) != c.own || HasManagedLabel(c.ids, labels) != c.managed {
			t.Errorf("%v: own %v managed %v", c.ids, HasOwnLabel(c.ids, labels), HasManagedLabel(c.ids, labels))
		}
	}
}
