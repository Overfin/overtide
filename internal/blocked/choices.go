package blocked

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sort"
	"time"

	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/services/overfin"
	"github.com/overfin/overtide/internal/videolength"
)

// ErrUnknown: the download isn't among those waiting.
var ErrUnknown = errors.New("that download isn't waiting")

func (service *Service) readChoices() map[string]*Choice {
	out := map[string]*Choice{}
	raw, err := service.inv.Store().Meta(choicesKey)
	if err != nil || raw == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		log.Printf("[imports] the choices are unreadable: %v", err)
	}
	return out
}

func (service *Service) writeChoices(choices map[string]*Choice) error {
	encoded, err := json.Marshal(choices)
	if err != nil {
		return err
	}
	return service.inv.Store().SetMeta(choicesKey, string(encoded))
}

// takeChoices is what the operator said, for this run.
func (service *Service) takeChoices() map[string]*Choice {
	service.choiceMu.Lock()
	defer service.choiceMu.Unlock()
	return service.readChoices()
}

// keepChoices drops the choices of downloads no longer looked at (settled,
// ignored, gone); the others stay, as files said are imported only once
// their episodes lack files.
func (service *Service) keepChoices(_ map[string]*Choice, state map[string]*Download) {
	service.choiceMu.Lock()
	defer service.choiceMu.Unlock()
	choices := service.readChoices()
	for key := range choices {
		if state[key] == nil {
			delete(choices, key)
		}
	}
	if err := service.writeChoices(choices); err != nil {
		log.Printf("[imports] keeping the choices: %v", err)
	}
}

// Choose records what the operator said of a waiting download, for the
// next run: files given episodes (or the film), added to what was said; or
// Ignore.
func (service *Service) Choose(choice Choice) error {
	key := choice.ServiceID + "/" + choice.DownloadID
	if service.load()[key] == nil {
		return ErrUnknown
	}
	service.choiceMu.Lock()
	defer service.choiceMu.Unlock()
	choices := service.readChoices()
	old := choices[key]
	if old == nil {
		old = &Choice{ServiceID: choice.ServiceID, DownloadID: choice.DownloadID, Files: map[string][]int{}}
	}
	if old.Files == nil {
		old.Files = map[string][]int{}
	}
	for path, ids := range choice.Files {
		old.Files[path] = ids
	}
	old.Ignore = old.Ignore || choice.Ignore
	choices[key] = old
	return service.writeChoices(choices)
}

// Waiting is a download with files waiting, for the Adding page.
type Waiting struct {
	ServiceID  string          `json:"serviceId"`
	DownloadID string          `json:"downloadId"`
	Kind       model.MediaType `json:"kind"`
	Name       string          `json:"name"`
	Release    string          `json:"release"`
	FirstSeen  time.Time       `json:"firstSeen"`
	Files      []WaitingFile   `json:"files"`
	// WouldImport: in dry run, what would be imported.
	WouldImport []string `json:"wouldImport,omitempty"`
	NotInClient bool     `json:"notInClient,omitempty"`
	// Chosen: the operator said something already; the next run does it.
	Chosen bool `json:"chosen,omitempty"`
}

// State is the page's part: the downloads waiting, the latest first, and
// the last run.
type State struct {
	Downloads []Waiting `json:"downloads"`
	LastRun   time.Time `json:"lastRun,omitzero"`
	LastError string    `json:"lastError,omitempty"`
	Imported  int       `json:"imported"`
}

// Waiting lists the downloads that wait for something (files nothing
// settles, a download the client lost), and in dry run what would be
// imported.
func (service *Service) Waiting() State {
	state := service.load()
	choices := service.takeChoices()
	out := State{Downloads: []Waiting{}}
	for key, d := range state {
		if len(d.Waiting) == 0 && !d.NotInClient && len(d.WouldImport) == 0 {
			continue
		}
		files := d.Waiting
		if files == nil {
			files = []WaitingFile{}
		}
		out.Downloads = append(out.Downloads, Waiting{ServiceID: d.ServiceID, DownloadID: d.DownloadID, Kind: d.Kind, Name: d.Name, Release: d.Release,
			FirstSeen: d.FirstSeen, Files: files, WouldImport: d.WouldImport, NotInClient: d.NotInClient, Chosen: choices[key] != nil})
	}
	sort.Slice(out.Downloads, func(i, j int) bool {
		if !out.Downloads[i].FirstSeen.Equal(out.Downloads[j].FirstSeen) {
			return out.Downloads[i].FirstSeen.After(out.Downloads[j].FirstSeen)
		}
		return out.Downloads[i].DownloadID < out.Downloads[j].DownloadID
	})
	service.lastMu.Lock()
	out.LastRun, out.LastError, out.Imported = service.lastRun, service.lastErr, service.imported
	service.lastMu.Unlock()
	return out
}

// ImportChoices is what the operator chooses from for a download: the
// series' episodes (for a film, the film alone), what Sonarr makes of each
// file, and what helps tell the files apart.
type ImportChoices struct {
	Episodes []EpisodeOption      `json:"episodes"`
	Guesses  map[string][]int     `json:"guesses"`
	Files    map[string]FileFacts `json:"files"`
}

// Options gives what the operator chooses from for a waiting download.
func (service *Service) Options(ctx context.Context, serviceID, downloadID string) (*ImportChoices, error) {
	d := service.load()[serviceID+"/"+downloadID]
	if d == nil {
		return nil, ErrUnknown
	}
	out := &ImportChoices{Episodes: []EpisodeOption{}, Guesses: map[string][]int{}, Files: map[string]FileFacts{}}
	facts := func(path string, meanings []Meaning) {
		f := FileFacts{Meanings: meanings}
		if length, err := videolength.Of(path); err == nil {
			f.Seconds = int(length.Seconds())
		}
		out.Files[path] = f
	}
	if d.Kind == model.Movie {
		out.Episodes = append(out.Episodes, EpisodeOption{ID: d.ArrID, Title: d.Name})
		for _, file := range d.Waiting {
			facts(file.Path, []Meaning{})
		}
		return out, nil
	}
	client, err := service.inv.SonarrClient(serviceID)
	if err != nil {
		return nil, err
	}
	client = client.WithContext(ctx)
	episodes, err := client.Episodes(d.ArrID)
	if err != nil {
		return nil, err
	}
	var orders *overfin.EpisodeOrders
	if series, err := client.OneSeries(d.ArrID); err == nil && series.TMDBID != 0 {
		orders = service.episodeOrders(ctx, service.inv.Config(), series.TMDBID)
	}
	tmdbOf := tmdbEpisodes(episodes, orders, service.now())
	for _, e := range episodes {
		option := EpisodeOption{ID: e.ID, Season: e.SeasonNumber, Episode: e.EpisodeNumber, Title: e.Title, AirDate: e.AirDate}
		if t, ok := tmdbOf[e.ID]; ok {
			option.Translated, option.Runtime = t.Translated, t.Runtime
		}
		out.Episodes = append(out.Episodes, option)
	}
	slices.SortFunc(out.Episodes, func(a, b EpisodeOption) int {
		if a.Season != b.Season {
			return a.Season - b.Season
		}
		return a.Episode - b.Episode
	})
	files, err := client.DownloadFiles(downloadID)
	if err != nil {
		return out, nil // the episodes are still worth choosing from
	}
	waiting := map[string]bool{}
	for _, f := range d.Waiting {
		waiting[f.Path] = true
	}
	for _, file := range files {
		if !waiting[file.Path] {
			continue
		}
		for _, e := range file.Episodes {
			out.Guesses[file.Path] = append(out.Guesses[file.Path], e.ID)
		}
		facts(file.Path, meanings(file.Path, episodes, tmdbOf, orders))
	}
	return out, nil
}
