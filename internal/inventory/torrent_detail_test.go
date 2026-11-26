package inventory

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/store"
)

// A torrent's page by its hash: the same hash in two qBittorrents needs
// the service named (else the wrong one could be shown, then removed);
// the hash's case aside; an unknown one isn't found; one whose client
// isn't set up says so.
func TestTorrentDetailWhichInstance(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const hash = "0123456789abcdef0123456789abcdef01234567"
	torrents := []model.Torrent{
		{Hash: hash, Name: "On A", ServiceID: "qb-a", Client: "A", AssociationStatus: model.TorrentCurrent},
		{Hash: hash, Name: "On B", ServiceID: "qb-b", Client: "B", AssociationStatus: model.TorrentSuperseded},
	}
	if err := db.PublishReconciliation(1, nil, nil, nil, nil, torrents, nil); err != nil {
		t.Fatal(err)
	}
	service := New(config.Config{}, db)
	if _, err := service.TorrentDetail(hash, ""); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("no service named: %v", err)
	}
	got, err := service.TorrentDetail(strings.ToUpper(hash), "qb-b")
	if got.Name != "On B" || got.AssociationStatus != model.TorrentSuperseded {
		t.Errorf("qb-b's: %+v", got)
	}
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("a client not set up: %v", err)
	}
	if _, err := service.TorrentDetail(strings.Repeat("f", 40), ""); err == nil || !strings.Contains(err.Error(), "torrent not found") {
		t.Errorf("an unknown hash: %v", err)
	}
	if _, err := service.TorrentDetail(hash, "qb-c"); err == nil || !strings.Contains(err.Error(), "torrent not found") {
		t.Errorf("a service that doesn't have it: %v", err)
	}
}
