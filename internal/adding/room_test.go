package adding

import (
	"testing"

	"github.com/overfin/overtide/internal/inventory"
)

// What the disks say of a folder stops adding there, or not: critical
// always does; unknown does except in dry run; over its share does but for
// wishes.
func TestDiskRoom(t *testing.T) {
	answers := map[string][2]string{
		"/ok":      {inventory.RoomOK, ""},
		"/full":    {inventory.RoomCritical, "Its disk is past its critical threshold"},
		"/unknown": {inventory.RoomUnknown, "Overtide doesn't know its disk"},
		"/silent":  {inventory.RoomCritical, ""},
		"/over":    {inventory.RoomOverShare, "Its root folder is over its share"},
	}
	room := DiskRoom(func(folder string) (string, string) { a := answers[folder]; return a[0], a[1] })
	for _, c := range []struct {
		folder string
		dryRun bool
		wish   bool
		stops  bool
	}{
		{"/ok", false, false, false},
		{"/full", false, false, true},
		{"/full", true, false, true},
		{"/full", false, true, true},
		{"/unknown", false, false, true},
		{"/unknown", true, false, false},
		{"/silent", false, false, true},
		{"/over", false, false, true},
		{"/over", false, true, false},
	} {
		if why := room(c.folder, c.dryRun, c.wish); (why != "") != c.stops {
			t.Errorf("%s dry run %v: %q", c.folder, c.dryRun, why)
		}
	}
}
