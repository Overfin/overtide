package adding

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/overfin/overtide/internal/config"
)

// startedKey keeps when each title was added over the last 24 hours, a
// list per count (countKey): the day's limit. Wishes count too, though the
// limit never holds them back: suggestions get what wishes leave.
const startedKey = "adding.started"

// countKey is the key of the list a root folder's titles are counted in:
// its own when it has its own limit, else the one list of every folder
// without one, under the server-wide limit.
func countKey(cfg config.Config, root string) string {
	if !cfg.OwnTitlesPerDay(root) {
		root = ""
	}
	return startedKey + "|" + root
}

// rootOf is the root folder holding path, "" when unknown (the default
// limit then).
func (service *Service) rootOf(path string) string {
	return service.inv.RootFolderOf(path)
}

// started returns when titles were added in a root folder over the last 24
// hours, oldest first.
func (service *Service) started(root string) ([]time.Time, error) {
	raw, err := service.inv.Store().Meta(countKey(service.inv.Config(), root))
	if err != nil || raw == "" {
		return nil, err
	}
	var times []time.Time
	if err := json.Unmarshal([]byte(raw), &times); err != nil {
		return nil, fmt.Errorf("read the titles added today: %w", err)
	}
	since := service.now().Add(-24 * time.Hour)
	kept := times[:0]
	for _, t := range times {
		if t.After(since) {
			kept = append(kept, t)
		}
	}
	return kept, nil
}

// recordStarted counts n titles added now in the root folder holding path.
func (service *Service) recordStarted(path string, n int) error {
	root := service.rootOf(path)
	times, err := service.started(root)
	if err != nil {
		return err
	}
	for range n {
		times = append(times, service.now())
	}
	encoded, err := json.Marshal(times)
	if err != nil {
		return err
	}
	return service.inv.Store().SetMeta(countKey(service.inv.Config(), root), string(encoded))
}

// DailyLimit says whether n more titles may be added now in the root
// folder holding path, under its titles a day; if not, until when (zero
// when the limit is 0).
func (service *Service) DailyLimit(path string, n int) (bool, time.Time) {
	root := service.rootOf(path)
	times, err := service.started(root)
	if err != nil {
		return false, time.Time{}
	}
	limit := service.inv.Config().TitlesPerDayFor(root)
	if len(times)+n <= limit {
		return true, time.Time{}
	}
	if len(times) == 0 {
		return false, time.Time{}
	}
	// Room comes back as the oldest ones turn 24 hours old.
	over := min(len(times)+n-limit, len(times))
	return false, times[over-1].Add(24 * time.Hour)
}

// FolderDay is a root folder's day: the titles added over the last 24
// hours, and its limit.
type FolderDay struct {
	Root                 string
	Titles, TitlesPerDay int
	// SharedTitles: the folder has no limit of its own, and Titles is the
	// count it shares with the others without one.
	SharedTitles bool
}

// Days are the root folders' days.
func (service *Service) Days() []FolderDay {
	cfg := service.inv.Config()
	var out []FolderDay
	for _, root := range service.inv.RootFolders() {
		titles, _ := service.started(root)
		out = append(out, FolderDay{Root: root, SharedTitles: !cfg.OwnTitlesPerDay(root), Titles: len(titles), TitlesPerDay: cfg.TitlesPerDayFor(root)})
	}
	return out
}
