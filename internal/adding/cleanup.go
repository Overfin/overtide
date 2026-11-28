package adding

import (
	"context"
	"log"

	"github.com/overfin/overtide/internal/config"
)

// What an older Overtide kept for its Adding (its waiting list, seasons and
// episodes, upgrades, Manage all, its importer, Radarr's and Sonarr's
// events), which this one doesn't use: emptied once. The history (what
// left the libraries, their cooldown) and the titles added today stay.
var oldKeys = []string{
	"adding.waiting", "adding.episodes", "adding.upgrades", "adding.upgraded",
	"adding.below-cutoff", "adding.present", "adding.stalled", "adding.removed",
	"adding.manage_summary", "adding.manage_all_at", "adding.tags_from_overtide",
	"adding.tags_overtide", "adding.tags_found", "adding.events_secret",
	"adding.stood_down", "adding.taken", "adding.left-monitored",
	"adding.upgrades-searched",
}

const cleanedKey = "adding.cleaned"

// cleanUp empties what an older Overtide kept, and takes away the Webhook
// it made in each Radarr and Sonarr (they'd send their events to an
// address that no longer answers). Once: noted in the store when every
// part went; until then, tried again each run.
func (service *Service) cleanUp(ctx context.Context, cfg config.Config) {
	store := service.inv.Store()
	if done, err := store.Meta(cleanedKey); err == nil && done != "" {
		service.cleaned = true
		return
	}
	ok := true
	for _, key := range oldKeys {
		if value, err := store.Meta(key); err == nil && value != "" {
			if err := store.SetMeta(key, ""); err != nil {
				ok = false
			}
		}
	}
	for _, svc := range append(cfg.ServicesOfType("radarr"), cfg.ServicesOfType("sonarr")...) {
		client, err := service.arrClient(svc.ID)
		if err != nil {
			ok = false
			continue
		}
		removed, err := client.WithContext(ctx).RemoveOldWebhook()
		switch {
		case err != nil:
			log.Printf("[adding] removing the Webhook an older Overtide made in %s: %v", svc.Name, err)
			ok = false
		case removed:
			log.Printf("[adding] removed the Webhook an older Overtide made in %s", svc.Name)
		}
	}
	if ok && store.SetMeta(cleanedKey, "1") == nil {
		service.cleaned = true
	}
}
