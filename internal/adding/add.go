package adding

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/services/arr"
	"github.com/overfin/overtide/internal/services/overfin"
	"github.com/overfin/overtide/internal/services/sonarr"
)

const (
	// wishesMax and suggestionsMax are how many wishes and suggestions are
	// read: Overfin's most for wishes; for suggestions, enough to get past
	// those skipped (already there, cooling down).
	wishesMax      = 200
	suggestionsMax = 400
	// nextShown is how many titles still to come the page shows, of each
	// kind: films and series are apart, as Radarr and Sonarr are.
	nextShown = 10
)

// candidate is a title Overfin would like added: a wish, or a suggestion.
type candidate struct {
	overfin.Missing
	Wish bool
}

// NextRow is a title still to come, for the page: what holds it back, ""
// when it's only waiting its turn.
type NextRow struct {
	// ID names it for Skip: its service and key.
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Kind model.MediaType `json:"kind"`
	Wish bool            `json:"wish"`
	// Holding is why it isn't added now, "" when nothing does but its turn.
	Holding string `json:"holding,omitempty"`
}

// where is where a candidate goes: its service, root folder and quality
// profile, and its key there.
type where struct {
	serviceID string
	root      string
	profile   int
	key       string
}

// destination is where a candidate goes, as the Adding settings say
// (config.DestinationFor), else the first Radarr or Sonarr with its only
// root folder and quality profile. False when it can't go anywhere: no
// such service, or a series Overfin knows no TheTVDB ID for (Sonarr needs
// it).
func (service *Service) destination(cfg config.Config, c candidate) (where, error) {
	serviceType, key := "radarr", movieKey(c.TMDB)
	if c.Kind == model.Series {
		if c.TVDB <= 0 {
			return where{}, fmt.Errorf("overfin knows no TheTVDB ID for it, which Sonarr needs")
		}
		serviceType, key = "sonarr", seriesKey(c.TVDB)
	}
	if d, ok := cfg.DestinationFor(serviceType, c.Categories); ok {
		return where{d.ServiceID, d.RootFolder, d.QualityProfileID, key}, nil
	}
	services := cfg.ServicesOfType(serviceType)
	if len(services) == 0 {
		return where{}, fmt.Errorf("no %s", map[string]string{"radarr": "Radarr", "sonarr": "Sonarr"}[serviceType])
	}
	client, err := service.arrClient(services[0].ID)
	if err != nil {
		return where{}, err
	}
	root, profile, err := client.Destination()
	if err != nil {
		return where{}, err
	}
	return where{services[0].ID, root, profile, key}, nil
}

func (service *Service) arrClient(id string) (*arr.Client, error) {
	if r, err := service.inv.RadarrClient(id); err == nil {
		return r.Client, nil
	}
	s, err := service.inv.SonarrClient(id)
	if err != nil {
		return nil, err
	}
	return s.Client, nil
}

// candidates are the wishes, in Overfin's turns, then its suggestions, in
// its order. The suggestions (and what left the libraries, their
// cooldown) are read every ReadEvery, the wishes every run. If Overfin
// can't be read, the run adds nothing it would have needed it for.
func (service *Service) candidates(ctx context.Context, cfg config.Config) ([]candidate, error) {
	client := service.inv.OverfinClient().WithContext(ctx)
	var problems []error
	wishes, err := client.Wishes(wishesMax)
	if err != nil {
		problems = append(problems, fmt.Errorf("overfin's wishes (its key needs \"Wishes to fetch\"): %w", err))
	}
	if service.suggestedAt.IsZero() || service.now().Sub(service.suggestedAt) >= ReadEvery {
		suggested, err := client.Suggestions(suggestionsMax)
		if err != nil {
			problems = append(problems, fmt.Errorf("overfin's suggestions: %w", err))
		} else {
			service.suggested, service.suggestedAt = nil, service.now()
			for _, m := range suggested {
				service.suggested = append(service.suggested, candidate{Missing: m})
			}
			service.recordLeft(ctx, cfg)
		}
	}
	out := make([]candidate, 0, len(wishes)+len(service.suggested))
	for _, m := range wishes {
		out = append(out, candidate{Missing: m, Wish: true})
	}
	return append(out, service.suggested...), errors.Join(problems...)
}

// recordLeft keeps in the history every title that left the libraries
// within Cooldown, as Overfin's history has it, at its last departure: it
// isn't taken from the suggestions again before the cooldown ends,
// whoever removed it. A film counts for every Radarr, a series for every
// Sonarr. If Overfin can't say, the history stays as it was.
func (service *Service) recordLeft(ctx context.Context, cfg config.Config) {
	left, err := service.inv.OverfinClient().WithContext(ctx).LeftSince(service.now().Add(-Cooldown))
	if err != nil {
		log.Printf("[adding] what left the libraries, from Overfin (its key needs \"What came and went\"): %v", err)
		return
	}
	history := service.times(historyKey)
	for id, at := range history {
		if service.now().Sub(at) > Cooldown {
			delete(history, id)
		}
	}
	for _, title := range left {
		serviceType, key := "radarr", movieKey(title.ID)
		if title.Kind == model.Series {
			serviceType, key = "sonarr", seriesKey(title.ID)
		}
		for _, svc := range cfg.ServicesOfType(serviceType) {
			id := svc.ID + "|" + key
			if at, ok := history[id]; !ok || title.At.After(at) {
				history[id] = title.At
			}
		}
	}
	if err := service.saveTimes(historyKey, history); err != nil {
		log.Printf("[adding] keeping what left the libraries: %v", err)
	}
}

// add adds the next titles, in order, and says what's still to come.
// Wishes prevail: one goes whatever the day's limit, the series in
// progress, AddsPerRun or its folder's share, only a disk past its
// critical threshold stops it; it counts toward the day, so suggestions
// get what wishes leave. A suggestion waits for the day's limit of its
// root folder, its folder's share and, for a series, a free place among
// SeriesAtOnce.
// A wish for a title Radarr or Sonarr already has, without its files, has
// it monitored and searched for; a suggestion already there is skipped. A
// wish for a title Overtide already follows joins it (joinWish). A series
// takes its place among SeriesAtOnce from when it's added, aired or not.
// In dry run nothing is added: the page says what would be.
func (service *Service) add(ctx context.Context, cfg config.Config, titles []Title, a arrs, dryRun bool) ([]Title, []NextRow, error) {
	if cfg.Overfin.URL == "" {
		return titles, nil, nil
	}
	candidates, readErr := service.candidates(ctx, cfg)
	now := service.now()
	known := map[string]int{}
	seriesInProgress := 0
	for i, title := range titles {
		known[title.id()] = i
		if title.takesSeriesPlace() {
			seriesInProgress++
		}
	}
	history, avoid := service.times(historyKey), service.times(avoidKey)
	skipped := service.skipped()
	// added: suggestions added this run (AddsPerRun; wishes aren't held).
	added := 0
	// What dry run would have added toward the day's limit (nothing is
	// recorded then), by count (countKey): folders without a limit of
	// their own share one.
	perRoot := map[string]int{}
	var next []NextRow
	shown := map[model.MediaType]int{}
	show := func(row NextRow) {
		if shown[row.Kind] < nextShown {
			shown[row.Kind]++
			next = append(next, row)
		}
	}
	seen := map[string]bool{}
	for _, c := range candidates {
		if !c.Wish && shown[model.Movie] >= nextShown && shown[model.Series] >= nextShown && added >= AddsPerRun {
			break // wishes come first: none is left out
		}
		to, err := service.destination(cfg, c)
		if err != nil {
			if c.Wish {
				log.Printf("[adding] wish %q: %v", c.Name, err)
			}
			continue
		}
		id := to.serviceID + "|" + to.key
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, ok := skipped[id]; ok {
			continue
		}
		if i, ok := known[id]; ok && (titles[i].State.active() || titles[i].State == Complete || titles[i].State == Kept || !c.Wish) {
			// Already added, or done with and only suggested. A wish for it
			// joins it.
			if c.Wish {
				changed, why := service.joinWish(ctx, a, &titles[i], c, dryRun, func() string {
					return service.holding(cfg, a, to, c, perRoot, seriesInProgress, dryRun)
				})
				if why != "" {
					show(NextRow{ID: id, Name: c.Name, Kind: c.Kind, Wish: true, Holding: why})
				}
				if changed {
					if err := service.save(titles); err != nil {
						log.Printf("[adding] keeping %q: %v", c.Name, err)
					}
				}
			}
			continue
		}
		if !c.Wish && (now.Sub(history[id]) < Cooldown || now.Before(avoid[id])) {
			continue
		}
		have, there := service.present(a, to, c)
		if there && (have || !c.Wish) {
			continue // Radarr or Sonarr has it: theirs
		}
		row := NextRow{ID: id, Name: c.Name, Kind: c.Kind, Wish: c.Wish}
		row.Holding = service.holding(cfg, a, to, c, perRoot, seriesInProgress, dryRun)
		if row.Holding != "" || (!c.Wish && added >= AddsPerRun) {
			show(row)
			continue
		}
		if dryRun {
			row.Holding = "Dry run: would be added now"
			show(row)
		} else {
			// Skipped while this run went: left out.
			if _, ok := service.skipped()[id]; ok {
				continue
			}
			title, err := service.addOne(ctx, a, to, c, there)
			if err != nil {
				log.Printf("[adding] adding %q: %v", c.Name, err)
				row.Holding = "Couldn't be added: " + err.Error()
				show(row)
				continue
			}
			log.Printf("[adding] added %q to %s", title.Name, to.serviceID)
			if i, ok := known[id]; ok {
				titles[i] = title
			} else {
				known[id] = len(titles)
				titles = append(titles, title)
			}
			// Saved at once: a run stopped before its end (a restart) mustn't
			// lose what it added.
			if err := service.save(titles); err != nil {
				log.Printf("[adding] keeping %q: %v", title.Name, err)
			}
			if err := service.recordStarted(to.root, 1); err != nil {
				log.Printf("[adding] counting %q toward the day's limit: %v", c.Name, err)
			}
		}
		// A wish counts toward the day too, so suggestions get only what
		// wishes leave; nothing of the day holds a wish back. Added for
		// real, it's recorded (recordStarted); in dry run, nothing is, and
		// the run counts it itself.
		if dryRun {
			perRoot[countKey(cfg, service.rootOf(to.root))]++
		}
		if !c.Wish {
			added++
			if c.Kind == model.Series {
				seriesInProgress++
			}
		}
	}
	return titles, next, readErr
}

// present reports whether Radarr or Sonarr has the candidate, and if so
// whether it has what's wanted of it: a film its file, a series the
// seasons wished (every aired episode), or any file at all for a
// suggestion.
func (service *Service) present(a arrs, to where, c candidate) (have, there bool) {
	if c.Kind == model.Movie {
		state, ok := a.radarrs[to.serviceID]
		if !ok {
			return false, true // unknown: never added twice
		}
		movie, there := state.byTMDB[c.TMDB]
		return there && movie.HasFile, there
	}
	state, ok := a.sonarrs[to.serviceID]
	if !ok {
		return false, true
	}
	series, there := state.byTVDB[c.TVDB]
	if !there {
		return false, false
	}
	if !c.Wish {
		return true, true
	}
	got, wanted, _ := progress(series, c.Seasons)
	return wanted > 0 && got >= wanted, true
}

// joinWish makes a wish of a title Overtide already follows (a suggestion
// added, a series done, a wish for its other seasons): from then on it's
// a wish, told to Overfin again, and the wished seasons Sonarr doesn't
// follow for it yet are monitored and searched for, the title in progress
// again. It reports whether the title changed, and why those seasons wait
// ("" when nothing does). In dry run nothing changes.
func (service *Service) joinWish(ctx context.Context, a arrs, title *Title, c candidate, dryRun bool, holding func() string) (changed bool, why string) {
	var missing []int
	if state, ok := a.sonarrs[title.ServiceID]; ok && title.Kind == model.Series {
		if series, there := state.byID[title.ArrID]; there {
			for _, n := range c.Seasons {
				if (len(title.Seasons) > 0 && !slices.Contains(title.Seasons, n)) || !seasonMonitored(series, n) {
					missing = append(missing, n)
				}
			}
		}
		if len(missing) > 0 {
			if dryRun {
				return false, "Dry run: its wished seasons would be searched for now"
			}
			if why := holding(); why != "" {
				return false, why
			}
			if err := state.client.WithContext(ctx).WantSeasons(title.ArrID, missing); err != nil {
				log.Printf("[adding] wish %q: searching for seasons %v: %v", title.Name, missing, err)
				return false, "Couldn't be searched for: " + err.Error()
			}
			log.Printf("[adding] wish %q: seasons %v searched for", title.Name, missing)
			if len(title.Seasons) > 0 {
				title.Seasons = union(title.Seasons, missing)
			}
			if !title.State.active() {
				title.State, title.DoneAt, title.Why = InProgress, time.Time{}, ""
			}
			title.ProgressAt = service.now()
			changed = true
		}
	}
	if dryRun {
		return false, ""
	}
	seasons := union(title.WishSeasons, c.Seasons)
	if !title.Wish || title.WishTMDB != c.TMDB || !slices.Equal(seasons, title.WishSeasons) {
		title.Wish, title.WishTMDB, title.WishSeasons = true, c.TMDB, seasons
		changed = true
	}
	if changed {
		title.Reported = "" // told again, each season
	}
	return changed, ""
}

// seasonMonitored reports whether Sonarr follows the series' season n.
func seasonMonitored(series sonarr.Series, n int) bool {
	for _, season := range series.Seasons {
		if season.Number == n {
			return season.Monitored
		}
	}
	return false
}

// union is the numbers in a or b, sorted, each once.
func union(a, b []int) []int {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// holding is why the candidate can't be added now, "" when it can.
func (service *Service) holding(cfg config.Config, a arrs, to where, c candidate, perRoot map[string]int, seriesInProgress int, dryRun bool) string {
	if _, ok := a.errs[to.serviceID]; ok {
		return "Its service couldn't be read"
	}
	if service.Room != nil {
		if why := service.Room(to.root, dryRun, c.Wish); why != "" {
			return why
		}
	}
	if c.Wish {
		return ""
	}
	if ok, until := service.DailyLimit(to.root, perRoot[countKey(cfg, service.rootOf(to.root))]+1); !ok {
		if until.IsZero() {
			return fmt.Sprintf("The day's limit of %d titles in %s is reached", cfg.TitlesPerDayFor(service.rootOf(to.root)), to.root)
		}
		return fmt.Sprintf("The day's limit of %d titles in %s is reached, until %s", cfg.TitlesPerDayFor(service.rootOf(to.root)), to.root, until.Local().Format("15:04"))
	}
	if c.Kind == model.Series && seriesInProgress >= SeriesAtOnce {
		return fmt.Sprintf("%d series are in progress already: it starts when one is done", SeriesAtOnce)
	}
	return ""
}

// addOne adds the candidate (or, a wish for a title already there, has it
// monitored and searched for), tagged overtide-requested for a wish,
// overtide-added else.
func (service *Service) addOne(ctx context.Context, a arrs, to where, c candidate, there bool) (Title, error) {
	now := service.now()
	tag := model.TagAdded
	if c.Wish {
		tag = model.TagRequested
	}
	title := Title{ServiceID: to.serviceID, Key: to.key, Kind: c.Kind, Name: c.Name, State: InProgress, AddedAt: now, ProgressAt: now}
	if c.Wish {
		title.Wish, title.WishTMDB, title.WishSeasons = true, c.TMDB, slices.Clone(c.Seasons)
	}
	if c.Kind == model.Movie {
		state := a.radarrs[to.serviceID]
		client := state.client.WithContext(ctx)
		if there {
			movie := state.byTMDB[c.TMDB]
			title.ArrID = movie.ID
			return title, client.WantMovie(movie.ID)
		}
		lookup, err := client.LookupMovie(c.TMDB)
		if err != nil {
			return title, err
		}
		tagID, err := client.EnsureTag(tag)
		if err != nil {
			return title, err
		}
		title.Year, title.Ours = lookup.Year, true
		if title.Name == "" {
			title.Name = lookup.Title
		}
		title.ArrID, err = client.AddMovie(lookup, to.root, to.profile, tagID)
		if err != nil {
			// Radarr may have added it all the same (it answered too late,
			// say): there with Overtide's tag, it's Overtide's.
			if movie, ok, lookErr := client.MovieByTMDB(c.TMDB); lookErr == nil && ok && slices.Contains(movie.Tags, tagID) {
				log.Printf("[adding] adding %q: %v; Radarr has it, tagged %s: kept as added", title.Name, err, tag)
				title.ArrID, err = movie.ID, nil
			}
		}
		return title, err
	}
	state := a.sonarrs[to.serviceID]
	client := state.client.WithContext(ctx)
	if there {
		series := state.byTVDB[c.TVDB]
		title.ArrID, title.Seasons = series.ID, slices.Clone(c.Seasons)
		return title, client.WantSeasons(series.ID, c.Seasons)
	}
	lookup, err := client.LookupSeries(c.TVDB)
	if err != nil {
		return title, err
	}
	tagID, err := client.EnsureTag(tag)
	if err != nil {
		return title, err
	}
	title.Year, title.Ours = lookup.Year, true
	if title.Name == "" {
		title.Name = lookup.Title
	}
	title.ArrID, err = client.AddSeries(lookup, to.root, to.profile, tagID)
	if err != nil {
		if series, ok, lookErr := client.SeriesByTVDB(c.TVDB); lookErr == nil && ok && slices.Contains(series.Tags, tagID) {
			log.Printf("[adding] adding %q: %v; Sonarr has it, tagged %s: kept as added", title.Name, err, tag)
			title.ArrID, err = series.ID, nil
		}
	}
	return title, err
}
