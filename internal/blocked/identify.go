package blocked

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/overfin/overtide/internal/services/overfin"
	"github.com/overfin/overtide/internal/services/sonarr"
)

// airedMargin keeps the episodes aired just now out of the counts Sonarr and
// TMDB are compared on: they may disagree on them by a day.
const airedMargin = 48 * time.Hour

// waitingFile is a file of a download that isn't imported, because nothing
// says which episode it is.
type waitingFile struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// episodeMark is where a file's name gives its number: S03E01 or 3x01, with
// more episodes after it for a file holding several.
var episodeMark = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:s\d{1,3}[ ._-]?e\d{1,4}(?:[ ._-]?e\d{1,4}|-\d{1,4})*|\d{1,3}x\d{2,4})(?:[^a-z0-9]|$)`)

// seasonMark gives the season in a file's name.
var seasonMark = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:s(\d{1,3})[ ._-]?e\d|(\d{1,3})x\d{2})`)

// fileSeason is the season a file's name says, -1 when it doesn't.
func fileSeason(file string) int {
	match := seasonMark.FindStringSubmatch(path.Base(strings.ReplaceAll(file, `\`, "/")))
	if match == nil {
		return -1
	}
	number, err := strconv.Atoi(match[1] + match[2])
	if err != nil {
		return -1
	}
	return number
}

// standaloneNumber finds numbers on their own in a file's name.
var standaloneNumber = regexp.MustCompile(`(?:^|[ ._-])(\d{1,4})(?:[ ._-]|$)`)

// seriesYear is the year Sonarr adds to some series' titles.
var seriesYear = regexp.MustCompile(` \(\d{4}\)$`)

// fileAbsolute is the absolute number in a name like "One Piece 783 MULTI":
// the number right after the series' title, with no season mark. 0 when it
// has none. Nothing but the series' title may come before it, so a number
// that's part of a longer name isn't taken for one.
func fileAbsolute(file, series string) int {
	name := path.Base(strings.ReplaceAll(file, `\`, "/"))
	name = strings.TrimSuffix(name, path.Ext(name))
	if seasonMark.MatchString(name) {
		return 0
	}
	want := comparableTitle(seriesYear.ReplaceAllString(series, ""))
	if want == "" {
		return 0
	}
	for _, at := range standaloneNumber.FindAllStringSubmatchIndex(name, -1) {
		if comparableTitle(name[:at[0]]) == want {
			number, err := strconv.Atoi(name[at[2]:at[3]])
			if err != nil {
				return 0
			}
			return number
		}
	}
	return 0
}

// placeAbsolute puts an anime's files named by absolute number on their
// episodes: such a number means one episode, whatever the seasons' order.
func placeAbsolute(files []sonarr.ImportItem, episodes []sonarr.Episode, series string) []sonarr.ImportItem {
	byAbsolute := map[int]int{}
	for _, e := range episodes {
		if e.AbsoluteNumber > 0 {
			byAbsolute[e.AbsoluteNumber] = e.ID
		}
	}
	out := slices.Clone(files)
	for i := range out {
		if id, ok := byAbsolute[fileAbsolute(out[i].Path, series)]; ok {
			out[i].Episodes = []sonarr.ImportEpisode{{ID: id}}
			out[i].ByAbsolute = true
		}
	}
	return out
}

// releaseWords start what comes after an episode's title in a file's name.
var releaseWords = regexp.MustCompile(`(?i)[ ._-](?:multi|vff|vfq|vfi|vf2?|vostfr|french|truefrench|english|custom|ad|repack|proper|final|internal|uncut|extended|\d{3,4}p|web(?:-?dl|rip)?|blu-?ray|bdrip|hdtv|hdlight|amzn|nf|dsnp|hmax|atvp|hulu|x26[45]|h\.?26[45]|hevc|av1|dv|hdr|sdr|ddp?\d|e?ac3|aac|opus|10bits?)(?:[ ._-]|$)`)

// fileTitle is the episode title in a file's name, "" when it has none.
func fileTitle(file string) string {
	name := path.Base(strings.ReplaceAll(file, `\`, "/"))
	name = strings.TrimSuffix(name, path.Ext(name))
	mark := episodeMark.FindStringIndex(name)
	if mark == nil {
		return ""
	}
	rest := name[mark[1]:]
	// What's before the release's words, those included if they come first.
	// "Final" is a release's word only right after the number (S14E10.FINAL);
	// after a title's first word, it's the title's ("The Final Break").
	spaced := " " + rest
	for from := 0; from < len(spaced); {
		at := releaseWords.FindStringIndex(spaced[from:])
		if at == nil {
			break
		}
		start := from + at[0]
		word := strings.Trim(strings.ToLower(spaced[start:from+at[1]]), " ._-")
		if word == "final" && strings.Trim(spaced[:start], " ._-") != "" {
			from = start + 1
			continue
		}
		rest = spaced[:start]
		break
	}
	return strings.Trim(strings.NewReplacer(".", " ", "_", " ").Replace(rest), " -")
}

// match is the episode whose title is the file's, as it is; else the
// episodes its parentheses name, every one of them (a file holding parts:
// "The Final Break (The Old Ball and Chain & Free)" is The Old Ball and
// Chain and Free); else the episode whose title is the file's without its
// parentheses (The Final Break). Nil when none is one episode for sure.
func (index titleIndex) match(title string) []int {
	if ids := index[comparableTitle(title)]; len(ids) == 1 {
		return ids
	}
	if parts := index.parts(title); len(parts) > 1 {
		return parts
	}
	if bare := parenthesized.ReplaceAllString(title, " "); bare != title {
		if ids := index[comparableTitle(bare)]; len(ids) == 1 {
			return ids
		}
	}
	return nil
}

// partSplit is what separates the parts a parenthesis names.
var partSplit = regexp.MustCompile(`\s*(?:&|\+|/|;)\s*`)

// parts are the episodes a title's parentheses name, each one episode for
// sure, every name matched, at least two: nil else. A parenthesis is one
// title ("(Breaking and Entering)"), or several split by "&", "+", "/" or
// ";" ("(The Old Ball and Chain & Free)").
func (index titleIndex) parts(title string) []int {
	var out []int
	groups := parenthesized.FindAllString(title, -1)
	for _, group := range groups {
		group = strings.Trim(strings.TrimSpace(group), "()[]")
		if ids := index[comparableTitle(group)]; len(ids) == 1 {
			out = append(out, ids[0])
			continue
		}
		for _, name := range partSplit.Split(group, -1) {
			ids := index[comparableTitle(name)]
			if len(ids) != 1 {
				return nil
			}
			out = append(out, ids[0])
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) < 2 {
		return nil
	}
	return out
}

// parenthesized is a part of a title in parentheses or brackets.
var parenthesized = regexp.MustCompile(`\s*[(\[][^)\]]*[)\]]`)

// accents are the letters a title may be written with or without.
var accents = strings.NewReplacer("à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "æ", "ae", "ç", "c", "è", "e", "é", "e", "ê", "e", "ë", "e", "ì", "i", "í", "i", "î", "i", "ï", "i", "ñ", "n", "ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "œ", "oe", "ù", "u", "ú", "u", "û", "u", "ü", "u", "ý", "y", "ÿ", "y", "ß", "ss")

// comparableTitle is a title without case, accents, spaces or punctuation.
func comparableTitle(title string) string {
	title = accents.Replace(strings.ToLower(title))
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, title)
}

// noTitle matches what stands in for a title, which says nothing.
var noTitle = regexp.MustCompile(`^(?:(?:episode|episodio|chapter|chapitre|part|partie)?\d+|tba|tbd)$`)

// titleIndex is, by comparable title, the episodes that have it.
type titleIndex map[string][]int

func (index titleIndex) add(title string, id int) {
	index.addKey(comparableTitle(title), id)
	// Known by its title without its parentheses too: "Free (2)" is Free.
	if bare := parenthesized.ReplaceAllString(title, " "); bare != title {
		index.addKey(comparableTitle(bare), id)
	}
}

func (index titleIndex) addKey(key string, id int) {
	if key == "" || noTitle.MatchString(key) || slices.Contains(index[key], id) {
		return
	}
	index[key] = append(index[key], id)
}

// seasonCheck says whether a season's numbers can be believed: nothing else
// can be meant by them. It returns why not, "" when they can.
func seasonCheck(season int, episodes []sonarr.Episode, orders *overfin.EpisodeOrders, now time.Time) string {
	if orders == nil {
		return "Overfin can't say what its number means, and its name has no title to go by."
	}
	var tmdb *overfin.OrderSeason
	for i := range orders.Seasons {
		if orders.Seasons[i].Season == season {
			tmdb = &orders.Seasons[i]
		}
	}
	if tmdb == nil {
		return fmt.Sprintf("TMDB has no season %d, and its name has no title to go by.", season)
	}
	if tmdb.Rearranged {
		return fmt.Sprintf("TMDB lists another order for season %d, and its name has no title to tell them apart.", season)
	}
	cutoff := now.Add(-airedMargin)
	sonarrAired, tmdbAired := 0, 0
	for _, e := range episodes {
		if e.SeasonNumber == season && !e.AirDateUTC.IsZero() && e.AirDateUTC.Before(cutoff) {
			sonarrAired++
		}
	}
	for _, e := range tmdb.Episodes {
		if aired, err := time.Parse("2006-01-02", e.AirDate); err == nil && aired.Before(cutoff) {
			tmdbAired++
		}
	}
	if sonarrAired != tmdbAired {
		return fmt.Sprintf("Sonarr and TMDB disagree on season %d (%d and %d episodes aired), and its name has no title to go by.", season, sonarrAired, tmdbAired)
	}
	return ""
}

// packFits says, for each season of a download, whether its files are a
// whole season in Sonarr's order beyond doubt, though the numbers alone
// can't be believed (seasonCheck): by their numbers, the files hold each
// of Sonarr's episodes of the season once, and no other order has that
// many episodes in it. TMDB's own order having as many must number them as
// Sonarr does (each place's air date or title the same). A release of that
// size can then only follow Sonarr's order. An Overfin that doesn't give the
// other orders' sizes settles nothing.
func packFits(files []sonarr.ImportItem, episodes []sonarr.Episode, orders *overfin.EpisodeOrders) map[int]bool {
	out := map[int]bool{}
	if orders == nil {
		return out
	}
	seasonOf := map[int]int{}
	bySeason := map[int][]sonarr.Episode{}
	for _, e := range episodes {
		seasonOf[e.ID] = e.SeasonNumber
		bySeason[e.SeasonNumber] = append(bySeason[e.SeasonNumber], e)
	}
	held := map[int]map[int]int{} // season -> episode ID -> files holding it
	broken := map[int]bool{}      // a file of the season Sonarr makes nothing of
	for _, item := range files {
		season := -1
		if item.SeasonNumber != nil {
			season = *item.SeasonNumber
		} else if s := fileSeason(item.Path); s >= 0 {
			season = s
		}
		if season < 0 {
			continue
		}
		if len(item.Episodes) == 0 {
			broken[season] = true
			continue
		}
		for _, e := range item.Episodes {
			if seasonOf[e.ID] != season {
				broken[season] = true
				continue
			}
			if held[season] == nil {
				held[season] = map[int]int{}
			}
			held[season][e.ID]++
		}
	}
	for season, ids := range held {
		size := len(bySeason[season])
		if broken[season] || season == 0 || len(ids) != size {
			continue
		}
		once := true
		for _, n := range ids {
			once = once && n == 1
		}
		var tmdb *overfin.OrderSeason
		for i := range orders.Seasons {
			if orders.Seasons[i].Season == season {
				tmdb = &orders.Seasons[i]
			}
		}
		if !once || tmdb == nil || tmdb.OtherSizes == nil || slices.Contains(tmdb.OtherSizes, size) {
			continue
		}
		if len(tmdb.Episodes) == size && !sameOrder(bySeason[season], tmdb.Episodes) {
			continue
		}
		out[season] = true
	}
	return out
}

// sameOrder says whether Sonarr and TMDB put the same episodes in a season's
// places: each number's air date or title the same.
func sameOrder(sonarrs []sonarr.Episode, tmdbs []overfin.OrderEpisode) bool {
	byNumber := map[int]sonarr.Episode{}
	for _, e := range sonarrs {
		byNumber[e.EpisodeNumber] = e
	}
	for _, t := range tmdbs {
		s, ok := byNumber[t.Episode]
		if !ok {
			return false
		}
		sameDate := t.AirDate != "" && s.AirDate == t.AirDate
		sameTitle := comparableTitle(t.Name) != "" && comparableTitle(t.Name) == comparableTitle(s.Title)
		if !sameDate && !sameTitle {
			return false
		}
	}
	return true
}

// titlesOf indexes the titles a file's name may give: Sonarr's, and TMDB's in
// English and in the server's language, each for the Sonarr episode it
// means (tmdbEpisodes).
func titlesOf(episodes []sonarr.Episode, orders *overfin.EpisodeOrders, now time.Time) titleIndex {
	index := titleIndex{}
	for _, e := range episodes {
		index.add(e.Title, e.ID)
	}
	for id, e := range tmdbEpisodes(episodes, orders, now) {
		index.add(e.Name, id)
		index.add(e.Translated, id)
	}
	return index
}

// isSample reports whether Sonarr takes a file for a sample of the release.
func isSample(item sonarr.ImportItem) bool {
	return slices.ContainsFunc(item.Rejections, func(r sonarr.ImportRejection) bool {
		return strings.Contains(strings.ToLower(r.Reason), "sample")
	})
}

// notAnUpgrade reports whether Sonarr finds a file no better than what the
// episode has.
func notAnUpgrade(item sonarr.ImportItem) bool {
	return slices.ContainsFunc(item.Rejections, func(r sonarr.ImportRejection) bool {
		return strings.Contains(strings.ToLower(r.Reason), "upgrade")
	})
}

// identify says which files of a download are which episodes. A title in the
// file's name wins over its number; a number is believed when nothing else
// can be meant by it (seasonCheck) and the download doesn't hold more files
// for its season than the season has episodes. Any other file waits: nothing
// is imported on a guess. Samples are left out. So is a lone file no better
// than what its episode has, as Sonarr's own import would (a whole season
// replaces what it finds, so the season comes from one release).
func identify(files []sonarr.ImportItem, episodes []sonarr.Episode, orders *overfin.EpisodeOrders, now time.Time) (imports []sonarr.ImportItem, waiting []waitingFile) {
	return identifyWith(files, episodes, orders, nil, now)
}

// identifyWith is identify with the files' lengths in minutes (fileLengths):
// where lengths settle a season, the length rule (placeByLength) places its
// files: those whose numbers can't be believed, and also those whose
// numbers can when the lengths show files holding several episodes (a
// release of 22-minute files where Sonarr counts 11-minute segments). A
// file's title still wins: lengths that disagree with it settle nothing.
func identifyWith(files []sonarr.ImportItem, episodes []sonarr.Episode, orders *overfin.EpisodeOrders, lengths map[string]float64, now time.Time) (imports []sonarr.ImportItem, waiting []waitingFile) {
	index := titlesOf(episodes, orders, now)
	inSeason := map[int]int{}
	for _, e := range episodes {
		inSeason[e.SeasonNumber]++
	}
	var kept []sonarr.ImportItem
	for _, item := range files {
		if !isSample(item) {
			kept = append(kept, item)
		}
	}
	if len(kept) == 1 && notAnUpgrade(kept[0]) {
		return nil, nil
	}
	// The files for each season, by their names: Sonarr gives no season to
	// those past the end of one, which is what shows a pack in another order.
	claimed := map[int]int{}
	for _, item := range kept {
		if item.SeasonNumber != nil && *item.SeasonNumber != 0 {
			claimed[*item.SeasonNumber]++
		} else if season := fileSeason(item.Path); season >= 0 {
			claimed[season]++
		}
	}

	packs := packFits(kept, episodes, orders)

	type choice struct {
		item     sonarr.ImportItem
		episodes []int
		byTitle  bool
		why      string
	}
	guessed := func(item sonarr.ImportItem) []int {
		ids := make([]int, 0, len(item.Episodes))
		for _, e := range item.Episodes {
			ids = append(ids, e.ID)
		}
		return ids
	}
	choices := make([]choice, 0, len(kept))
	for _, item := range kept {
		c := choice{item: item}
		ids := guessed(item)
		if item.ByAbsolute {
			c.byTitle, c.episodes = true, ids
			choices = append(choices, c)
			continue
		}
		if match := index.match(fileTitle(item.Path)); len(match) == 1 {
			c.byTitle = true
			c.episodes = match
			// A file of several episodes keeps them, the title being one's.
			if len(match) == 1 && len(ids) > 1 && slices.Contains(ids, match[0]) {
				c.episodes = ids
			}
			choices = append(choices, c)
			continue
		}
		switch {
		case item.SeasonNumber == nil || len(ids) == 0:
			c.why = "Its number matches none of Sonarr's episodes, and its name no episode's title."
		case claimed[*item.SeasonNumber] > inSeason[*item.SeasonNumber]:
			c.why = fmt.Sprintf("The download has %d files for season %d, which has %d episodes in Sonarr, and its name has no title to go by.", claimed[*item.SeasonNumber], *item.SeasonNumber, inSeason[*item.SeasonNumber])
		default:
			c.why = seasonCheck(*item.SeasonNumber, episodes, orders, now)
			if packs[*item.SeasonNumber] {
				c.why = ""
			}
			if c.why == "" {
				c.episodes = ids
			}
		}
		choices = append(choices, c)
	}

	// The length rule, season by season.
	if lengths != nil {
		bySeason := map[int][]int{}
		for i, c := range choices {
			if c.item.ByAbsolute {
				continue
			}
			season := fileSeason(c.item.Path)
			if c.item.SeasonNumber != nil {
				season = *c.item.SeasonNumber
			}
			if season > 0 {
				bySeason[season] = append(bySeason[season], i)
			}
		}
		for season, idxs := range bySeason {
			paths := make([]string, 0, len(idxs))
			unsettled := false
			for _, i := range idxs {
				paths = append(paths, choices[i].item.Path)
				unsettled = unsettled || (choices[i].why != "" && !choices[i].byTitle)
			}
			places, ok := placeByLength(season, paths, lengths, episodes, orders, now)
			if !ok {
				continue
			}
			several := false
			agrees := true
			var against []int // files whose own number the lengths contradict
			for _, i := range idxs {
				got := places[choices[i].item.Path]
				several = several || len(got) > 1
				if choices[i].byTitle && !slices.Contains(got, firstOf(choices[i].episodes)) {
					agrees = false
				}
				if own := guessed(choices[i].item); !choices[i].byTitle && len(own) > 0 && !containsAll(got, own) {
					against = append(against, i)
				}
			}
			if !agrees || !(unsettled || several) {
				continue
			}
			// A file's number and its length disagree: the lengths place
			// none of the season, and every file they'd place otherwise
			// than its number waits for a choice (decided 2026-12-03: a
			// pack of E05-E08 went in as E01-E04).
			if len(against) > 0 {
				for _, i := range idxs {
					got, own := places[choices[i].item.Path], guessed(choices[i].item)
					if !choices[i].byTitle && len(own) > 0 && !slices.Equal(got, own) {
						choices[i].episodes, choices[i].why = nil, "Its number says one episode and its length another: choose which it holds."
					}
				}
				continue
			}
			for _, i := range idxs {
				choices[i].episodes, choices[i].why = places[choices[i].item.Path], ""
			}
		}
	}

	// Two files for one episode: a title beats a number, and otherwise
	// neither is believed.
	byTitle, byNumber := map[int]int{}, map[int]int{}
	for _, c := range choices {
		for _, id := range c.episodes {
			if c.byTitle {
				byTitle[id]++
			} else {
				byNumber[id]++
			}
		}
	}
	for i := range choices {
		c := &choices[i]
		for _, id := range c.episodes {
			if c.byTitle && byTitle[id] > 1 {
				c.why = "Another file's title says it's the same episode."
			}
			if !c.byTitle && byTitle[id] > 0 {
				c.why = "Another file's title says it's this episode."
			}
			if !c.byTitle && byNumber[id] > 1 {
				c.why = "Another file has the same number."
			}
		}
	}
	for _, c := range choices {
		if c.why != "" {
			waiting = append(waiting, waitingFile{Path: c.item.Path, Why: c.why})
			continue
		}
		item := c.item
		item.Episodes = make([]sonarr.ImportEpisode, 0, len(c.episodes))
		for _, id := range c.episodes {
			item.Episodes = append(item.Episodes, sonarr.ImportEpisode{ID: id})
		}
		imports = append(imports, item)
	}
	return imports, waiting
}

// firstOf is ids' first, 0 for none.
func firstOf(ids []int) int {
	if len(ids) == 0 {
		return 0
	}
	return ids[0]
}

// containsAll says whether every ID of want is in got.
func containsAll(got, want []int) bool {
	for _, id := range want {
		if !slices.Contains(got, id) {
			return false
		}
	}
	return true
}
