package adding

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/services/overfin"
)

// WishRetry is how long after a wish stopped (not found, kept as it is,
// or gone from Radarr or Sonarr) Overfin waits before handing it again:
// told as its next try, so it isn't handed back at once.
const WishRetry = 30 * 24 * time.Hour

// nextTry is when Overfin may hand a wish that stopped again; zero for one
// that hasn't stopped.
func nextTry(title Title, now time.Time) time.Time {
	if title.State != NotFound && title.State != Kept && title.State != Removed && title.State != Gone {
		return time.Time{}
	}
	from := title.DoneAt
	if from.IsZero() {
		from = now
	}
	return from.Add(WishRetry)
}

// wishState is what to tell Overfin of a wish: downloading, not out yet
// (with its release day), not found (also once it stopped, or is gone from
// Radarr or Sonarr: Overfin would otherwise keep its last state, say
// downloading, for good), or waiting (searched for); "" once it's complete
// (Overfin sees it arrive itself).
func wishState(title Title) (state, release string) {
	switch title.State {
	case InProgress:
		if title.Downloading {
			return overfin.WishDownloading, ""
		}
		return overfin.WishWaiting, ""
	case NotOut:
		if !title.ReleaseAt.IsZero() {
			release = title.ReleaseAt.UTC().Format(time.DateOnly)
		}
		return overfin.WishUnreleased, release
	case NotFound, Kept, Removed, Gone:
		return overfin.WishNotFound, ""
	}
	return "", ""
}

// reportWishes tells Overfin what became of each wish whose state changed
// since it was last told: each season of a series on its own. A wish
// still looked for that no one wishes for any more stays as it is in
// Radarr or Sonarr, and stops being a wish. Never in dry run, which
// changes nothing.
func (service *Service) reportWishes(ctx context.Context, cfg config.Config, titles []Title, dryRun bool) []Title {
	if dryRun || cfg.Overfin.URL == "" {
		return titles
	}
	client := service.inv.OverfinClient().WithContext(ctx)
	for i := range titles {
		title := &titles[i]
		if !title.Wish || title.WishTMDB == 0 {
			continue
		}
		state, release := wishState(*title)
		told := fmt.Sprintf("%s %s", state, release)
		if state == "" || told == title.Reported {
			continue
		}
		wished, failed := false, false
		tell := func(season *int) {
			switch err := client.WishStatus(title.WishTMDB, season, state, nextTry(*title, time.Now()), release); {
			case errors.Is(err, overfin.ErrNotWished):
			case err != nil:
				log.Printf("[adding] telling Overfin about wish %q: %v", title.Name, err)
				failed = true
			default:
				wished = true
			}
		}
		if title.Kind == model.Series {
			for _, n := range title.WishSeasons {
				tell(&n)
			}
		} else {
			tell(nil)
		}
		if failed {
			continue
		}
		title.Reported = told
		if !wished {
			title.Wish = false
		}
	}
	return titles
}
