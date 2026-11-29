package httpui

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/overfin/overtide/internal/cleanup"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/store"
	"github.com/overfin/overtide/internal/tasks"
)

const autoRemovalTaskID = "auto-removal"
const autoRemovalEvalInterval = 15 * time.Minute

// runAutoRemovalEvaluation evaluates every known storage device's
// cross-domain Cleanup plan. In config.RemovalAutoDisabled (the default,
// and whatever an empty/invalid value falls back to) it does nothing at
// all — no snapshot, no cleanup.Build — not just withholds submission.
// config.RemovalAutoConfirm still runs the full evaluation, applying every
// filter below, but never submits: the results are only ever surfaced by
// the normal manual removal flow (the Storage page), left for a human to
// act on. Only config.RemovalAutoAuto actually submits. Every per-service
// opt-in (Service.AllowAutomaticRemoval) still defaults to false regardless
// of mode, so a fresh or upgraded install touches nothing until services
// are individually opted in too. Unassociated torrents are additionally
// excluded by default even in Auto mode, since Overtide has no
// owning-media relationship to judge them safe to delete unattended — see
// actionIsUnassociatedTorrent.
func (server *Server) runAutoRemovalEvaluation(ctx context.Context) error {
	if server.inv == nil || server.tasks == nil {
		return nil
	}
	cfg := server.inv.Config()
	if cfg.Removal.AutoMode != config.RemovalAutoConfirm && cfg.Removal.AutoMode != config.RemovalAutoAuto {
		return nil
	}
	if !server.overTarget(cfg) {
		return nil
	}
	if cfg.Overfin.URL == "" {
		log.Printf("[auto-removal] skipped this cycle: no Overfin is set, so nothing is removed")
		return nil
	}
	// A recycle bin in Radarr or Sonarr keeps every file removed: the disk
	// never gets below its target, and each cycle would remove more titles
	// for nothing. Nothing is removed until it's off.
	bins, err := server.inv.RecycleBins(ctx)
	if err != nil {
		log.Printf("[auto-removal] %v", err)
	}
	if len(bins) > 0 {
		for app, bin := range bins {
			log.Printf("[auto-removal] skipped this cycle: %s moves removed files to its recycle bin (%s), so removing frees no space; turn it off in its Media Management settings", app, bin)
		}
		return nil
	}
	if err := server.refreshScores(ctx, "Automatic removal plans"); err != nil {
		log.Printf("[auto-removal] skipped this cycle: Overfin's scores: %v", err)
		return nil
	}
	items, _, err := server.inv.Snapshot()
	if err != nil {
		log.Printf("[auto-removal] skipped this cycle: snapshot unavailable: %v", err)
		return nil
	}
	torrents := server.inv.TorrentSnapshot()
	reliable := server.planningReliable(server.inv.ReliabilitySnapshot())
	mediaByDevice := server.inv.MediaByDevice(items)
	torrentsByDevice := server.inv.TorrentsByDevice(torrents)
	for _, device := range server.inv.StorageDevices() {
		if !cfg.AutomaticRemovalEnabledFor(device.RepresentativePath) {
			continue
		}
		// Its last removal didn't free what it planned: the next would
		// free nothing either (checkFreed).
		if pause, paused := server.autoRemovalPause(device.RepresentativePath); paused {
			log.Printf("[auto-removal] skipped %s: paused until %s, %s", device.RepresentativePath, pause.Until.Local().Format("Mon 2 Jan 15:04"), pause.Reason)
			continue
		}
		target, critical := cfg.ThresholdsFor(device.RepresentativePath)
		// Titles someone wants wait a last watch first (holdDepartures).
		// What it may not touch doesn't count toward what it has to free:
		// it goes further down the list, and those are asked about too.
		take := func(p cleanup.Plan) []cleanup.Action { return p.Enough(autoActions(p.Ordered, cfg)) }
		plan, cleared, err := server.holdDepartures(ctx, cfg, device.RepresentativePath, func(excluded map[string]bool) (cleanup.Plan, error) {
			return cleanup.Build(device.RepresentativePath, device.OtherBytes, target, critical, mediaByDevice[device.RepresentativePath], torrentsByDevice[device.RepresentativePath], reliable, excluded, shareFolders(cfg, device))
		}, take)
		if err != nil || !plan.Available {
			continue
		}
		// Never a title Overfin wasn't asked about, or said to keep a
		// while, nor one going together with such a title: the next cycle
		// goes on.
		for _, group := range removalGroups(wholeGroups(take(plan), func(a cleanup.Action) bool { return cleared[cleanup.ActionKey(a)] })) {
			if err := server.queueCleanup(group, cfg, automaticCause); err != nil {
				log.Printf("[auto-removal] skipped %s: %v", groupLabel(group), err)
			}
		}
	}
	return nil
}

// wholeGroups keeps the actions ok allows whose Together (the titles a pack
// bundled with them also backs) are all kept too: they go all together or
// not at all.
func wholeGroups(actions []cleanup.Action, ok func(cleanup.Action) bool) []cleanup.Action {
	kept := map[string]bool{}
	for _, action := range actions {
		if ok(action) {
			kept[cleanup.ActionKey(action)] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, action := range actions {
			key := cleanup.ActionKey(action)
			if !kept[key] {
				continue
			}
			for _, other := range action.Together {
				if !kept[other] {
					delete(kept, key)
					changed = true
					break
				}
			}
		}
	}
	var out []cleanup.Action
	for _, action := range actions {
		if kept[cleanup.ActionKey(action)] {
			out = append(out, action)
		}
	}
	return out
}

// automaticCause is what automatic removal's work says in history and tasks.
const automaticCause = "Automatic cleanup: "

// autoActions are the plan's actions automatic removal submits: none but
// in Auto mode, and never an unassociated or incomplete torrent unless the
// settings allow it.
func autoActions(actions []cleanup.Action, cfg config.Config) []cleanup.Action {
	if cfg.Removal.AutoMode != config.RemovalAutoAuto {
		// Confirm mode: candidates pass every automatic-removal filter, but
		// nothing gets submitted — a human still acts through the normal
		// manual removal flow.
		return nil
	}
	var out []cleanup.Action
	for _, group := range actions {
		if actionIsUnassociatedTorrent(group) && !cfg.Removal.AutoRemoveUnassociatedTorrents {
			continue
		}
		if actionIsIncompleteTorrent(group) && !cfg.Removal.AutoRemoveIncompleteTorrents {
			continue
		}
		out = append(out, group)
	}
	return out
}

// scoresWait is how long a plan waits for Overfin's scores: a full read
// takes seconds.
const scoresWait = 2 * time.Minute

// refreshScores asks Overfin for every title's score (its task, run now)
// and waits for the answer: a plan is made on current scores. When the
// read can't come within scoresWait (its cooldown after a removal), it
// answers at once with an error. Without
// Overfin there's nothing to ask. When it fails, Overtide's reliability
// says so, and no plan is made until Overfin answers.
func (server *Server) refreshScores(ctx context.Context, cause string) error {
	if server.inv.Config().Overfin.URL == "" {
		return nil
	}
	receipt, err := server.tasks.Submit(tasks.Request{TaskID: "overfin", Kind: tasks.TriggerEvent, Priority: tasks.PriorityManual, Cause: cause})
	if err != nil {
		return err
	}
	// Not waited for when it's put off: its cooldown after a removal
	// interrupted it (half an hour), or its next try after Overfin
	// couldn't be reached. The plan goes on with the scores as they are.
	ctx, cancel := context.WithTimeout(ctx, scoresWait)
	defer cancel()
	_, off, err := server.tasks.AwaitNow(ctx, receipt.TriggerID)
	if err == nil && !off.Until.IsZero() {
		err = scoresPutOff(off)
	}
	return err
}

// scoresPutOff is refreshScores' answer when Overfin's read is put off:
// paused after a removal (its cooldown), or tried again after it failed.
type scoresPutOff tasks.PutOff

func (off scoresPutOff) Error() string {
	if off.Interrupted {
		return fmt.Sprintf("paused after a removal until %s", off.Until.Local().Format("15:04"))
	}
	return fmt.Sprintf("tried again at %s", off.Until.Local().Format("15:04"))
}

// overTarget reports whether a disk with automatic removal is over its
// target: only then does automatic removal plan.
func (server *Server) overTarget(cfg config.Config) bool {
	for _, device := range server.inv.StorageDevices() {
		usable := device.UsableBytes()
		if !cfg.AutomaticRemovalEnabledFor(device.RepresentativePath) || usable == 0 {
			continue
		}
		target, _ := cfg.ThresholdsFor(device.RepresentativePath)
		if float64(device.OvertideUsedBytes())/float64(usable)*100 >= target {
			return true
		}
	}
	return false
}

// actionIsUnassociatedTorrent reports whether action is a StandaloneTorrent
// candidate Overtide has no relationship for at all, current or historical.
// Superseded and Orphaned torrents both carry known import provenance (a
// specific replacement, or a former relationship whose media is simply gone)
// and are not excluded by this gate. Unassociated has none of that — it may
// simply be something the user downloaded through that client for their own
// purposes, or from a service Overtide doesn't track; automatic removal has
// no basis to judge those safe to delete unattended.
func actionIsUnassociatedTorrent(action cleanup.Action) bool {
	if action.Kind != cleanup.StandaloneTorrent || len(action.Torrents) == 0 {
		return false
	}
	// A cross-seed group has a known owner if any of its torrents does.
	for _, t := range action.Torrents {
		if model.NormalizeTorrentStatus(t.AssociationStatus) != model.TorrentUnassociated {
			return false
		}
	}
	return true
}

// actionIsIncompleteTorrent reports whether action is a StandaloneTorrent
// candidate that hasn't finished downloading yet. This only controls
// whether such a torrent can be an automatic-removal candidate at all —
// whether it's actually selected still depends on its last activity:
// lone torrents go least recently active first, and an active download
// is recent.
func actionIsIncompleteTorrent(action cleanup.Action) bool {
	if action.Kind != cleanup.StandaloneTorrent || len(action.Torrents) == 0 {
		return false
	}
	for _, t := range action.Torrents {
		if t.AmountLeftBytes > 0 {
			return true
		}
	}
	return false
}

// cleanupStillEligible checks, just before a removal from the cleanup plan
// runs, that what it removes is still a candidate: the title not kept or
// otherwise protected, no torrent with an obligation, every service still
// allowing removal. Things change between a click and the run (a Keep, a
// tracker's seeding time), and the plan was only a snapshot.
func (server *Server) cleanupStillEligible(form url.Values) error {
	keys := newTorrentKeys(server.inv.TorrentSnapshot())
	torrents := keys.byKey
	checkTorrent := func(key string, lone bool) error {
		t, ok := torrents[key]
		switch {
		case !ok:
			return fmt.Errorf("torrent %s is gone", key)
		case t.RemovalRestricted:
			return fmt.Errorf("%s: its service is no longer included in cleanup plans", t.Name)
		case t.Obligation != "":
			return fmt.Errorf("%s: %s", t.Name, t.Obligation)
		case lone && t.Protected:
			return fmt.Errorf("%s: %s", t.Name, t.ProtectionReason)
		}
		return nil
	}
	switch form.Get("kind") {
	case "media":
		id, _ := strconv.Atoi(form.Get("media_id"))
		items, _, _ := server.inv.Snapshot()
		m, ok := mediaFor(items, model.MediaType(form.Get("media_type")), id, form.Get("service_id"))
		switch {
		case !ok:
			return fmt.Errorf("the title is gone")
		case m.RemovalRestricted:
			return fmt.Errorf("%s: its service is no longer included in cleanup plans", m.Title)
		case m.Protected:
			return fmt.Errorf("%s: %s", m.Title, m.ProtectionReason)
		}
		if n, err := strconv.Atoi(form.Get("season")); err == nil {
			for _, season := range m.Seasons {
				if season.Number == n && season.Protected {
					return fmt.Errorf("%s season %d: %s", m.Title, n, season.ProtectionReason)
				}
			}
		}
		selected, err := keys.resolveAll(form["torrent"])
		if err != nil {
			return err
		}
		for key := range selected {
			if err := checkTorrent(key, false); err != nil {
				return err
			}
		}
	case "torrent":
		target := removalTorrentKey(form.Get("service_id"), form.Get("hash"))
		if form.Get("service_id") == "" {
			var err error
			if target, err = keys.resolve(form.Get("hash")); err != nil {
				return err
			}
		}
		if err := checkTorrent(target, true); err != nil {
			return err
		}
		selected, err := keys.resolveAll(form["torrent"])
		if err != nil {
			return err
		}
		for key := range selected {
			if err := checkTorrent(key, true); err != nil {
				return err
			}
		}
		selected[target] = true
		// The group it was planned with, whole: a torrent that started
		// sharing its files since (a new cross-seed) holds it back, as a
		// group goes only all together, every one past its seeding time.
		// A group can take in more than one client (the same torrent in
		// two, at the same path).
		for key := range selected {
			t := torrents[key]
			for _, other := range t.ShareKeys() {
				if !selected[other] {
					return fmt.Errorf("%s now shares files with a torrent the plan didn't include", t.Name)
				}
			}
		}
	}
	return nil
}

// cleanupNotKeptNow asks Radarr or Sonarr whether a title about to go from
// the cleanup plan carries the keep tag: cleanupStillEligible knows only
// what the last refresh saw. An app that can't say keeps its title.
func (server *Server) cleanupNotKeptNow(ctx context.Context, form url.Values) error {
	// Queued by automatic mode, which was turned off since: it stays.
	if form.Get(formAutomatic) == "1" && server.inv.Config().Removal.AutoMode != config.RemovalAutoAuto {
		return fmt.Errorf("automatic removal is off")
	}
	// With qBittorrent out of reach, a title's file would go and its torrent
	// stay: nothing freed. The next refresh pauses plans, this one waits too.
	if err := server.inv.ValidateBaseServices(ctx); err != nil {
		return fmt.Errorf("a service is out of reach: %w", err)
	}
	if form.Get("kind") != "media" {
		return nil
	}
	id, _ := strconv.Atoi(form.Get("media_id"))
	kept, err := server.inv.KeptNow(ctx, model.MediaType(form.Get("media_type")), form.Get("service_id"), id)
	if err != nil {
		return fmt.Errorf("couldn't check whether it's kept: %w", err)
	}
	if kept {
		return fmt.Errorf("it carries %s", model.TagKeep)
	}
	return nil
}

func mediaFor(items []model.Media, kind model.MediaType, id int, serviceID string) (model.Media, bool) {
	for _, m := range items {
		if m.Type == kind && m.SourceID == id && (serviceID == "" || m.ServiceID == serviceID) {
			return m, true
		}
	}
	return model.Media{}, false
}

// formForAction builds the exact url.Values shape a browser's manual removal
// confirmation would submit for the given Action, reusing the same form
// vocabulary admitRemoval/executeRemovalNowContext already expect. No new
// endpoint or field names are introduced.
func (server *Server) formForAction(action cleanup.Action) (url.Values, error) {
	form := url.Values{}
	switch action.Kind {
	case cleanup.StandaloneMedia, cleanup.StandaloneSeason, cleanup.HardlinkedBundle:
		refs, _, err := server.inv.ManagedFileRefs(action.Media.Type, action.Media.SourceID, action.Media.ServiceID)
		if err != nil {
			return nil, err
		}
		if action.Season != nil {
			scoped := refs[:0]
			for _, ref := range refs {
				if len(ref.Parts) > 0 && ref.Parts[0].Group == action.Season.FileGroup {
					scoped = append(scoped, ref)
				}
			}
			refs = scoped
		}
		if len(refs) == 0 {
			return nil, fmt.Errorf("media %s:%d has no managed files to select for this action", action.Media.Type, action.Media.SourceID)
		}
		form.Set("kind", "media")
		form.Set("media_type", string(action.Media.Type))
		form.Set("media_id", strconv.Itoa(action.Media.SourceID))
		form.Set("service_id", action.Media.ServiceID)
		if action.Season != nil {
			// Its season, for the check just before it goes: a season can
			// be protected since (an episode just added to it).
			form.Set("season", strconv.Itoa(action.Season.Number))
		}
		for _, ref := range refs {
			form.Add("managed_file", managedFileKey(ref))
		}
		for _, t := range action.Torrents {
			form.Add("torrent", torrentRemovalKey(t))
		}
	case cleanup.StandaloneTorrent:
		if len(action.Torrents) == 0 {
			return nil, fmt.Errorf("torrent action has no torrent")
		}
		form.Set("kind", "torrent")
		form.Set("hash", strings.ToLower(action.Torrents[0].Hash))
		form.Set("service_id", action.Torrents[0].ServiceID)
		form.Set("target", "1")
		// The rest of a group sharing files: removed with it, or not at all.
		for _, t := range action.Torrents[1:] {
			form.Add("torrent", torrentRemovalKey(t))
		}
	default:
		return nil, fmt.Errorf("unsupported action kind %q", action.Kind)
	}
	return form, nil
}

// removalGroups splits a plan's actions into the groups that go together
// (Together: the seasons or titles one pack backs), each in the plan's
// order, a lone action a group of its own. In a group, the actions that
// carry a torrent come first: the pack goes with the first, so the others
// free their files only once it's gone.
func removalGroups(actions []cleanup.Action) [][]cleanup.Action {
	var groups [][]cleanup.Action
	index := map[string]int{}
	for _, action := range actions {
		g, found := index[cleanup.ActionKey(action)]
		if !found {
			g = len(groups)
			groups = append(groups, nil)
			index[cleanup.ActionKey(action)] = g
			for _, other := range action.Together {
				index[other] = g
			}
		}
		groups[g] = append(groups[g], action)
	}
	for _, group := range groups {
		sort.SliceStable(group, func(i, j int) bool { return len(group[i].Torrents) > 0 && len(group[j].Torrents) == 0 })
	}
	return groups
}

// groupLabel names a group of actions in the log: its titles.
func groupLabel(group []cleanup.Action) string {
	var names []string
	for _, action := range group {
		name := action.Media.Title
		if action.Season != nil {
			name = fmt.Sprintf("%s season %d", name, action.Season.Number)
		}
		if action.Kind == cleanup.StandaloneTorrent && len(action.Torrents) > 0 {
			name = action.Torrents[0].Name
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

// queueCleanup queues the removals of one group of cleanup plan rows (see
// removalGroups): one removal a row, a cross-seed group of torrents being
// one row. Every removal is admitted before any is queued, so a group goes
// whole or not at all. Each removal after the first runs only once those
// before it in the group were done: when the one carrying a season pack
// fails or is refused, the other seasons stay, as removing them would
// free nothing while the pack holds their files. They go through the same
// admission, history and scheduler as a removal from the browser, and are
// checked again just before running (cleanupStillEligible). cause tells
// automatic and manual cleanup apart in history and tasks.
func (server *Server) queueCleanup(group []cleanup.Action, cfg config.Config, cause string) error {
	database := server.inv.Store()
	if database == nil {
		return fmt.Errorf("durable operation history unavailable")
	}
	type admitted struct {
		form       url.Values
		descriptor removalAdmission
		row        cleanup.Action
	}
	var removals []admitted
	for _, action := range group {
		form, err := server.formForAction(action)
		if err != nil {
			return err
		}
		// Admission refuses these fields on a bare torrent removal.
		if action.Kind != cleanup.StandaloneTorrent {
			if cfg.Removal.AutoExcludeFromImportLists {
				form.Set("exclude_movies", "1")
				form.Set("exclude_series", "1")
			}
		}
		descriptor, err := server.admitRemoval(form)
		if err != nil {
			return fmt.Errorf("admission rejected (the plan may have changed): %w", err)
		}
		removals = append(removals, admitted{form, descriptor, action})
	}
	var before []int64
	for _, removal := range removals {
		value := 0.0
		if removal.row.Kind != cleanup.StandaloneTorrent {
			value = removal.row.Value
		}
		command := scheduledRemovalCommand{Form: cloneForm(removal.form), DryRun: removal.descriptor.DryRun, Cleanup: true, Automatic: cause == automaticCause,
			After: append([]int64(nil), before...), PlannedBytes: removal.row.ReclaimableBytes}
		id, err := server.queueRemoval(database, command, removal.descriptor, cause, value)
		if err != nil {
			return err
		}
		before = append(before, id)
	}
	return nil
}

// queueRemoval records an admitted removal in history, then schedules it.
// value is the removed title's, for the removal line (store.RemovalLine).
// It answers the removal's history id.
func (server *Server) queueRemoval(database *store.Store, command scheduledRemovalCommand, descriptor removalAdmission, cause string, value float64) (int64, error) {
	queuedPayload, err := json.Marshal(queuedRemovalPayload{Command: command})
	if err != nil {
		return 0, err
	}
	historyID, err := database.SaveHistoryEvent(store.HistoryEvent{EventType: "removal", Status: "queued", DryRun: descriptor.DryRun, RequestedKind: string(descriptor.Kind), RequestedKey: descriptor.Key, RequestedLabel: descriptor.Label, ServiceName: descriptor.ServiceName, Payload: queuedPayload, PlanValue: value})
	if err != nil {
		return 0, fmt.Errorf("record operation before scheduling: %w", err)
	}
	command.HistoryID = historyID
	payload, err := json.Marshal(command)
	if err != nil {
		return 0, err
	}
	_, err = server.tasks.Submit(tasks.Request{TaskID: removalTaskID, Kind: tasks.TriggerEvent, Priority: tasks.PriorityMutation, Durable: true, CoalescingKey: fmt.Sprintf("operation:%d", historyID), Cause: cause + descriptor.Label, Payload: payload})
	return historyID, err
}

// shareFolders are a disk's root folders sharing its space, for its
// cleanup plan; nil when its space isn't shared.
func shareFolders(cfg config.Config, device inventory.StorageDevice) []cleanup.Folder {
	if !cfg.Storage.DeviceThresholds[device.RepresentativePath].SharesOn() {
		return nil
	}
	folders := []cleanup.Folder{}
	for _, folder := range device.Folders {
		bytes, share, _ := device.Share(cfg, folder.Path)
		folders = append(folders, cleanup.Folder{Path: folder.Path, Bytes: bytes, Share: share})
	}
	return folders
}
