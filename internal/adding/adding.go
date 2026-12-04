// Package adding brings titles into the libraries. It decides when to add
// what, and watches what happens; Radarr and Sonarr do the rest
// (searching, grabbing, importing, upgrading, new episodes).
//
// Every run (RunEvery) it:
//   - reads Radarr's and Sonarr's titles and queues, once;
//   - watches each title it added: downloading, complete, not out yet, or
//     nothing found;
//   - tells Overfin what became of each wish;
//   - adds the next titles: people's wishes first (in the turns Overfin
//     gives), then Overfin's suggestions, by Overfin's value. A film goes to
//     Radarr, a series to Sonarr whole, both monitored with their own search
//     on add. That's the last thing asked of them.
//
// A series is in progress until every aired episode has its file. At most
// SeriesAtOnce series from the suggestions are in progress at once, so
// Overtide never spreads over half series: a new one starts only when a
// place frees up. A series that stops progressing (no new episode for
// Stalled, or StalledQueued with a download stuck) frees its place: kept
// if its first season is complete, else removed whole, files included,
// and not taken again for Avoid.
package adding

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/model"
)

// Fixed for now (see the README).
const (
	// RunEvery is how often a run goes.
	RunEvery = 5 * time.Minute
	// SeriesAtOnce is how many series from Overfin's suggestions may be in
	// progress at once, those not aired yet included.
	SeriesAtOnce = 2
	// AddsPerRun bounds what one run adds, whatever the day's limit.
	AddsPerRun = 5
	// Stalled: a series with no new episode for that long, and nothing in
	// the queue, stopped progressing; StalledQueued, even with a download
	// in the queue (stuck). A film with nothing found for Stalled is "not
	// found" (Radarr keeps looking for it).
	Stalled       = 7 * 24 * time.Hour
	StalledQueued = 21 * 24 * time.Hour
	// Avoid: a series removed for not completing isn't taken from the
	// suggestions again for that long.
	Avoid = 90 * 24 * time.Hour
	// Cooldown: a title that left the libraries isn't taken from the
	// suggestions again for that long.
	Cooldown = 183 * 24 * time.Hour
	// KeepDone: a title done (complete, not found, removed…) stays on the
	// page that long, then Overtide forgets it.
	KeepDone = 30 * 24 * time.Hour
	// ReadEvery: Overfin's suggestions and what left the libraries are
	// read that often (the wishes every run).
	ReadEvery = 30 * time.Minute
)

const (
	titlesKey  = "adding.titles"
	historyKey = "adding.history"
	avoidKey   = "adding.avoid"
)

// State is where a title Overtide added stands.
type State string

const (
	// InProgress: Radarr or Sonarr is looking for it, or downloading it.
	InProgress State = "in progress"
	// NotOut: not out yet; Radarr or Sonarr takes it when it is.
	NotOut State = "not out"
	// Complete: a film with its file, a series with every aired episode.
	Complete State = "complete"
	// NotFound: a film with nothing found for Stalled; Radarr keeps it
	// monitored, and takes it when a release appears.
	NotFound State = "not found"
	// Kept: a series that stopped progressing, kept for its first seasons.
	Kept State = "kept"
	// Removed: a series that stopped progressing before its first season
	// was complete, removed whole.
	Removed State = "removed"
	// Gone: no longer in Radarr or Sonarr (removed there, or by removal).
	Gone State = "gone"
)

// active reports whether the title is still watched.
func (state State) active() bool {
	return state == InProgress || state == NotOut || state == NotFound
}

// Title is a title Overtide added, or a wish it asked Radarr or Sonarr
// for.
type Title struct {
	// ServiceID and Key (movie:<TMDB ID>, series:<TVDB ID>) name it.
	ServiceID string          `json:"serviceId"`
	Key       string          `json:"key"`
	Kind      model.MediaType `json:"kind"`
	Name      string          `json:"name"`
	Year      int             `json:"year,omitempty"`
	// ArrID is its ID in Radarr or Sonarr.
	ArrID int `json:"arrId"`
	// Ours: Overtide put it in Radarr or Sonarr (a wish may be for a title
	// already there). Only a series of its own is ever removed.
	Ours bool `json:"ours"`
	// Wish: someone wished for it; WishTMDB is its TMDB ID (a film's, or
	// its series'), WishSeasons the seasons wished, to tell Overfin what
	// became of it. Reported is what was last told.
	Wish        bool   `json:"wish,omitempty"`
	WishTMDB    int    `json:"wishTmdb,omitempty"`
	WishSeasons []int  `json:"wishSeasons,omitempty"`
	Reported    string `json:"reported,omitempty"`
	// Seasons: only these seasons are wanted (a wish for seasons of a
	// series already there); empty, the whole series.
	Seasons []int `json:"seasons,omitempty"`
	State   State `json:"state"`
	// Have and Wanted: a series' episodes with a file, and those wanted
	// (aired); a film 0 or 1 of 1.
	Have        int  `json:"have"`
	Wanted      int  `json:"wanted"`
	Downloading bool `json:"downloading,omitempty"`
	// ReleaseAt is when a title not out comes out, when known.
	ReleaseAt time.Time `json:"releaseAt,omitzero"`
	// AddedAt is when it was added; ProgressAt, when it last moved (a new
	// episode, or while it isn't out); DoneAt, when it stopped being in
	// progress.
	AddedAt    time.Time `json:"addedAt"`
	ProgressAt time.Time `json:"progressAt"`
	DoneAt     time.Time `json:"doneAt,omitzero"`
	// Why says more of its state: why it was removed, say.
	Why string `json:"why,omitempty"`
}

func (title Title) id() string { return title.ServiceID + "|" + title.Key }

// takesSeriesPlace reports whether the title holds one of SeriesAtOnce: a
// suggested series Overtide added, not done yet, aired or not.
func (title Title) takesSeriesPlace() bool {
	return title.Kind == model.Series && title.Ours && !title.Wish && (title.State == InProgress || title.State == NotOut)
}

func movieKey(tmdbID int) string  { return fmt.Sprintf("movie:%d", tmdbID) }
func seriesKey(tvdbID int) string { return fmt.Sprintf("series:%d", tvdbID) }

// Service runs adding.
type Service struct {
	inv *inventory.Service
	// mu makes runs and reads take turns.
	mu  sync.Mutex
	now func() time.Time
	// Room, when set, says why nothing may be added to a root folder now,
	// or "": past its disk's critical threshold, say. A wish passes a
	// folder over its share.
	Room func(rootFolder string, dryRun, wish bool) string
	// What Overfin suggests, and when it was read (ReadEvery).
	suggested   []candidate
	suggestedAt time.Time
	// The last run, for the page.
	viewMu  sync.Mutex
	lastRun time.Time
	lastErr string
	next    []NextRow
	cleaned bool
}

// New is adding over the inventory's services and store.
func New(inv *inventory.Service) *Service {
	return &Service{inv: inv, now: time.Now}
}

// Run is one pass: read Radarr and Sonarr, watch, tell Overfin, add.
// Adding off, it does nothing (but the cleanup of an older Overtide's
// state, once).
func (service *Service) Run(ctx context.Context) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	cfg := service.inv.Config()
	if !service.cleaned {
		service.cleanUp(ctx, cfg)
	}
	if cfg.Adding.Mode != config.AddingOn && cfg.Adding.Mode != config.AddingDryRun {
		service.setRun(nil, nil)
		return nil
	}
	dryRun := cfg.Adding.Mode == config.AddingDryRun
	titles, err := service.load()
	if err != nil {
		return err
	}
	arrs := service.read(ctx, cfg)
	titles = service.watch(ctx, titles, arrs, cfg.Removal, dryRun)
	titles = service.forget(titles)
	titles = service.reportWishes(ctx, cfg, titles, dryRun)
	titles, next, addErr := service.add(ctx, cfg, titles, arrs, dryRun)
	if err := service.save(titles); err != nil {
		return err
	}
	problems := arrs.problems()
	if addErr != nil {
		problems = append(problems, addErr)
	}
	service.setRun(next, problems)
	if len(problems) > 0 {
		return problems[0]
	}
	return nil
}

func (service *Service) setRun(next []NextRow, problems []error) {
	service.viewMu.Lock()
	defer service.viewMu.Unlock()
	service.lastRun, service.next, service.lastErr = service.now(), next, ""
	if len(problems) > 0 {
		service.lastErr = problems[0].Error()
	}
}

// forget drops the titles done for over KeepDone.
func (service *Service) forget(titles []Title) []Title {
	kept := titles[:0]
	for _, title := range titles {
		if !title.State.active() || title.State == NotFound {
			if !title.DoneAt.IsZero() && service.now().Sub(title.DoneAt) > KeepDone {
				continue
			}
		}
		kept = append(kept, title)
	}
	return kept
}

func (service *Service) load() ([]Title, error) {
	raw, err := service.inv.Store().Meta(titlesKey)
	if err != nil || raw == "" {
		return nil, err
	}
	var titles []Title
	if err := json.Unmarshal([]byte(raw), &titles); err != nil {
		return nil, fmt.Errorf("read the titles added: %w", err)
	}
	return titles, nil
}

func (service *Service) save(titles []Title) error {
	encoded, err := json.Marshal(titles)
	if err != nil {
		return err
	}
	return service.inv.Store().SetMeta(titlesKey, string(encoded))
}

// times reads a map of times kept under key (the history, the avoided).
func (service *Service) times(key string) map[string]time.Time {
	out := map[string]time.Time{}
	raw, err := service.inv.Store().Meta(key)
	if err != nil || raw == "" {
		return out
	}
	if key == historyKey {
		// The history keeps its older form: {id: {at, why}}.
		var events map[string]struct {
			At time.Time `json:"at"`
		}
		if json.Unmarshal([]byte(raw), &events) == nil {
			for id, event := range events {
				out[id] = event.At
			}
		}
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		log.Printf("[adding] %s unreadable, started again: %v", key, err)
	}
	return out
}

func (service *Service) saveTimes(key string, times map[string]time.Time) error {
	var encoded []byte
	var err error
	if key == historyKey {
		events := map[string]map[string]any{}
		for id, at := range times {
			events[id] = map[string]any{"at": at, "why": "Left the libraries"}
		}
		encoded, err = json.Marshal(events)
	} else {
		encoded, err = json.Marshal(times)
	}
	if err != nil {
		return err
	}
	return service.inv.Store().SetMeta(key, string(encoded))
}
