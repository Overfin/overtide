package blocked

import (
	"context"
	"fmt"
	"log"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/services/sonarr"
)

// Double episodes: a file holding two episodes (or more) that Sonarr
// imported as the first alone, the next episode left without a file
// ("Prison Break S04E01 & 2 (Scylla) (Breaking and Entering)" filed as
// S04E01, S04E02 missing). Overtide looks for them in what Sonarr says is
// missing: an aired episode without a file whose previous episode's file,
// by its name in the torrent it came from, holds both. That torrent's
// file is imported again with all its episodes (Sonarr replaces the old
// file, and names the new one for both, as Jellyfin reads them).

// doublesEvery is how often the library is looked at for them.
const doublesEvery = time.Hour

// doubleMark is an episode range in a file's name: S04E01 & 2, S04E01-02,
// S04E01E02, S04E01-E02, S04E01 and 02, S04E01+02.
var doubleMark = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,3})[ ._-]?e(\d{1,4})(?:\s*(?:&|-|\+|and)\s*e?|[ ._-]?e)(\d{1,4})(?:[^0-9]|$)`)

// heldRange is the season and first and last episode a file's name holds,
// ok false when it holds one episode or gives no range.
func heldRange(file string) (season, first, last int, ok bool) {
	m := doubleMark.FindStringSubmatch(path.Base(strings.ReplaceAll(file, `\`, "/")))
	if m == nil {
		return 0, 0, 0, false
	}
	season, _ = strconv.Atoi(m[1])
	first, _ = strconv.Atoi(m[2])
	last, _ = strconv.Atoi(m[3])
	// A last no further than a few after the first: a year or a resolution
	// after the number isn't a range.
	if last <= first || last-first > 3 {
		return 0, 0, 0, false
	}
	return season, first, last, true
}

// checkDoubles looks for double episodes in each Sonarr and imports them
// again (in dry run, it only says so in the log).
func (service *Service) checkDoubles(ctx context.Context, cfg config.Config, dryRun bool) (int, error) {
	twins := service.twins
	if twins == nil {
		twins = service.torrentTwins
	}
	fixed := 0
	for _, svc := range cfg.ServicesOfType("sonarr") {
		client, err := service.inv.SonarrClient(svc.ID)
		if err != nil {
			return fixed, err
		}
		client = client.WithContext(ctx)
		missing, err := client.MissingEpisodes()
		if err != nil {
			return fixed, fmt.Errorf("%s's missing episodes: %w", svc.Name, err)
		}
		bySeries := map[int][]sonarr.Episode{}
		for _, e := range missing {
			if e.EpisodeNumber > 1 {
				bySeries[e.SeriesID] = append(bySeries[e.SeriesID], e)
			}
		}
		for seriesID, gaps := range bySeries {
			n, err := service.fixDoubles(ctx, client, seriesID, gaps, twins, dryRun)
			fixed += n
			if err != nil {
				log.Printf("[imports] double episodes of series %d: %v", seriesID, err)
			}
		}
	}
	return fixed, nil
}

// fixDoubles puts right one series' double episodes.
func (service *Service) fixDoubles(ctx context.Context, client *sonarr.Client, seriesID int, gaps []sonarr.Episode, twins func([]string) map[string]torrentTwin, dryRun bool) (int, error) {
	series, err := client.OneSeries(seriesID)
	if err != nil {
		return 0, err
	}
	episodes, err := client.Episodes(seriesID)
	if err != nil {
		return 0, err
	}
	records, err := client.EpisodeFiles(seriesID)
	if err != nil {
		return 0, err
	}
	fileOf := map[int]string{}
	for _, r := range records {
		fileOf[r.ID] = path.Join(series.Path, r.Relative)
	}
	byNumber := map[[2]int]sonarr.Episode{}
	held := map[int]int{} // episodes per file
	for _, e := range episodes {
		byNumber[[2]int{e.SeasonNumber, e.EpisodeNumber}] = e
		if e.HasFile {
			held[e.EpisodeFileID]++
		}
	}
	type candidate struct {
		library string
	}
	var found []candidate
	seen := map[string]bool{}
	for _, gap := range gaps {
		prev, ok := byNumber[[2]int{gap.SeasonNumber, gap.EpisodeNumber - 1}]
		library := fileOf[prev.EpisodeFileID]
		if !ok || !prev.HasFile || library == "" || held[prev.EpisodeFileID] != 1 || seen[library] {
			continue
		}
		found = append(found, candidate{library: library})
		seen[library] = true
	}
	if len(found) == 0 {
		return 0, nil
	}
	libraries := make([]string, 0, len(found))
	for _, c := range found {
		libraries = append(libraries, c.library)
	}
	twinOf := twins(libraries)
	var again []sonarr.ImportItem
	var names []string
	for _, c := range found {
		twin, ok := twinOf[c.library]
		if !ok {
			continue
		}
		season, first, last, ok := heldRange(twin.Path)
		if !ok {
			continue
		}
		var ids []int
		for n := first; n <= last; n++ {
			e, ok := byNumber[[2]int{season, n}]
			if !ok {
				ids = nil
				break
			}
			ids = append(ids, e.ID)
		}
		// The library file must be the range's first episode, and some of
		// the others without a file.
		if len(ids) < 2 || fileOf[byNumber[[2]int{season, first}].EpisodeFileID] != c.library {
			continue
		}
		// A name with titles must name the others too: a double-length
		// episode the release numbers as two ("S07E22 - E23 - Goodbye,
		// Michael") is one in Sonarr, whose E23 is another.
		if named, others := namesTitles(twin.Path, byNumber, season, first, last); named && !others {
			continue
		}
		lacking := false
		for n := first + 1; n <= last; n++ {
			lacking = lacking || !byNumber[[2]int{season, n}].HasFile
		}
		if !lacking {
			continue
		}
		if dryRun {
			log.Printf("[imports] dry run: would import %s again as episodes %d-%d of %s season %d", path.Base(twin.Path), first, last, series.Title, season)
			continue
		}
		items, err := client.FolderItems(path.Dir(twin.Path))
		if err != nil {
			return 0, err
		}
		i := slices.IndexFunc(items, func(item sonarr.ImportItem) bool { return item.Path == twin.Path })
		if i < 0 {
			continue
		}
		item := items[i]
		item.Episodes = nil
		for _, id := range ids {
			item.Episodes = append(item.Episodes, sonarr.ImportEpisode{ID: id})
		}
		item.DownloadID = twin.Hash
		again = append(again, item)
		names = append(names, path.Base(twin.Path))
	}
	if len(again) == 0 {
		return 0, nil
	}
	release := service.inv.LockFiles()
	err = service.follow(ctx, func() (int, error) { return client.ImportAs(seriesID, again, "copy") }, client.CommandStatus)
	release()
	if err != nil {
		return 0, err
	}
	log.Printf("[imports] %s: imported again with all their episodes: %s", series.Title, strings.Join(names, ", "))
	return len(again), nil
}

// namesTitles says whether a file's name gives the title of an episode of
// its range (named), and of one after the first (others).
func namesTitles(file string, byNumber map[[2]int]sonarr.Episode, season, first, last int) (named, others bool) {
	name := comparableTitle(path.Base(strings.ReplaceAll(file, `\`, "/")))
	for n := first; n <= last; n++ {
		title := comparableTitle(byNumber[[2]int{season, n}].Title)
		if len(title) < 3 || !strings.Contains(name, title) {
			continue
		}
		named = true
		others = others || n > first
	}
	return named, others
}

// torrentTwin is a library file's twin in a torrent: the same data (device
// and inode) at the torrent's path.
type torrentTwin struct {
	Path, Hash string
}

// torrentTwins finds each library file's twin in a torrent, from the
// inventory's file snapshot; a file without one is left out.
func (service *Service) torrentTwins(paths []string) map[string]torrentTwin {
	out := map[string]torrentTwin{}
	files, _, torrentRefs, _, err := service.inv.FileSnapshot()
	if err != nil {
		return out
	}
	type identity struct{ device, inode uint64 }
	byPath := map[string]identity{}
	for _, f := range files {
		if f.IdentityKnown {
			byPath[f.Path] = identity{f.Device, f.Inode}
		}
	}
	byIdentity := map[identity]torrentTwin{}
	for _, r := range torrentRefs {
		if id, ok := byPath[r.Path]; ok {
			byIdentity[id] = torrentTwin{Path: r.Path, Hash: strings.ToLower(r.Hash)}
		}
	}
	for _, p := range paths {
		if id, ok := byPath[p]; ok {
			if twin, ok := byIdentity[id]; ok {
				out[p] = twin
			}
		}
	}
	return out
}
