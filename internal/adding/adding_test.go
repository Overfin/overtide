package adding

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/services/overfin"
)

// A suggested film goes to Radarr monitored, tagged, with Radarr's search
// on add; a series to Sonarr whole, the same. That's all that's asked.
func TestAddsWithTheirOwnSearch(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.suggestions = append([]map[string]any{film(1, "Heat")}, show(10, 100, "Dark", 1, 2)...)
	s.run()
	calls := s.fake.took()
	if !slices.Equal(calls, []string{"radarr POST /api/v3/movie", "sonarr POST /api/v3/series"}) {
		t.Fatalf("calls: %v", calls)
	}
	movie := s.fake.films[101]
	options, _ := movie["addOptions"].(map[string]any)
	if movie["monitored"] != true || options["searchForMovie"] != true || movie["rootFolderPath"] != "/data/Films" || toFloat(movie["tags"].([]any)[0]) != 1 {
		t.Errorf("film: %v", movie)
	}
	series := s.fake.series[102]
	options, _ = series["addOptions"].(map[string]any)
	if options["monitor"] != "all" || options["searchForMissingEpisodes"] != true || series["monitorNewItems"] != "all" {
		t.Errorf("series: %v", series)
	}
	titles := s.titles()
	if titles["Heat"].State != InProgress || !titles["Heat"].Ours || titles["Dark"].State != InProgress || titles["Dark"].ArrID != 102 {
		t.Errorf("titles: %+v", titles)
	}
	// The next run asks nothing more of them.
	s.run()
	if calls := s.fake.took(); len(calls) != 0 {
		t.Errorf("a second run asked %v", calls)
	}
}

// At most SeriesAtOnce suggested series are in progress: the next waits,
// saying why, while films still go; a series completed frees its place.
func TestSeriesAtOnce(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.suggestions = append(append(append(show(10, 100, "A", 1), show(11, 110, "B", 1)...), show(12, 120, "C", 1)...), film(1, "Heat"))
	s.run()
	titles := s.titles()
	if len(titles) != 3 || titles["A"].State != InProgress || titles["B"].State != InProgress || titles["Heat"].State != InProgress {
		t.Fatalf("titles: %v", titles)
	}
	view, _ := s.service.View()
	if len(view.Next) != 1 || view.Next[0].Name != "C" || !strings.Contains(view.Next[0].Holding, "in progress already") {
		t.Fatalf("next: %+v", view.Next)
	}
	// A completes: C starts.
	a := titles["A"].ArrID
	s.fake.setSeason(a, 1, 10, 10)
	s.fake.setSeason(a, 2, 10, 10)
	s.later(RunEvery)
	s.run()
	titles = s.titles()
	if titles["A"].State != Complete || titles["C"].State != InProgress {
		t.Fatalf("after A completed: %+v", titles)
	}
}

// Already in Radarr or Sonarr: a suggestion is theirs, skipped. One that
// left the libraries lately waits its cooldown.
func TestSkipsWhatsThereOrLeft(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.films[5] = map[string]any{"id": 5, "tmdbId": 1, "hasFile": false}
	s.fake.suggestions = []map[string]any{film(1, "There"), film(2, "Left")}
	s.fake.left = []map[string]any{{"kind": "movie", "tmdbId": "2", "at": s.clock.Add(-24 * time.Hour).Format(time.RFC3339)}}
	s.run()
	if calls := s.fake.took(); len(calls) != 0 {
		t.Fatalf("calls: %v", calls)
	}
}

// A wish for a film Radarr has without its file: monitored and searched,
// whatever the day's limit; a wish for seasons of a series Sonarr has:
// those monitored and searched. Each is told to Overfin.
func TestWishesForWhatsThere(t *testing.T) {
	s := newSetup(t, config.AddingOn, func(c *config.Config) { c.Adding.TitlesPerDay = 1 })
	s.fake.films[5] = map[string]any{"id": 5, "tmdbId": 1, "hasFile": false, "monitored": false, "isAvailable": true}
	s.fake.series[6] = map[string]any{"id": 6, "tvdbId": 100, "seasons": []any{season(1, 10, 10, true), season(2, 0, 0, false)}}
	s.fake.wishes = append([]map[string]any{film(1, "Heat"), film(2, "Ronin")}, show(10, 100, "Dark", 2)...)
	s.run()
	calls := s.fake.took()
	want := []string{"radarr PUT /api/v3/movie/5", "radarr POST /api/v3/command", "radarr POST /api/v3/movie", "sonarr PUT /api/v3/series/6", "sonarr POST /api/v3/command"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls: %v", calls)
	}
	titles := s.titles()
	if !titles["Heat"].Wish || titles["Heat"].Ours || !titles["Ronin"].Ours || !slices.Equal(titles["Dark"].Seasons, []int{2}) {
		t.Fatalf("titles: %+v", titles)
	}
	// Next run: told to Overfin, waiting (searched for).
	s.later(RunEvery)
	s.run()
	if len(s.fake.told) != 3 || s.fake.told[0]["state"] != "waiting" || s.fake.told[2]["season"] != float64(2) {
		t.Fatalf("told: %v", s.fake.told)
	}
	// Told once.
	s.later(RunEvery)
	s.run()
	if len(s.fake.told) != 3 {
		t.Fatalf("told again: %v", s.fake.told)
	}
}

// The day's limit holds suggestions back (wishes go anyway).
func TestDayLimit(t *testing.T) {
	s := newSetup(t, config.AddingOn, func(c *config.Config) { c.Adding.TitlesPerDay = 1 })
	s.fake.suggestions = []map[string]any{film(1, "One"), film(2, "Two")}
	s.run()
	if titles := s.titles(); len(titles) != 1 {
		t.Fatalf("titles: %v", titles)
	}
	view, _ := s.service.View()
	if len(view.Next) != 1 || !strings.Contains(view.Next[0].Holding, "day's limit") {
		t.Fatalf("next: %+v", view.Next)
	}
	s.later(25 * time.Hour)
	s.run()
	if titles := s.titles(); len(titles) != 2 {
		t.Fatalf("a day later: %v", titles)
	}
}

// A film found: complete. One with nothing found for Stalled: not found
// (Radarr keeps looking); found later, complete. One not out yet waits
// without its clock running.
func TestWatchFilms(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.suggestions = []map[string]any{film(1, "Found"), film(2, "Lost"), film(3, "Later")}
	s.run()
	ids := map[string]int{}
	for name, title := range s.titles() {
		ids[name] = title.ArrID
	}
	s.fake.films[ids["Found"]]["hasFile"] = true
	s.fake.films[ids["Lost"]]["isAvailable"] = true
	s.fake.films[ids["Later"]]["isAvailable"] = false
	s.later(Stalled)
	s.run()
	titles := s.titles()
	if titles["Found"].State != Complete || titles["Lost"].State != NotFound || titles["Later"].State != NotOut {
		t.Fatalf("titles: %+v", titles)
	}
	s.fake.films[ids["Lost"]]["hasFile"] = true
	s.later(RunEvery)
	s.run()
	if s.titles()["Lost"].State != Complete {
		t.Fatal("found later: not complete")
	}
}

// A series that stops progressing frees its place: kept with its first
// season complete; removed whole without it, and not taken again. A new
// episode resets its clock.
func TestStalledSeries(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.suggestions = append(show(10, 100, "Kept", 1, 2), show(11, 110, "Gone", 1, 2)...)
	s.run()
	titles := s.titles()
	kept, gone := titles["Kept"].ArrID, titles["Gone"].ArrID
	s.fake.setSeason(kept, 1, 10, 10)
	s.fake.setSeason(gone, 1, 3, 10)
	s.later(RunEvery)
	s.run() // progress seen
	s.later(Stalled - time.Hour)
	s.run()
	if titles := s.titles(); titles["Kept"].State != InProgress || titles["Gone"].State != InProgress {
		t.Fatalf("before Stalled: %+v", titles)
	}
	s.fake.took()
	s.later(2 * time.Hour)
	s.run()
	titles = s.titles()
	if titles["Kept"].State != Kept || titles["Gone"].State != Removed {
		t.Fatalf("after Stalled: %+v", titles)
	}
	if calls := s.fake.took(); !slices.Contains(calls, "sonarr DELETE /api/v3/series/"+strconv.Itoa(gone)) || slices.Contains(calls, "sonarr DELETE /api/v3/series/"+strconv.Itoa(kept)) {
		t.Fatalf("calls: %v", calls)
	}
	// Both places free; Gone isn't taken again.
	s.later(RunEvery)
	s.run()
	if calls := s.fake.took(); slices.Contains(calls, "sonarr POST /api/v3/series") {
		t.Fatalf("Gone taken again: %v", calls)
	}
}

// A series the operator tagged overtide-keep is never removed: kept.
func TestStalledButKept(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.suggestions = show(10, 100, "Mine", 1)
	s.run()
	id := s.titles()["Mine"].ArrID
	s.fake.series[id]["tags"] = []any{float64(1), float64(3)}
	s.later(Stalled + time.Hour)
	s.fake.took()
	s.run()
	if title := s.titles()["Mine"]; title.State != Kept {
		t.Fatalf("kept: %+v", title)
	}
	if calls := s.fake.took(); slices.Contains(calls, "sonarr DELETE /api/v3/series/"+strconv.Itoa(id)) {
		t.Fatalf("removed: %v", calls)
	}
}

// A wished series that stops progressing is never removed (user,
// 2026-11-29): kept as it is, and told to Overfin as not found with a next
// try WishRetry later, so the wish isn't handed back at once.
func TestStalledWishKept(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.wishes = show(10, 100, "Wished", 1)
	s.run()
	id := s.titles()["Wished"].ArrID
	if id == 0 || !s.titles()["Wished"].Ours {
		t.Fatalf("not added: %+v", s.titles())
	}
	s.fake.setSeason(id, 1, 3, 10)
	s.later(RunEvery)
	s.run()
	s.later(Stalled + time.Hour)
	s.fake.took()
	s.run()
	title := s.titles()["Wished"]
	if title.State != Kept {
		t.Fatalf("stalled wish: %+v", title)
	}
	if calls := s.fake.took(); slices.Contains(calls, "sonarr DELETE /api/v3/series/"+strconv.Itoa(id)) {
		t.Fatalf("a wished series removed: %v", calls)
	}
	s.later(RunEvery)
	s.run()
	last := s.fake.told[len(s.fake.told)-1]
	next, err := time.Parse(time.RFC3339, fmt.Sprint(last["nextTry"]))
	if last["state"] != overfin.WishNotFound || err != nil || !next.Equal(title.DoneAt.Add(WishRetry).UTC().Truncate(time.Second)) {
		t.Fatalf("told: %v (stopped %v)", last, title.DoneAt)
	}
}

// A download in the queue holds a series in progress, until StalledQueued.
func TestStuckDownload(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.suggestions = show(10, 100, "Slow", 1)
	s.run()
	id := s.titles()["Slow"].ArrID
	s.fake.queuedSeries[id] = true
	s.later(Stalled + time.Hour)
	s.run()
	if title := s.titles()["Slow"]; title.State != InProgress || !title.Downloading {
		t.Fatalf("downloading: %+v", title)
	}
	s.later(StalledQueued)
	s.run()
	if title := s.titles()["Slow"]; title.State != Removed {
		t.Fatalf("stuck: %+v", title)
	}
}

// Dry run asks nothing of Radarr, Sonarr or Overfin's wishes: the page
// says what would be added.
func TestDryRun(t *testing.T) {
	s := newSetup(t, config.AddingDryRun)
	s.fake.suggestions = []map[string]any{film(1, "Heat")}
	s.fake.wishes = []map[string]any{film(2, "Ronin")}
	s.run()
	if calls := s.fake.took(); len(calls) != 0 {
		t.Fatalf("calls: %v", calls)
	}
	view, _ := s.service.View()
	if len(view.Next) != 2 || !strings.Contains(view.Next[0].Holding, "Dry run") || len(view.InProgress) != 0 {
		t.Fatalf("view: %+v", view)
	}
}

// Off, nothing is asked; the older Overtide's state and Webhook are taken
// away once, whatever the mode.
func TestOffAndCleanUp(t *testing.T) {
	s := newSetup(t, config.AddingOff)
	s.fake.suggestions = []map[string]any{film(1, "Heat")}
	s.fake.webhooks["radarr"] = []map[string]any{
		{"id": float64(3), "name": "Overtide", "fields": []any{map[string]any{"name": "url", "value": "http://overtide:8089/events/arr"}}},
		{"id": float64(4), "name": "Other", "fields": []any{map[string]any{"name": "url", "value": "http://elsewhere/hook"}}},
	}
	store := s.service.inv.Store()
	_ = store.SetMeta("adding.waiting", `[{"key":"movie:9"}]`)
	_ = store.SetMeta("adding.history", `{"r|movie:2":{"at":"2026-11-01T00:00:00Z","why":"Left the libraries"}}`)
	s.run()
	if calls := s.fake.took(); !slices.Equal(calls, []string{"radarr DELETE /api/v3/notification/3"}) {
		t.Fatalf("calls: %v", calls)
	}
	if v, _ := store.Meta("adding.waiting"); v != "" {
		t.Errorf("old waiting list kept: %q", v)
	}
	if v, _ := store.Meta("adding.history"); v == "" {
		t.Error("history lost")
	}
	if len(s.fake.webhooks["radarr"]) != 1 {
		t.Errorf("webhooks: %v", s.fake.webhooks["radarr"])
	}
	s.run()
	if calls := s.fake.took(); len(calls) != 0 {
		t.Fatalf("second run: %v", calls)
	}
}

// Titles done are forgotten after KeepDone; in progress, never.
func TestForget(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	now := s.clock
	titles := s.service.forget([]Title{
		{Name: "old", State: Complete, DoneAt: now.Add(-KeepDone - time.Hour)},
		{Name: "recent", State: Complete, DoneAt: now.Add(-time.Hour)},
		{Name: "lost", State: NotFound, DoneAt: now.Add(-KeepDone - time.Hour)},
		{Name: "going", State: InProgress, AddedAt: now.Add(-365 * 24 * time.Hour)},
	})
	var names []string
	for _, title := range titles {
		names = append(names, title.Name)
	}
	if strings.Join(names, " ") != "recent going" {
		t.Fatal(names)
	}
}

// A title skipped from Next isn't added, wish or suggestion, run after run,
// and leaves the list at once; undone, it's added at the next run. Only
// what's listed can be skipped, only what's skipped undone.
func TestSkip(t *testing.T) {
	// 2 a day: the wish takes one (it counts), One the other.
	s := newSetup(t, config.AddingOn, func(c *config.Config) { c.Adding.TitlesPerDay = 2 })
	s.fake.suggestions = []map[string]any{film(1, "One"), film(2, "Two"), film(3, "Three")}
	s.fake.wishes = []map[string]any{film(4, "Wished")}
	s.run()
	view, _ := s.service.View()
	if len(view.Next) != 2 || view.Next[0].Name != "Two" || view.Next[0].ID != "r|movie:2" {
		t.Fatalf("next: %+v", view.Next)
	}
	if err := s.service.Skip("r|movie:2"); err != nil {
		t.Fatal(err)
	}
	if err := s.service.Skip("r|movie:9"); err != ErrNotNext {
		t.Fatalf("skipping what isn't listed: %v", err)
	}
	view, _ = s.service.View()
	if len(view.Next) != 1 || view.Next[0].Name != "Three" || len(view.Skipped) != 1 || view.Skipped[0].Name != "Two" {
		t.Fatalf("after the skip: %+v", view)
	}
	s.later(25 * time.Hour)
	s.run()
	titles := s.titles()
	if _, ok := titles["Two"]; ok || titles["Three"].State != InProgress {
		t.Fatalf("a day later: %+v", titles)
	}
	if err := s.service.Unskip("r|movie:2"); err != nil {
		t.Fatal(err)
	}
	if err := s.service.Unskip("r|movie:2"); err != ErrNotSkipped {
		t.Fatalf("undone twice: %v", err)
	}
	s.later(25 * time.Hour)
	s.run()
	if s.titles()["Two"].State != InProgress {
		t.Fatal("undone: not added")
	}
}

// A wish skipped isn't added either.
func TestSkipWish(t *testing.T) {
	s := newSetup(t, config.AddingOn, func(c *config.Config) { c.Adding.TitlesPerDay = 1 })
	s.service.Room = func(root string, _, _ bool) string { return "Its disk has no room" }
	s.fake.wishes = []map[string]any{film(4, "Wished")}
	s.run()
	if err := s.service.Skip("r|movie:4"); err != nil {
		t.Fatal(err)
	}
	s.service.Room = nil
	s.later(RunEvery)
	s.run()
	if len(s.titles()) != 0 {
		t.Fatalf("a skipped wish added: %v", s.titles())
	}
}

// Root folders without a limit of their own share one count, within a run
// too: under a limit of 1, a film and a series, one goes (in dry run, where
// nothing is recorded, the run's own count is all there is).
func TestSharedDayLimit(t *testing.T) {
	s := newSetup(t, config.AddingDryRun, func(c *config.Config) { c.Adding.TitlesPerDay = 1 })
	s.fake.suggestions = append([]map[string]any{film(1, "Heat")}, show(10, 100, "Dark", 1)...)
	s.run()
	view, _ := s.service.View()
	if len(view.Next) != 2 || !strings.Contains(view.Next[0].Holding, "Dry run") || !strings.Contains(view.Next[1].Holding, "day's limit") {
		t.Fatalf("next: %+v", view.Next)
	}
}

// A title is kept the moment it's added, before the run ends: a run
// stopped midway (a restart) doesn't lose it.
func TestSavedAsAdded(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.fake.suggestions = []map[string]any{film(1, "Heat")}
	cfg := s.service.inv.Config()
	a := s.service.read(context.Background(), cfg)
	if _, _, err := s.service.add(context.Background(), cfg, nil, a, false); err != nil {
		t.Fatal(err)
	}
	if titles := s.titles(); titles["Heat"].State != InProgress {
		t.Fatalf("not kept as added: %v", titles)
	}
}

// Wishes prevail: past the day's limit, past AddsPerRun, in a folder over
// its share, all go, and count toward the day, so suggestions get only
// what's left; a disk past its critical threshold stops them too.
func TestWishesPrevail(t *testing.T) {
	s := newSetup(t, config.AddingOn, func(c *config.Config) { c.Adding.TitlesPerDay = 3 })
	over := true
	s.service.Room = func(root string, _, wish bool) string {
		if over && !wish {
			return "Its root folder is over its share"
		}
		return ""
	}
	for i := 1; i <= AddsPerRun+2; i++ {
		s.fake.wishes = append(s.fake.wishes, film(100+i, "Wish "+strconv.Itoa(i)))
	}
	s.fake.suggestions = []map[string]any{film(1, "Heat")}
	s.run()
	titles := s.titles()
	if len(titles) != AddsPerRun+2 {
		t.Fatalf("wishes added: %d", len(titles))
	}
	// Room again, but the day is used up by the wishes: Heat waits.
	over = false
	s.later(RunEvery)
	s.run()
	if _, ok := s.titles()["Heat"]; ok {
		t.Fatal("a suggestion added past a day the wishes used")
	}
	view, _ := s.service.View()
	if len(view.Next) != 1 || !strings.Contains(view.Next[0].Holding, "day's limit") {
		t.Fatalf("next: %+v", view.Next)
	}
	// Past critical, a wish waits too.
	s.service.Room = func(string, bool, bool) string { return "Its disk is past its critical threshold" }
	s.fake.wishes = append(s.fake.wishes, film(200, "Late wish"))
	s.later(RunEvery)
	s.run()
	if _, ok := s.titles()["Late wish"]; ok {
		t.Fatal("a wish added past critical")
	}
}

// A real run counts each title once toward the day: under a limit of 2,
// two suggestions go in one run.
func TestDayCountedOnce(t *testing.T) {
	s := newSetup(t, config.AddingOn, func(c *config.Config) { c.Adding.TitlesPerDay = 2 })
	s.fake.suggestions = []map[string]any{film(1, "One"), film(2, "Two"), film(3, "Three")}
	s.run()
	if titles := s.titles(); len(titles) != 2 {
		t.Fatalf("titles: %v", titles)
	}
}

// Next lists films and series apart, each its first nextShown: series
// ranked above every film don't push the films off it.
func TestNextByKind(t *testing.T) {
	s := newSetup(t, config.AddingOn)
	s.service.Room = func(string, bool, bool) string { return "Its disk is past its critical threshold" }
	for i := 1; i <= nextShown+2; i++ {
		s.fake.suggestions = append(s.fake.suggestions, show(1000+i, 2000+i, "Series "+strconv.Itoa(i), 1)...)
	}
	s.fake.suggestions = append(s.fake.suggestions, film(1, "Heat"), film(2, "Ronin"))
	s.run()
	view, _ := s.service.View()
	kinds := map[string]int{}
	for _, row := range view.Next {
		kinds[string(row.Kind)]++
	}
	if kinds["movie"] != 2 || kinds["series"] != nextShown {
		t.Fatalf("next: %v", kinds)
	}
}
