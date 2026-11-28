// Package blocked settles the downloads Radarr and Sonarr blocked: those
// their own import won't take by itself. Their import stays on and keeps
// everything it settles; Overtide only looks at what they left blocked in
// their queues, whoever grabbed it.
//
// For a series, a download's own files (as the torrent client lists them)
// are told apart by the identification rules (identify.go, lengths.go:
// titles, numbers, absolute numbers, lengths against runtimes, TMDB's
// other orders through Overfin), and those that settle are imported
// through Sonarr's manual import. For a film, its one video file goes to
// the film Radarr grabbed it for. Nothing is imported on a guess: what's
// left waits for the operator (the Adding page's Choose form, or Ignore).
// A download with nothing left to import leaves the queue; it stays in the
// torrent client, seeding.
package blocked

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/services/overfin"
	"github.com/overfin/overtide/internal/services/radarr"
	"github.com/overfin/overtide/internal/services/sonarr"
)

const (
	// RunEvery is how often the queues are looked at.
	RunEvery = 5 * time.Minute
	// ordersKeep is how long what Overfin said of a series is believed.
	ordersKeep = 6 * time.Hour
	// commandWait is how long an import is followed.
	commandWait = 10 * time.Minute
	stateKey    = "blocked.downloads"
	choicesKey  = "blocked.choices"
)

// Download is a blocked download Overtide looks at.
type Download struct {
	ServiceID  string          `json:"serviceId"`
	DownloadID string          `json:"downloadId"`
	Kind       model.MediaType `json:"kind"`
	// ArrID is its series' or film's ID in Sonarr or Radarr; Name, the
	// series' or film's name; Release, the download's.
	ArrID     int       `json:"arrId"`
	Name      string    `json:"name"`
	Release   string    `json:"release"`
	FirstSeen time.Time `json:"firstSeen"`
	// Waiting: its files nothing settles, each with why.
	Waiting []WaitingFile `json:"waiting,omitempty"`
	// WouldImport: in dry run, the files that would be imported.
	WouldImport []string `json:"wouldImport,omitempty"`
	// NotInClient: the torrent client doesn't have it, so none of its files
	// can be told its own, and none is imported.
	NotInClient bool `json:"notInClient,omitempty"`
}

// WaitingFile is a file of a download that isn't imported, and why.
type WaitingFile = waitingFile

func (d *Download) key() string { return d.ServiceID + "/" + d.DownloadID }

// Choice is what the operator said of a download: Files, by path, the
// episodes (or for a film, the film) each file is; or Ignore, to leave it
// (it leaves the queue, the download stays in the client).
type Choice struct {
	ServiceID  string           `json:"serviceId"`
	DownloadID string           `json:"downloadId"`
	Files      map[string][]int `json:"files,omitempty"`
	Ignore     bool             `json:"ignore,omitempty"`
}

// Service settles blocked downloads.
type Service struct {
	inv *inventory.Service
	now func() time.Time
	// mu makes runs take turns; choiceMu guards the operator's choices,
	// which a run takes at its start.
	mu       sync.Mutex
	choiceMu sync.Mutex
	// torrentFiles and twins replace the inventory's in tests.
	torrentFiles func(ctx context.Context, hash string) ([]string, bool, error)
	twins        func(paths []string) map[string]torrentTwin
	// doublesAt is when the library was last looked at for double
	// episodes (doublesEvery).
	doublesAt time.Time
	ordersMu  sync.Mutex
	orders    map[int]cachedOrders
	// poll is how often an import command is asked about.
	poll time.Duration
	// The last run, for the page.
	lastMu   sync.Mutex
	lastRun  time.Time
	lastErr  string
	imported int
}

type cachedOrders struct {
	orders *overfin.EpisodeOrders
	at     time.Time
}

// New is the settling of blocked downloads over the inventory's services.
func New(inv *inventory.Service) *Service {
	return &Service{inv: inv, now: time.Now, orders: map[int]cachedOrders{}, poll: 2 * time.Second}
}

// Run looks at every Radarr's and Sonarr's queue once. Off, it does nothing;
// in dry run, it says what it would import, and imports and forgets nothing.
func (service *Service) Run(ctx context.Context) error {
	cfg := service.inv.Config()
	if cfg.Imports.Mode != config.AddingOn && cfg.Imports.Mode != config.AddingDryRun {
		return nil
	}
	dryRun := cfg.Imports.Mode == config.AddingDryRun
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.load()
	choices := service.takeChoices()
	imported := 0
	var problems []error
	read := map[string]bool{}
	seen := map[string]bool{}
	for _, svc := range cfg.ServicesOfType("sonarr") {
		client, err := service.inv.SonarrClient(svc.ID)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		client = client.WithContext(ctx)
		records, err := client.Queue()
		if err != nil {
			problems = append(problems, fmt.Errorf("%s's queue: %w", svc.Name, err))
			continue
		}
		read[svc.ID] = true
		for id, recs := range blockedSeries(records) {
			d := state[svc.ID+"/"+id]
			if d == nil {
				d = &Download{ServiceID: svc.ID, DownloadID: id, Kind: model.Series, FirstSeen: service.now()}
			}
			d.ArrID, d.Release = recs[0].SeriesID, recs[0].Title
			seen[d.key()] = true
			state[d.key()] = d
			n, done, err := service.settleSeries(ctx, cfg, client, d, recs, choices[d.key()], dryRun)
			imported += n
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", d.Release, err))
			}
			if done {
				delete(state, d.key())
			}
		}
	}
	for _, svc := range cfg.ServicesOfType("radarr") {
		client, err := service.inv.RadarrClient(svc.ID)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		client = client.WithContext(ctx)
		records, err := client.Queue()
		if err != nil {
			problems = append(problems, fmt.Errorf("%s's queue: %w", svc.Name, err))
			continue
		}
		read[svc.ID] = true
		for _, rec := range records {
			if rec.TrackedDownloadState != "importBlocked" || rec.DownloadID == "" || rec.MovieID == 0 {
				continue
			}
			d := state[svc.ID+"/"+rec.DownloadID]
			if d == nil {
				d = &Download{ServiceID: svc.ID, DownloadID: rec.DownloadID, Kind: model.Movie, FirstSeen: service.now()}
			}
			d.ArrID, d.Release = rec.MovieID, rec.Title
			seen[d.key()] = true
			state[d.key()] = d
			n, done, err := service.settleFilm(ctx, client, d, rec, choices[d.key()], dryRun)
			imported += n
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", d.Release, err))
			}
			if done {
				delete(state, d.key())
			}
		}
	}
	if service.doublesAt.IsZero() || service.now().Sub(service.doublesAt) >= doublesEvery {
		n, err := service.checkDoubles(ctx, cfg, dryRun)
		imported += n
		if err != nil {
			problems = append(problems, err)
		} else {
			service.doublesAt = service.now()
		}
	}
	// A download that left the queue (settled, or removed there) is done.
	for key, d := range state {
		if read[d.ServiceID] && !seen[key] {
			delete(state, key)
		}
	}
	// Choices for downloads still blocked but not settled stay for the next
	// run; those of downloads gone go with them.
	service.keepChoices(choices, state)
	if err := service.save(state); err != nil {
		problems = append(problems, err)
	}
	service.lastMu.Lock()
	service.lastRun, service.imported, service.lastErr = service.now(), imported, ""
	if len(problems) > 0 {
		service.lastErr = problems[0].Error()
	}
	service.lastMu.Unlock()
	return errors.Join(problems...)
}

// blockedSeries groups Sonarr's blocked queue records by download.
func blockedSeries(records []sonarr.QueueRecord) map[string][]sonarr.QueueRecord {
	out := map[string][]sonarr.QueueRecord{}
	for _, r := range records {
		if r.TrackedDownloadState == "importBlocked" && r.DownloadID != "" && r.SeriesID != 0 {
			out[r.DownloadID] = append(out[r.DownloadID], r)
		}
	}
	return out
}

// settleSeries looks at one blocked series download: its files that settle
// and whose episodes lack a file are imported; once none is left to import
// and none waits, it leaves Sonarr's queue (done). It returns how many
// files it imported.
func (service *Service) settleSeries(ctx context.Context, cfg config.Config, client *sonarr.Client, d *Download, recs []sonarr.QueueRecord, choice *Choice, dryRun bool) (int, bool, error) {
	if choice != nil && choice.Ignore {
		if dryRun {
			return 0, false, nil
		}
		return 0, true, client.Forget(recordIDs(recs))
	}
	series, err := client.OneSeries(d.ArrID)
	if err != nil {
		return 0, false, err
	}
	d.Name = series.Title
	files, err := client.DownloadFiles(d.DownloadID)
	if err != nil {
		if sonarr.StillGoing(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	files, err = service.own(ctx, d, files)
	if err != nil || d.NotInClient {
		return 0, false, err
	}
	// Should Sonarr answer with the series' own files, those are never
	// imported over themselves.
	library := strings.TrimSuffix(series.Path, "/") + "/"
	files = slices.DeleteFunc(files, func(f sonarr.ImportItem) bool { return library != "/" && strings.HasPrefix(f.Path, library) })
	episodes, err := client.Episodes(d.ArrID)
	if err != nil {
		return 0, false, err
	}
	if series.SeriesType == "anime" {
		files = placeAbsolute(files, episodes, series.Title)
	}
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	imports, waiting := identifyWith(files, episodes, service.episodeOrders(ctx, cfg, series.TMDBID), fileLengths(paths), service.now())
	var chosen map[string][]int
	if choice != nil {
		chosen = choice.Files
	}
	imports, waiting = operatorSays(files, imports, waiting, chosen, episodes)
	hasFile := map[int]bool{}
	for _, e := range episodes {
		hasFile[e.ID] = e.HasFile
	}
	// A file whose episodes all have their files already is settled: Sonarr
	// took them, from it or another release.
	var rest []sonarr.ImportItem
	for _, item := range imports {
		if slices.ContainsFunc(item.Episodes, func(e sonarr.ImportEpisode) bool { return !hasFile[e.ID] }) {
			item.DownloadID = d.DownloadID
			rest = append(rest, item)
		}
	}
	// A file Sonarr says it imported already is settled: it waits for
	// nothing.
	already := alreadyImported(recs)
	waiting = slices.DeleteFunc(waiting, func(f waitingFile) bool { return already[path.Base(strings.ReplaceAll(f.Path, `\`, "/"))] })
	sort.Slice(waiting, func(i, j int) bool { return waiting[i].Path < waiting[j].Path })
	d.Waiting, d.WouldImport = waiting, nil
	if dryRun {
		for _, item := range rest {
			d.WouldImport = append(d.WouldImport, item.Path)
		}
		return 0, false, nil
	}
	if len(rest) > 0 {
		release := service.inv.LockFiles()
		err := service.follow(ctx, func() (int, error) { return client.Import(d.ArrID, rest) }, client.CommandStatus)
		release()
		if err != nil {
			return 0, false, err
		}
		log.Printf("[imports] imported %d files of %s, %d waiting", len(rest), d.Release, len(waiting))
		// Seen settled next run, once Sonarr has the files.
		return len(rest), false, nil
	}
	if len(waiting) > 0 {
		return 0, false, nil
	}
	log.Printf("[imports] %s: nothing left to import, out of Sonarr's queue (it stays in the download client)", d.Release)
	return 0, true, client.Forget(recordIDs(recs))
}

// settleFilm looks at one blocked film download: a film without its file
// gets the download's one video file (or the one the operator chose); a
// film with its file is settled. Once settled, the download leaves
// Radarr's queue (done).
func (service *Service) settleFilm(ctx context.Context, client *radarr.Client, d *Download, rec radarr.QueueRecord, choice *Choice, dryRun bool) (int, bool, error) {
	if choice != nil && choice.Ignore {
		if dryRun {
			return 0, false, nil
		}
		return 0, true, client.Forget([]int{rec.ID})
	}
	movie, err := client.OneMovie(d.ArrID)
	if err != nil {
		return 0, false, err
	}
	d.Name = movie.Title
	if movie.HasFile {
		d.Waiting, d.WouldImport = nil, nil
		if dryRun {
			return 0, false, nil
		}
		log.Printf("[imports] %s: its film has its file, out of Radarr's queue (it stays in the download client)", d.Release)
		return 0, true, client.Forget([]int{rec.ID})
	}
	items, err := client.DownloadFiles(d.DownloadID)
	if err != nil {
		return 0, false, err
	}
	names, err := service.ownNames(ctx, d)
	if err != nil || d.NotInClient {
		return 0, false, err
	}
	var videos []radarr.ImportItem
	for _, item := range items {
		if ownPath(item.Path, names) && isVideo(item.Path) && !sampleRejected(item) {
			videos = append(videos, item)
		}
	}
	var pick *radarr.ImportItem
	if choice != nil {
		for i := range videos {
			if ids := choice.Files[videos[i].Path]; slices.Contains(ids, d.ArrID) {
				pick = &videos[i]
			}
		}
	}
	if pick == nil && len(videos) == 1 {
		pick = &videos[0]
	}
	d.WouldImport = nil
	if pick == nil {
		d.Waiting = nil
		why := "Several video files: which is the film?"
		if len(videos) == 0 {
			why = "No video file in it."
		}
		for _, v := range videos {
			d.Waiting = append(d.Waiting, waitingFile{Path: v.Path, Why: why})
		}
		if len(videos) == 0 {
			d.Waiting = []waitingFile{{Path: d.Release, Why: why}}
		}
		return 0, false, nil
	}
	d.Waiting = nil
	if dryRun {
		d.WouldImport = []string{pick.Path}
		return 0, false, nil
	}
	pick.DownloadID = d.DownloadID
	release := service.inv.LockFiles()
	err = service.follow(ctx, func() (int, error) { return client.Import(d.ArrID, *pick) }, client.CommandStatus)
	release()
	if err != nil {
		return 0, false, err
	}
	log.Printf("[imports] imported the film of %s", d.Release)
	return 1, false, nil
}

// alreadyImported are the files (by name) Sonarr's queue says it imported
// already.
func alreadyImported(recs []sonarr.QueueRecord) map[string]bool {
	out := map[string]bool{}
	for _, r := range recs {
		for _, m := range r.StatusMessages {
			if slices.ContainsFunc(m.Messages, func(s string) bool { return strings.Contains(strings.ToLower(s), "already imported") }) {
				out[path.Base(strings.ReplaceAll(m.Title, `\`, "/"))] = true
			}
		}
	}
	return out
}

func recordIDs(recs []sonarr.QueueRecord) []int {
	ids := make([]int, 0, len(recs))
	for _, r := range recs {
		ids = append(ids, r.ID)
	}
	return ids
}

// follow asks for a command and waits for it to end.
func (service *Service) follow(ctx context.Context, start func() (int, error), status func(int) (string, error)) error {
	id, err := start()
	if err != nil {
		return fmt.Errorf("couldn't ask for the import: %w", err)
	}
	deadline := service.now().Add(commandWait)
	for {
		state, err := status(id)
		if err != nil {
			return fmt.Errorf("couldn't follow the import: %w", err)
		}
		switch state {
		case "completed":
			return nil
		case "failed", "aborted", "cancelled":
			return fmt.Errorf("the import %s", state)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the import took over %s", commandWait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(service.poll):
		}
	}
}

// ownNames is the download's files as the torrent client lists them; a
// download the client doesn't have is NotInClient.
func (service *Service) ownNames(ctx context.Context, d *Download) ([]string, error) {
	list := service.torrentFiles
	if list == nil {
		list = service.inv.TorrentFileNames
	}
	names, found, err := list(ctx, d.DownloadID)
	if err != nil {
		return nil, fmt.Errorf("the torrent's files: %w", err)
	}
	d.NotInClient = !found
	return names, nil
}

// own keeps, of a download's files as Sonarr lists them, those the torrent
// client gives for the torrent: Sonarr lists the whole folder a torrent is
// in, and torrents whose folders have the same name ("Saison 1") share one.
func (service *Service) own(ctx context.Context, d *Download, files []sonarr.ImportItem) ([]sonarr.ImportItem, error) {
	names, err := service.ownNames(ctx, d)
	if err != nil || d.NotInClient {
		return nil, err
	}
	return slices.DeleteFunc(files, func(f sonarr.ImportItem) bool { return !ownPath(f.Path, names) }), nil
}

// ownPath reports whether path ends with one of the torrent's file names.
func ownPath(file string, names []string) bool {
	file = strings.ReplaceAll(file, `\`, "/")
	for _, name := range names {
		name = strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/")
		if name != "" && (file == name || strings.HasSuffix(file, "/"+name)) {
			return true
		}
	}
	return false
}

var videoExtensions = []string{".mkv", ".mp4", ".avi", ".m4v", ".ts", ".m2ts", ".mov", ".wmv", ".mpg", ".mpeg", ".webm"}

func isVideo(file string) bool {
	return slices.Contains(videoExtensions, strings.ToLower(path.Ext(file)))
}

func sampleRejected(item radarr.ImportItem) bool {
	if strings.Contains(strings.ToLower(path.Base(item.Path)), "sample") {
		return true
	}
	return slices.ContainsFunc(item.Rejections, func(r radarr.ImportRejection) bool {
		return strings.Contains(strings.ToLower(r.Reason), "sample")
	})
}

// episodeOrders is what Overfin says of a series, nil when it can't say: a
// series without a TMDB ID, or Overfin not there.
func (service *Service) episodeOrders(ctx context.Context, cfg config.Config, tmdbID int) *overfin.EpisodeOrders {
	if tmdbID == 0 || cfg.Overfin.URL == "" {
		return nil
	}
	service.ordersMu.Lock()
	cached, ok := service.orders[tmdbID]
	service.ordersMu.Unlock()
	if ok && service.now().Sub(cached.at) < ordersKeep {
		return cached.orders
	}
	orders, err := service.inv.OverfinClient().WithContext(ctx).EpisodeOrders(tmdbID)
	if err != nil {
		log.Printf("[imports] what Overfin says of series %d: %v", tmdbID, err)
		return nil
	}
	service.ordersMu.Lock()
	service.orders[tmdbID] = cachedOrders{orders: orders, at: service.now()}
	service.ordersMu.Unlock()
	return orders
}

// operatorSays puts the operator's word over identify's: a file they said is
// an episode of the series goes there, and nothing else claims that episode
// meanwhile. Episodes that aren't the series' are ignored.
func operatorSays(files, imports []sonarr.ImportItem, waiting []waitingFile, chosen map[string][]int, episodes []sonarr.Episode) ([]sonarr.ImportItem, []waitingFile) {
	if len(chosen) == 0 {
		return imports, waiting
	}
	valid := map[int]bool{}
	for _, e := range episodes {
		valid[e.ID] = true
	}
	said := map[string][]sonarr.ImportEpisode{}
	taken := map[int]bool{}
	for path, ids := range chosen {
		var list []sonarr.ImportEpisode
		for _, id := range ids {
			if valid[id] {
				list = append(list, sonarr.ImportEpisode{ID: id})
				taken[id] = true
			}
		}
		if len(list) > 0 {
			said[path] = list
		}
	}
	var out []sonarr.ImportItem
	for _, item := range files {
		if list, ok := said[item.Path]; ok {
			item.Episodes = list
			out = append(out, item)
		}
	}
	for _, item := range imports {
		if _, ok := said[item.Path]; ok {
			continue
		}
		if slices.ContainsFunc(item.Episodes, func(e sonarr.ImportEpisode) bool { return taken[e.ID] }) {
			waiting = append(waiting, waitingFile{Path: item.Path, Why: "You said another file is this episode."})
			continue
		}
		out = append(out, item)
	}
	waiting = slices.DeleteFunc(waiting, func(file waitingFile) bool {
		_, ok := said[file.Path]
		return ok
	})
	return out, waiting
}

func (service *Service) load() map[string]*Download {
	out := map[string]*Download{}
	raw, err := service.inv.Store().Meta(stateKey)
	if err != nil || raw == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		log.Printf("[imports] the blocked downloads are unreadable, started again: %v", err)
		return map[string]*Download{}
	}
	return out
}

func (service *Service) save(state map[string]*Download) error {
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return service.inv.Store().SetMeta(stateKey, string(encoded))
}
