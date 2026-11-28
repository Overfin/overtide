package blocked

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/overfin/overtide/internal/arrfake"
	"github.com/overfin/overtide/internal/services/overfin"
	"github.com/overfin/overtide/internal/services/sonarr"
)

func TestFileTitle(t *testing.T) {
	for file, want := range map[string]string{
		"/d/Futurama 3x01 - Amazones amoureuses.mkv":                      "Amazones amoureuses",
		"/d/Futurama.S03E01.MULTI.1080p.WEB.H265-GROUP.mkv":               "",
		"/d/Futurama.S03E22.FINAL.MULTI.1080p.WEB.H265-GROUP.mkv":         "",
		"/d/1670 - S01E01 - L'assemblée 2160p.DV.HDR.x265-GROUP.mkv":      "L'assemblée",
		"/d/1670.S03E01.Examen.sarmate.MULTi.1080p.NF.WEB.SDR.H265-X.mkv": "Examen sarmate",
		"/d/Show.S01E02E03.The.Double.Bill.1080p.WEB.mkv":                 "The Double Bill",
		"/d/Show.S01E05.mkv":                    "",
		"/d/No number here.mkv":                 "",
		`C:\d\Show - S01E02 - Windows Path.mkv`: "Windows Path",
		"/d/Prison Break S04E23-24 The Final Break (The Old Ball and Chain & Free).mkv": "The Final Break (The Old Ball and Chain & Free)",
		"/d/Show.S01E01-02.The.Pilot.1080p.mkv":                                         "The Pilot",
		"/d/Show.S02E10.FiNAL.MULTi.1080p.WEB.mkv":                                      "",
	} {
		if got := fileTitle(file); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
	for file, want := range map[string]int{"/d/S.S03E01.mkv": 3, "/d/S 12x05 - T.mkv": 12, "/d/s00e01.mkv": 0, "/d/Bonus.mkv": -1, "/d/S.2020.1080p.mkv": -1} {
		if got := fileSeason(file); got != want {
			t.Errorf("%s: season %d, want %d", file, got, want)
		}
	}
	if a, b := comparableTitle("L'Été, à Noël!"), comparableTitle("l ete a noel"); a != b {
		t.Errorf("%q and %q", a, b)
	}
}

// sonarrEpisodes makes a series of seasons with those numbers of episodes,
// titled "S<season>E<episode> title", aired long ago. IDs are 100*season+episode.
func sonarrEpisodes(now time.Time, seasons map[int]int) []sonarr.Episode {
	var out []sonarr.Episode
	for season, count := range seasons {
		for e := 1; e <= count; e++ {
			out = append(out, sonarr.Episode{ID: 100*season + e, SeasonNumber: season, EpisodeNumber: e,
				Title: "Season " + strconv.Itoa(season) + " Title " + strconv.Itoa(e), AirDateUTC: now.AddDate(-1, 0, 0)})
		}
	}
	return out
}

func tmdbOrders(now time.Time, seasons map[int]int) *overfin.EpisodeOrders {
	orders := &overfin.EpisodeOrders{}
	for season, count := range seasons {
		s := overfin.OrderSeason{Season: season}
		for e := 1; e <= count; e++ {
			s.Episodes = append(s.Episodes, overfin.OrderEpisode{Episode: e, AirDate: now.AddDate(-1, 0, 0).Format("2006-01-02"), Name: "Season " + strconv.Itoa(season) + " Title " + strconv.Itoa(e)})
		}
		orders.Seasons = append(orders.Seasons, s)
	}
	return orders
}

// packFile is a file as Sonarr's manual import lists it: its guess from the
// number in the name.
func packFile(name string, season int, guessed ...int) sonarr.ImportItem {
	item := sonarr.ImportItem{Path: "/downloads/pack/" + name}
	if season != 0 {
		item.SeasonNumber = &season
	}
	for _, id := range guessed {
		item.Episodes = append(item.Episodes, sonarr.ImportEpisode{ID: id})
	}
	return item
}

func chosen(items []sonarr.ImportItem) map[string][]int {
	out := map[string][]int{}
	for _, item := range items {
		for _, e := range item.Episodes {
			out[item.Path[len("/downloads/pack/"):]] = append(out[item.Path[len("/downloads/pack/"):]], e.ID)
		}
	}
	return out
}

func waitingNames(files []waitingFile) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path[len("/downloads/pack/"):])
	}
	slices.Sort(out)
	return out
}

func TestIdentify(t *testing.T) {
	now := *arrfake.Day("2026-11-01")
	seasons := map[int]int{1: 3, 2: 2}
	episodes := sonarrEpisodes(now, seasons)
	orders := tmdbOrders(now, seasons)

	// Numbers believed: one order, counts agree.
	imports, waiting := identify([]sonarr.ImportItem{packFile("S.S01E01.mkv", 1, 101), packFile("S.S01E02.mkv", 1, 102)}, episodes, orders, now)
	if got := chosen(imports); len(waiting) != 0 || len(got) != 2 || got["S.S01E02.mkv"][0] != 102 {
		t.Errorf("one order: %v, waiting %v", got, waiting)
	}

	// Overfin can't tell: the number waits, a title doesn't.
	imports, waiting = identify([]sonarr.ImportItem{packFile("S.S01E01.mkv", 1, 101), packFile("S.S01E02.Season.2.Title.1.mkv", 1, 102)}, episodes, nil, now)
	if got := chosen(imports); len(got) != 1 || got["S.S01E02.Season.2.Title.1.mkv"][0] != 201 || !slices.Equal(waitingNames(waiting), []string{"S.S01E01.mkv"}) {
		t.Errorf("no Overfin: %v, waiting %v", got, waiting)
	}

	// Another order rearranges the season.
	rearranged := tmdbOrders(now, seasons)
	for i := range rearranged.Seasons {
		rearranged.Seasons[i].Rearranged = rearranged.Seasons[i].Season == 1
	}
	imports, waiting = identify([]sonarr.ImportItem{packFile("S.S01E01.mkv", 1, 101), packFile("S.S02E01.mkv", 2, 201)}, episodes, rearranged, now)
	if got := chosen(imports); len(got) != 1 || got["S.S02E01.mkv"][0] != 201 || !slices.Equal(waitingNames(waiting), []string{"S.S01E01.mkv"}) {
		t.Errorf("rearranged: %v, waiting %v", got, waiting)
	}

	// Sonarr and TMDB disagree on how many aired, not on future episodes,
	// nor on one aired just now.
	other := tmdbOrders(now, map[int]int{1: 4, 2: 2})
	if imports, waiting = identify([]sonarr.ImportItem{packFile("S.S01E01.mkv", 1, 101)}, episodes, other, now); len(imports) != 0 || len(waiting) != 1 {
		t.Errorf("counts differ: %v, waiting %v", imports, waiting)
	}
	withNew := append(slices.Clone(episodes), sonarr.Episode{ID: 104, SeasonNumber: 1, EpisodeNumber: 4, AirDateUTC: now.Add(-time.Hour)}, sonarr.Episode{ID: 105, SeasonNumber: 1, EpisodeNumber: 5})
	if imports, waiting = identify([]sonarr.ImportItem{packFile("S.S01E04.mkv", 1, 104)}, withNew, orders, now); len(imports) != 1 || len(waiting) != 0 {
		t.Errorf("a new episode: %v, waiting %v", imports, waiting)
	}

	// A pack longer than the season, Futurama's way: every number waits,
	// though each looks fine; titles still go, across seasons.
	imports, waiting = identify([]sonarr.ImportItem{
		packFile("S.S01E01.mkv", 1, 101),
		packFile("S.S01E02.mkv", 1, 102),
		packFile("S.S01E03.mkv", 1, 103),
		packFile("S.S01E04.Season.2.Title.2.mkv", 1),
	}, episodes, orders, now)
	if got := chosen(imports); len(got) != 1 || got["S.S01E04.Season.2.Title.2.mkv"][0] != 202 || len(waiting) != 3 {
		t.Errorf("long pack: %v, waiting %v", got, waiting)
	}

	// The same, as Sonarr really lists it: it gives files past the season's
	// end no season. The numbers that look fine must wait all the same.
	past := packFile("S.S01E04.mkv", 0)
	imports, waiting = identify([]sonarr.ImportItem{packFile("S.S01E01.mkv", 1, 101), packFile("S.S01E02.mkv", 1, 102), packFile("S.S01E03.mkv", 1, 103), past}, episodes, orders, now)
	if len(imports) != 0 || len(waiting) != 4 {
		t.Errorf("long pack, no season past the end: %v, waiting %v", imports, waiting)
	}

	// No number Sonarr knows, no title.
	if imports, waiting = identify([]sonarr.ImportItem{packFile("S.S09E09.mkv", 9)}, episodes, orders, now); len(imports) != 0 || len(waiting) != 1 {
		t.Errorf("unknown: %v, waiting %v", imports, waiting)
	}
	if imports, waiting = identify([]sonarr.ImportItem{packFile("Bonus.mkv", 0)}, episodes, orders, now); len(imports) != 0 || len(waiting) != 1 {
		t.Errorf("no number at all: %v, waiting %v", imports, waiting)
	}

	// Two files for one episode: the title's wins; with two numbers or two
	// titles, none.
	imports, waiting = identify([]sonarr.ImportItem{packFile("S.S01E01.mkv", 1, 101), packFile("S.S01E02.Season.1.Title.1.mkv", 1, 102)}, episodes, orders, now)
	if got := chosen(imports); len(got) != 1 || got["S.S01E02.Season.1.Title.1.mkv"][0] != 101 || !slices.Equal(waitingNames(waiting), []string{"S.S01E01.mkv"}) {
		t.Errorf("title beats number: %v, waiting %v", got, waiting)
	}
	if imports, waiting = identify([]sonarr.ImportItem{packFile("A.S01E01.mkv", 1, 101), packFile("B.S01E01.mkv", 1, 101)}, episodes, orders, now); len(imports) != 0 || len(waiting) != 2 {
		t.Errorf("same number: %v, waiting %v", imports, waiting)
	}
	if imports, waiting = identify([]sonarr.ImportItem{packFile("A.S01E01.Season.1.Title.1.mkv", 1), packFile("B.S01E02.Season.1.Title.1.mkv", 1)}, episodes, orders, now); len(imports) != 0 || len(waiting) != 2 {
		t.Errorf("same title: %v, waiting %v", imports, waiting)
	}

	// A title two episodes share says nothing, and stand-ins for titles
	// neither.
	same := slices.Clone(episodes)
	for i := range same {
		same[i].Title = "Pilot"
	}
	same[0].Title = "Episode 1"
	if imports, waiting = identify([]sonarr.ImportItem{packFile("S.S01E01.Pilot.mkv", 1, 101)}, same, tmdbOrders(now, seasons), now); len(waiting) != 0 || chosen(imports)["S.S01E01.Pilot.mkv"][0] != 101 {
		t.Errorf("a shared title: %v, waiting %v", imports, waiting)
	}

	// Multi-episode files keep their episodes, by number or by a title of one.
	imports, _ = identify([]sonarr.ImportItem{packFile("S.S01E01E02.mkv", 1, 101, 102)}, episodes, orders, now)
	if got := chosen(imports)["S.S01E01E02.mkv"]; !slices.Equal(got, []int{101, 102}) {
		t.Errorf("two episodes: %v", got)
	}
	imports, _ = identify([]sonarr.ImportItem{packFile("S.S01E01E02.Season.1.Title.2.mkv", 1, 101, 102)}, episodes, orders, now)
	if got := chosen(imports)["S.S01E01E02.Season.1.Title.2.mkv"]; !slices.Equal(got, []int{101, 102}) {
		t.Errorf("two episodes, a title: %v", got)
	}

	// A sample is left out, and doesn't count toward the pack.
	sample := packFile("S.S01E01.sample.mkv", 1, 101)
	sample.Rejections = []sonarr.ImportRejection{{Reason: "Sample"}}
	imports, waiting = identify([]sonarr.ImportItem{sample, packFile("S.S01E01.mkv", 1, 101), packFile("S.S01E02.mkv", 1, 102), packFile("S.S01E03.mkv", 1, 103)}, episodes, orders, now)
	if len(imports) != 3 || len(waiting) != 0 {
		t.Errorf("sample: %v, waiting %v", imports, waiting)
	}

	// Not an upgrade: a lone file is dropped, a pack's goes in.
	lower := packFile("S.S01E01.mkv", 1, 101)
	lower.Rejections = []sonarr.ImportRejection{{Reason: "Not an upgrade for existing episode file(s)"}}
	if imports, waiting = identify([]sonarr.ImportItem{lower}, episodes, orders, now); len(imports) != 0 || len(waiting) != 0 {
		t.Errorf("a lone file, no upgrade: %v, waiting %v", imports, waiting)
	}
	if imports, _ = identify([]sonarr.ImportItem{lower, packFile("S.S01E02.mkv", 1, 102)}, episodes, orders, now); len(imports) != 2 {
		t.Errorf("a pack's file, no upgrade: %v", imports)
	}

	// TMDB's title in the server's language leads to Sonarr's episode, by
	// the English title even across seasons.
	translated := tmdbOrders(now, seasons)
	translated.Seasons[0].Episodes[0].Translated = "Amazones amoureuses"
	name := translated.Seasons[0].Episodes[0].Name
	var want int
	for _, e := range episodes {
		if e.Title == name {
			want = e.ID
		}
	}
	imports, waiting = identify([]sonarr.ImportItem{packFile("Show 3x01 - Amazones amoureuses.mkv", 3, 999)}, episodes, translated, now)
	if got := chosen(imports)["Show 3x01 - Amazones amoureuses.mkv"]; len(waiting) != 0 || len(got) != 1 || got[0] != want {
		t.Errorf("translated: %v, want %d, waiting %v", got, want, waiting)
	}
}

func TestAbsoluteNumbers(t *testing.T) {
	for _, c := range []struct {
		file, series string
		want         int
	}{
		{"/d/One Piece 783 MULTI ''Sanji Rentre Au Bercail''.mkv", "One Piece", 783},
		{"/d/One Piece 0878 Multi ''Le Monde''.mkv", "One Piece", 878},
		{"/d/One.Piece.1100.1080p.mkv", "One Piece", 1100},
		{"/d/Doraemon - 12.mkv", "Doraemon (2005)", 12},
		{"/d/Mob Psycho 100 - 05.mkv", "Mob Psycho 100", 5},
		{"/d/One Piece S19E04 783.mkv", "One Piece", 0},
		{"/d/Other Show 783.mkv", "One Piece", 0},
		{"/d/One Piece Film 2.mkv", "One Piece", 0},
		{"/d/One Piece.mkv", "One Piece", 0},
	} {
		if got := fileAbsolute(c.file, c.series); got != c.want {
			t.Errorf("%s: %d, want %d", c.file, got, c.want)
		}
	}
	now := *arrfake.Day("2026-11-01")
	episodes := []sonarr.Episode{{ID: 1, SeasonNumber: 19, EpisodeNumber: 4, AbsoluteNumber: 783}, {ID: 2, SeasonNumber: 19, EpisodeNumber: 5, AbsoluteNumber: 784}}
	files := placeAbsolute([]sonarr.ImportItem{
		{Path: "/downloads/pack/One Piece 783 MULTI.mkv"},
		{Path: "/downloads/pack/One Piece 784 MULTI.mkv"},
		{Path: "/downloads/pack/One Piece 999 MULTI.mkv"},
	}, episodes, "One Piece")
	imports, waiting := identify(files, episodes, nil, now)
	got := chosen(imports)
	if len(got) != 2 || got["One Piece 783 MULTI.mkv"][0] != 1 || got["One Piece 784 MULTI.mkv"][0] != 2 || !slices.Equal(waitingNames(waiting), []string{"One Piece 999 MULTI.mkv"}) {
		t.Errorf("%v, waiting %v", got, waiting)
	}
}

// A whole season in Sonarr's order settles what the numbers alone don't:
// another order rearranges the season but has another size, or TMDB counts
// another number of episodes. Anything less than proof still waits.
func TestPackFits(t *testing.T) {
	now := *arrfake.Day("2026-11-01")
	seasons := map[int]int{1: 3, 2: 2}
	episodes := sonarrEpisodes(now, seasons)
	for i := range episodes {
		episodes[i].AirDate = episodes[i].AirDateUTC.Format("2006-01-02")
	}
	whole := []sonarr.ImportItem{packFile("S.S01E01.mkv", 1, 101), packFile("S.S01E02-E03.mkv", 1, 102, 103)}
	rearranged := func(sizes []int) *overfin.EpisodeOrders {
		o := tmdbOrders(now, seasons)
		for i := range o.Seasons {
			o.Seasons[i].OtherSizes = []int{}
			if o.Seasons[i].Season == 1 {
				o.Seasons[i].Rearranged, o.Seasons[i].OtherSizes = true, sizes
			}
		}
		return o
	}

	// Another order of 4 episodes: 3 files' worth can only be Sonarr's.
	imports, waiting := identify(whole, episodes, rearranged([]int{4}), now)
	if got := chosen(imports); len(waiting) != 0 || !slices.Equal(got["S.S01E02-E03.mkv"], []int{102, 103}) {
		t.Errorf("another size: %v, waiting %v", got, waiting)
	}
	// Another order of 3: it could be that one.
	if imports, waiting = identify(whole, episodes, rearranged([]int{2, 3}), now); len(imports) != 0 || len(waiting) != 2 {
		t.Errorf("same size: %v, waiting %v", imports, waiting)
	}
	// An Overfin that doesn't give sizes settles nothing.
	if imports, waiting = identify(whole, episodes, rearranged(nil), now); len(imports) != 0 {
		t.Errorf("no sizes: %v, waiting %v", imports, waiting)
	}
	// Not the whole season, or an episode twice: waits.
	if imports, _ = identify(whole[:1], episodes, rearranged([]int{4}), now); len(imports) != 0 {
		t.Errorf("part of the season: %v", imports)
	}
	twice := append(slices.Clone(whole), packFile("S.S01E03.REPACK.mkv", 1, 103))
	if imports, _ = identify(twice, episodes, rearranged([]int{4}), now); len(imports) != 0 {
		t.Errorf("an episode twice: %v", imports)
	}
	// TMDB's own order the same size but in another order (dates and
	// titles differ): waits.
	shuffled := rearranged([]int{4})
	for i := range shuffled.Seasons {
		if shuffled.Seasons[i].Season == 1 {
			for j := range shuffled.Seasons[i].Episodes {
				shuffled.Seasons[i].Episodes[j].Name, shuffled.Seasons[i].Episodes[j].AirDate = "Other "+strconv.Itoa(j), "2001-01-0"+strconv.Itoa(j+1)
			}
		}
	}
	if imports, _ = identify(whole, episodes, shuffled, now); len(imports) != 0 {
		t.Errorf("TMDB's order differs: %v", imports)
	}

	// TMDB counts 5 where Sonarr has 3 (Hunter x Hunter's 58 and 62), and
	// no other order: Sonarr's whole season goes in.
	more := tmdbOrders(now, map[int]int{1: 5, 2: 2})
	for i := range more.Seasons {
		more.Seasons[i].OtherSizes = []int{}
	}
	if imports, waiting = identify(whole, episodes, more, now); len(imports) != 2 || len(waiting) != 0 {
		t.Errorf("TMDB counts more: %v, waiting %v", imports, waiting)
	}
}

// What a file's number means in each order, and TMDB's names for Sonarr's
// episodes: by title, by number where they hold, by a date only they share.
func TestMeanings(t *testing.T) {
	now := *arrfake.Day("2026-11-01")
	episodes := []sonarr.Episode{
		{ID: 101, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pokemon I Choose You", AirDate: "1997-04-01", AirDateUTC: now.AddDate(-29, 0, 0)},
		{ID: 102, SeasonNumber: 1, EpisodeNumber: 2, Title: "Emergency", AirDate: "1997-04-08", AirDateUTC: now.AddDate(-29, 0, 0)},
	}
	orders := &overfin.EpisodeOrders{
		Seasons: []overfin.OrderSeason{{Season: 1, Rearranged: true, OtherSizes: []int{2}, Episodes: []overfin.OrderEpisode{
			{Episode: 1, Name: "Pokémon - I Choose You!", Translated: "Le départ", AirDate: "1997-04-01", Runtime: 22},
			{Episode: 2, Name: "Pokémon Emergency!", Translated: "Pokémon aux urgences", AirDate: "1997-04-08", Runtime: 23},
		}}},
		Others: []overfin.OtherOrder{{Name: "DVD", Seasons: []overfin.OrderSeason{{Season: 1, Episodes: []overfin.OrderEpisode{
			{Episode: 1, Name: "Pokémon Emergency!", Translated: "Pokémon aux urgences"},
			{Episode: 2, Name: "Pokémon - I Choose You!", Translated: "Le départ"},
		}}}}},
	}
	tmdb := tmdbEpisodes(episodes, orders, now)
	// The first by title; the second by its air date (its title differs,
	// and the season's numbers can't be believed).
	if tmdb[101].Translated != "Le départ" || tmdb[102].Translated != "Pokémon aux urgences" {
		t.Errorf("TMDB's episodes: %+v", tmdb)
	}
	got := meanings("/d/Pokemon - S01E02 - Truc.mp4", episodes, tmdb, orders)
	if len(got) != 3 || got[0].Order != "Sonarr" || got[0].Title != "Emergency" || got[0].Translated != "Pokémon aux urgences" || got[0].Runtime != 23 ||
		got[1].Order != "TMDB" || got[1].Translated != "Pokémon aux urgences" || got[2].Order != "DVD" || got[2].Translated != "Le départ" {
		t.Errorf("meanings: %+v", got)
	}
	if got := meanings("/d/Pokemon - S01E09.mp4", episodes, tmdb, orders); len(got) != 3 || !got[0].Missing || !got[1].Missing || !got[2].Missing {
		t.Errorf("past the end: %+v", got)
	}
	if got := meanings("/d/Bonus.mp4", episodes, tmdb, orders); len(got) != 0 {
		t.Errorf("no number: %+v", got)
	}
}

// A title with a part in parentheses is matched without it too; as it is
// first.
func TestTitleWithoutParentheses(t *testing.T) {
	index := titleIndex{}
	index.add("The Final Break", 3)
	index.add("Free (2)", 2)
	if got := index.match(fileTitle("/d/Prison Break S04E23-24 The Final Break (The Old Ball and Chain & Something).mkv")); !slices.Equal(got, []int{3}) {
		t.Errorf("without its parentheses: %v", got)
	}
	// The parts named, when each is an episode: those, before the whole.
	index.add("The Old Ball and Chain (1)", 1)
	if got := index.match(fileTitle("/d/Prison Break S04E23-24 The Final Break (The Old Ball and Chain & Free).mkv")); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("its parts: %v", got)
	}
	index.add("Scylla", 41)
	index.add("Breaking and Entering", 42)
	if got := index.match("& 2 (Scylla) (Breaking and Entering)"); !slices.Equal(got, []int{41, 42}) {
		t.Errorf("a parenthesis each: %v", got)
	}
	if got := index.match("Free (2)"); !slices.Equal(got, []int{2}) {
		t.Errorf("as it is: %v", got)
	}
	if got := index.match("Something Else (2)"); got != nil {
		t.Errorf("no such title: %v", got)
	}
}
