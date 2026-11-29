// Package protection says what may be removed: each title's protections
// (kept, just added, not scored by Overfin) and each torrent's. Titles carry
// Overfin's score as it comes (their Retention Value), for the cleanup
// order; Overtide values nothing itself and stores nothing of it.
package protection

import (
	"fmt"
	"sort"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
)

// serviceAllowsRemoval reports whether serviceID's own service has checked
// "Include in cleanup plans" — an unknown or empty serviceID fails closed,
// the same as a removed/never-configured service would.
func serviceAllowsRemoval(configuration config.Config, serviceID string) bool {
	for _, service := range configuration.Services {
		if service.ID == serviceID {
			return service.AllowAutomaticRemoval
		}
	}
	return false
}

// ApplyMedia assigns each title its Retention Value: Overfin's score.
// Overtide doesn't value titles itself; Overfin does (what people watch,
// ask for and like), and Overtide weighs that against storage and torrents.
// Without Overfin, nothing is scored, so
// everything is protected. Cleanup ordering is lowest value first, the
// larger title first on a tie.
func ApplyMedia(mediaItems []model.Media, configuration config.Config) {
	for mediaIndex := range mediaItems {
		mediaItem := &mediaItems[mediaIndex]
		mediaItem.RetentionValueReasons = nil
		mediaItem.Protected = false
		mediaItem.ProtectionReason = ""
		mediaItem.RemovalRestricted = !serviceAllowsRemoval(configuration, mediaItem.ServiceID)
		applyOverfinValue(mediaItem, configuration)
		applyJustAdded(mediaItem, now())
	}
	sort.SliceStable(mediaItems, func(leftIndex, rightIndex int) bool {
		leftMedia, rightMedia := mediaItems[leftIndex], mediaItems[rightIndex]
		if leftMedia.RetentionValue != rightMedia.RetentionValue {
			return leftMedia.RetentionValue < rightMedia.RetentionValue
		}
		return leftMedia.SizeBytes > rightMedia.SizeBytes
	})
}

// JustAddedFor is how long every title is protected from removal after it
// arrived, whoever brought it in (adding, an import list, the operator by
// hand: user, 2026-11-29), counted from its newest file: a film, or each
// season on its own, so a download that waited still gets its time to be
// watched.
const JustAddedFor = 30 * 24 * time.Hour

// justAdded is that protection's reason.
const justAdded = "Just added"

// now is the clock JustAddedFor counts on; tests set it.
var now = time.Now

// applyJustAdded protects every title for JustAddedFor after its files
// came: a film whole, a series season by season. What's protected already
// keeps its reason.
func applyJustAdded(mediaItem *model.Media, at time.Time) {
	recent := func(added time.Time) (model.Reason, bool) {
		until := added.Add(JustAddedFor)
		if added.IsZero() || !at.Before(until) {
			return model.Reason{}, false
		}
		return model.Reason{Label: justAdded, Value: "until " + until.Local().Format("Jan 2"),
			Note: "Just arrived: kept 30 days after its files came, to give people time to watch it."}, true
	}
	if mediaItem.Type != model.Series || len(mediaItem.Seasons) == 0 {
		if reason, ok := recent(mediaItem.FilesAddedAt); ok {
			mediaItem.RetentionValueReasons = append(mediaItem.RetentionValueReasons, reason)
			if !mediaItem.Protected {
				mediaItem.Protected, mediaItem.ProtectionReason = true, justAdded
			}
		}
		return
	}
	for i := range mediaItem.Seasons {
		season := &mediaItem.Seasons[i]
		if reason, ok := recent(season.FilesAddedAt); ok {
			season.RetentionValueReasons = append(season.RetentionValueReasons, reason)
			if !season.Protected {
				season.Protected, season.ProtectionReason = true, justAdded
			}
		}
	}
}

// notValued is the protection of what Overfin didn't score: never removed
// automatically on a guess.
const notValued = "Not valued by Overfin"

// applyOverfinValue makes Overfin's scores the Retention Value: a film's
// score, each season's own, a series' best season's. Overfin weighs what
// people watch, ask for and like; Overtide weighs that against storage and
// torrents. What the operator kept is
// protected; anything Overfin didn't score is protected, with the highest
// value.
func applyOverfinValue(mediaItem *model.Media, configuration config.Config) {
	if model.HasTag(mediaItem.Tags, model.TagKeep) || configuration.IsKept(config.KeptMediaKey(string(mediaItem.Type), mediaItem.ServiceID, mediaItem.SourceID)) {
		mediaItem.Protected = true
		mediaItem.ProtectionReason = "Kept"
		mediaItem.RetentionValueReasons = append(mediaItem.RetentionValueReasons, model.Reason{Label: "Kept", Value: "tagged " + model.TagKeep})
	}
	scored := func(score float64) model.Reason {
		return model.Reason{Label: "Overfin value", Value: fmt.Sprintf("%.1f/100", score), Points: score,
			Note: "Overfin's score: what people watch, ask for and like."}
	}
	unscored := model.Reason{Label: notValued, Value: "no score", Points: 100,
		Note: "Overfin has no score for it (not in its libraries, or not matched by TMDB or TVDB ID), so it's never removed automatically."}
	if mediaItem.Type != model.Series || len(mediaItem.Seasons) == 0 {
		if mediaItem.OverfinScore == nil {
			mediaItem.RetentionValue = 100
			mediaItem.RetentionValueReasons = append(mediaItem.RetentionValueReasons, unscored)
			if !mediaItem.Protected {
				mediaItem.Protected, mediaItem.ProtectionReason = true, notValued
			}
			return
		}
		mediaItem.RetentionValue = *mediaItem.OverfinScore
		mediaItem.RetentionValueReasons = append(mediaItem.RetentionValueReasons, scored(*mediaItem.OverfinScore))
		return
	}
	best, found := 0.0, false
	for i := range mediaItem.Seasons {
		season := &mediaItem.Seasons[i]
		season.Protected, season.ProtectionReason = mediaItem.Protected, mediaItem.ProtectionReason
		season.RemovalRestricted = mediaItem.RemovalRestricted
		season.RetentionValueReasons = append([]model.Reason(nil), mediaItem.RetentionValueReasons...)
		score, ok := mediaItem.OverfinSeasonScores[season.Number]
		if !ok {
			season.RetentionValue = 100
			season.RetentionValueReasons = append(season.RetentionValueReasons, unscored)
			if !season.Protected {
				season.Protected, season.ProtectionReason = true, notValued
			}
			continue
		}
		season.RetentionValue = score
		season.RetentionValueReasons = append(season.RetentionValueReasons, scored(score))
		if !found || score > best {
			best, found = score, true
		}
	}
	if !found {
		mediaItem.RetentionValue = 100
		mediaItem.RetentionValueReasons = append(mediaItem.RetentionValueReasons, unscored)
		if !mediaItem.Protected {
			mediaItem.Protected, mediaItem.ProtectionReason = true, notValued
		}
		return
	}
	mediaItem.RetentionValue = best
	mediaItem.RetentionValueReasons = append(mediaItem.RetentionValueReasons, model.Reason{Label: "Overfin value", Value: fmt.Sprintf("%.1f/100", best),
		Points: best, Note: "Its best season's score, from Overfin."})
}
