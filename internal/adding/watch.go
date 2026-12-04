package adding

import (
	"context"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/services/overfin"
	"github.com/overfin/overtide/internal/services/sonarr"
)

// watch brings each title still watched up to date from what the run
// read; a title whose service couldn't be read stays as it was. It
// changes nothing in Radarr or Sonarr, but for a series of Overtide's own
// that stopped progressing before its first season was complete: that one
// is removed, files included, when removal is automatic (in "confirm" or
// off, what it has stays), and once Overfin no longer holds it for a last
// watch (not in dry run, which removes nothing; never one tagged
// overtide-keep).
func (service *Service) watch(ctx context.Context, titles []Title, a arrs, removal config.RemovalConfig, dryRun bool) []Title {
	now := service.now()
	avoid := service.times(avoidKey)
	avoided := false
	for i := range titles {
		title := &titles[i]
		if !title.State.active() {
			continue
		}
		switch title.Kind {
		case model.Movie:
			state, ok := a.radarrs[title.ServiceID]
			if !ok {
				a.serviceGone(title, now)
				continue
			}
			movie, there := state.byID[title.ArrID]
			if !there {
				title.State, title.DoneAt, title.Why = Gone, now, "No longer in Radarr"
				continue
			}
			title.Wanted, title.Have, title.Downloading = 1, 0, state.queued[movie.ID]
			switch {
			case movie.HasFile:
				title.Have, title.State, title.DoneAt, title.Downloading = 1, Complete, now, false
			case title.Downloading:
				title.State, title.ProgressAt = InProgress, now
			case !movie.IsAvailable:
				title.State, title.ProgressAt, title.ReleaseAt = NotOut, now, movie.Release()
			case title.State == NotFound:
			case now.Sub(title.ProgressAt) >= Stalled:
				title.State, title.DoneAt, title.Why = NotFound, now, "Nothing found; Radarr keeps looking for it"
			default:
				title.State = InProgress
			}
		case model.Series:
			state, ok := a.sonarrs[title.ServiceID]
			if !ok {
				a.serviceGone(title, now)
				continue
			}
			series, there := state.byID[title.ArrID]
			if !there {
				title.State, title.DoneAt, title.Why = Gone, now, "No longer in Sonarr"
				continue
			}
			have, wanted, firstDone := progress(series, title.Seasons)
			if have > title.Have {
				title.ProgressAt = now
			}
			title.Have, title.Wanted, title.Downloading = have, wanted, state.queued[series.ID]
			idle := now.Sub(title.ProgressAt)
			switch {
			case wanted == 0:
				// Nothing aired yet.
				title.State, title.ProgressAt, title.ReleaseAt = NotOut, now, nextAiring(series)
			case have >= wanted && !title.Downloading:
				title.State, title.DoneAt = Complete, now
			case (!title.Downloading && idle >= Stalled) || idle >= StalledQueued:
				// A wished series is never removed for stalling (user,
				// 2026-11-29): someone asked for it, so what arrived stays.
				if firstDone || !title.Ours || state.kept[series.ID] || title.Wish {
					title.State, title.DoneAt, title.Why = Kept, now, "Stopped progressing; what it has stays"
					continue
				}
				// Removing is the removal settings' to allow (decided
				// 2026-12-03): only automatic removal removes it.
				if removal.AutoMode != config.RemovalAutoAuto {
					title.State, title.DoneAt, title.Why = Kept, now, "Stopped progressing; automatic removal is off, so what it has stays"
					continue
				}
				if dryRun || removal.DryRun {
					log.Printf("[adding] dry run: would remove %q, stopped progressing before its first season was complete", title.Name)
					continue
				}
				// Someone partway through what arrived: it waits for a last
				// watch, asked again next run (Overfin can't answer: the same).
				if held, err := service.heldForLastWatch(series.TVDBID); err != nil || held {
					if err != nil {
						log.Printf("[adding] asking Overfin whether %q waits for a last watch: %v", title.Name, err)
					}
					continue
				}
				// Never while a removal changes the files (SECURITY.md rule 27).
				release := service.inv.LockFiles()
				err := state.client.WithContext(ctx).DeleteSeries(series.ID)
				release()
				if err != nil {
					log.Printf("[adding] removing %q, which stopped progressing: %v", title.Name, err)
					continue
				}
				log.Printf("[adding] removed %q: stopped progressing before its first season was complete (%d of %d episodes)", title.Name, have, wanted)
				title.State, title.DoneAt, title.Why = Removed, now, "Stopped progressing before its first season was complete"
				avoid[title.id()] = now.Add(Avoid)
				avoided = true
			default:
				title.State = InProgress
			}
		}
	}
	if avoided {
		if err := service.saveTimes(avoidKey, avoid); err != nil {
			log.Printf("[adding] keeping the series removed: %v", err)
		}
	}
	return titles
}

// serviceGone ends a title whose Radarr or Sonarr wasn't read: left as it
// was while that service only couldn't be read, gone once it's no longer
// in the settings (removed, or replaced by another), so it doesn't stay in
// progress, holding a place, forever.
func (a arrs) serviceGone(title *Title, now time.Time) {
	if _, failed := a.errs[title.ServiceID]; failed {
		return
	}
	title.State, title.DoneAt, title.Why = Gone, now, "Its service was removed from the settings"
}

// progress is a series' episodes with a file and wanted, over the seasons
// asked (all but specials when none are), and whether its first season
// with episodes is complete.
func progress(series sonarr.Series, only []int) (have, wanted int, firstDone bool) {
	first := -1
	for _, season := range series.Seasons {
		n := season.Number
		if n == 0 || (len(only) > 0 && !slices.Contains(only, n)) || (len(only) == 0 && !season.Monitored) {
			continue
		}
		files, want := season.Statistics.Files, season.Statistics.Wanted
		wanted += want
		have += min(files, want)
		if want > 0 && (first < 0 || n < first) {
			first, firstDone = n, files >= want
		}
	}
	return have, wanted, firstDone
}

// nextAiring is when a series' next episode airs, when Sonarr knows.
func nextAiring(series sonarr.Series) (at time.Time) {
	for _, season := range series.Seasons {
		if next := season.Statistics.NextAiring; next != nil && (at.IsZero() || next.Before(at)) {
			at = *next
		}
	}
	return at
}

// heldForLastWatch asks Overfin whether a series (by TVDB ID) waits for a
// last watch; not held without Overfin, or without the ID.
func (service *Service) heldForLastWatch(tvdb int) (bool, error) {
	client := service.inv.OverfinClient()
	if !client.Configured() || tvdb <= 0 {
		return false, nil
	}
	answers, err := client.Departures([]overfin.Departure{{Kind: "series", TVDB: strconv.Itoa(tvdb)}})
	if err != nil {
		return false, err
	}
	return len(answers) == 1 && !answers[0].HoldUntil.IsZero(), nil
}
