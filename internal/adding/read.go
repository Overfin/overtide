package adding

import (
	"context"
	"fmt"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/services/arr"
	"github.com/overfin/overtide/internal/services/radarr"
	"github.com/overfin/overtide/internal/services/sonarr"
)

// arrs is what a run read of each Radarr and Sonarr, once: their titles
// and what's in their queues. A service that couldn't be read is missing,
// with its error: its titles are left as they were.
type arrs struct {
	radarrs map[string]*radarrState
	sonarrs map[string]*sonarrState
	errs    map[string]error
}

type radarrState struct {
	client *radarr.Client
	// byID and byTMDB are the films; queued, those with a download in
	// the queue.
	byID   map[int]radarr.Movie
	byTMDB map[int]radarr.Movie
	queued map[int]bool
}

type sonarrState struct {
	client *sonarr.Client
	byID   map[int]sonarr.Series
	byTVDB map[int]sonarr.Series
	queued map[int]bool
	// kept: the series tagged overtide-keep, never removed.
	kept map[int]bool
}

func (a arrs) problems() []error {
	var out []error
	for _, err := range a.errs {
		out = append(out, err)
	}
	return out
}

// read reads every Radarr and Sonarr.
func (service *Service) read(ctx context.Context, cfg config.Config) arrs {
	a := arrs{radarrs: map[string]*radarrState{}, sonarrs: map[string]*sonarrState{}, errs: map[string]error{}}
	for _, svc := range cfg.ServicesOfType("radarr") {
		state, err := readRadarr(ctx, service, svc.ID)
		if err != nil {
			a.errs[svc.ID] = fmt.Errorf("%s: %w", svc.Name, err)
			continue
		}
		a.radarrs[svc.ID] = state
	}
	for _, svc := range cfg.ServicesOfType("sonarr") {
		state, err := readSonarr(ctx, service, svc.ID)
		if err != nil {
			a.errs[svc.ID] = fmt.Errorf("%s: %w", svc.Name, err)
			continue
		}
		a.sonarrs[svc.ID] = state
	}
	return a
}

func readRadarr(ctx context.Context, service *Service, id string) (*radarrState, error) {
	client, err := service.inv.RadarrClient(id)
	if err != nil {
		return nil, err
	}
	client = client.WithContext(ctx)
	movies, err := client.Movies()
	if err != nil {
		return nil, err
	}
	queue, err := client.FullQueue()
	if err != nil {
		return nil, err
	}
	state := &radarrState{client: client, byID: map[int]radarr.Movie{}, byTMDB: map[int]radarr.Movie{}, queued: map[int]bool{}}
	for _, movie := range movies {
		state.byID[movie.ID] = movie
		state.byTMDB[movie.TMDBID] = movie
	}
	for _, item := range queue {
		state.queued[item.MovieID] = true
	}
	return state, nil
}

func readSonarr(ctx context.Context, service *Service, id string) (*sonarrState, error) {
	client, err := service.inv.SonarrClient(id)
	if err != nil {
		return nil, err
	}
	client = client.WithContext(ctx)
	all, err := client.AllSeries()
	if err != nil {
		return nil, err
	}
	queue, err := client.FullQueue()
	if err != nil {
		return nil, err
	}
	labels, err := client.TagLabels()
	if err != nil {
		return nil, err
	}
	state := &sonarrState{client: client, byID: map[int]sonarr.Series{}, byTVDB: map[int]sonarr.Series{}, queued: map[int]bool{}, kept: map[int]bool{}}
	for _, series := range all {
		state.byID[series.ID] = series
		state.byTVDB[series.TVDBID] = series
		state.kept[series.ID] = model.HasTag(arr.Labels(series.Tags, labels), model.TagKeep)
	}
	for _, item := range queue {
		state.queued[item.SeriesID] = true
	}
	return state, nil
}
