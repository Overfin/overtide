package radarr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// What adding films needs from Radarr: a film's details before it's added,
// adding it (Radarr then searches for it and follows it itself), searching
// for a film already there, and how each film Overtide added stands.

// MovieLookup is a film as Radarr knows it before it's added.
type MovieLookup struct {
	Title string `json:"title"`
	Year  int    `json:"year"`
	// raw is the whole answer: adding the film sends it back.
	raw map[string]any
}

func (client *Client) LookupMovie(tmdbID int) (MovieLookup, error) {
	var raw map[string]any
	if err := client.Get(fmt.Sprintf("/api/v3/movie/lookup/tmdb?tmdbId=%d", tmdbID), &raw); err != nil {
		return MovieLookup{}, err
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return MovieLookup{}, err
	}
	var lookup MovieLookup
	if err := json.Unmarshal(encoded, &lookup); err != nil {
		return MovieLookup{}, err
	}
	lookup.raw = raw
	return lookup, nil
}

// AddMovie adds the film, monitored and tagged, to the root folder with the
// quality profile, and has Radarr search for it at once. From then on it's
// Radarr's: it grabs a release when one is out, imports it, upgrades it. It
// returns the film's ID in Radarr.
func (client *Client) AddMovie(lookup MovieLookup, rootFolder string, qualityProfileID int, tagID int) (int, error) {
	body := map[string]any{}
	for key, value := range lookup.raw {
		body[key] = value
	}
	body["rootFolderPath"] = rootFolder
	body["qualityProfileId"] = qualityProfileID
	body["monitored"] = true
	body["minimumAvailability"] = "released"
	body["tags"] = []int{tagID}
	body["addOptions"] = map[string]any{"searchForMovie": true, "monitor": "movieOnly"}
	var added struct {
		ID int `json:"id"`
	}
	return added.ID, client.Send(http.MethodPost, "/api/v3/movie", body, &added)
}

// WantMovie has a film already in Radarr monitored, and searched for.
func (client *Client) WantMovie(movieID int) error {
	if err := client.SetMonitored(movieID, true); err != nil {
		return err
	}
	_, err := client.Command(map[string]any{"name": "MoviesSearch", "movieIds": []int{movieID}})
	return err
}

// Movie is how a film in Radarr stands, for adding.
type Movie struct {
	ID     int    `json:"id"`
	TMDBID int    `json:"tmdbId"`
	Title  string `json:"title"`
	// HasFile: it has its file. IsAvailable: it's out (at its minimum
	// availability), so Radarr may grab it.
	HasFile     bool       `json:"hasFile"`
	IsAvailable bool       `json:"isAvailable"`
	Monitored   bool       `json:"monitored"`
	Tags        []int      `json:"tags"`
	Digital     *time.Time `json:"digitalRelease"`
	Physical    *time.Time `json:"physicalRelease"`
}

// Release is when the film comes out at home, the earlier of its digital
// and disc releases; zero when Radarr doesn't know.
func (movie Movie) Release() time.Time {
	var at time.Time
	for _, date := range []*time.Time{movie.Digital, movie.Physical} {
		if date != nil && (at.IsZero() || date.Before(at)) {
			at = *date
		}
	}
	return at
}

// Movies are every film in Radarr, as adding needs them.
func (client *Client) Movies() ([]Movie, error) {
	var movies []Movie
	return movies, client.Get("/api/v3/movie", &movies)
}

// MovieByTMDB is the film with that TMDB ID in Radarr, false when Radarr
// has none.
func (client *Client) MovieByTMDB(tmdbID int) (Movie, bool, error) {
	var movies []Movie
	if err := client.Get(fmt.Sprintf("/api/v3/movie?tmdbId=%d", tmdbID), &movies); err != nil {
		return Movie{}, false, err
	}
	for _, movie := range movies {
		if movie.TMDBID == tmdbID {
			return movie, true, nil
		}
	}
	return Movie{}, false, nil
}

// QueueItem is a download in Radarr's queue.
type QueueItem struct {
	// ID is the queue item's; DownloadID, its download's (the torrent's
	// hash).
	ID         int    `json:"id"`
	DownloadID string `json:"downloadId"`
	MovieID    int    `json:"movieId"`
	Title      string `json:"title"`
	// Status is the download's (queued, downloading, completed, failed…);
	// TrackedDownloadState is Radarr's import of it.
	Status               string `json:"status"`
	TrackedDownloadState string `json:"trackedDownloadState"`
	// Size and SizeLeft are in bytes; EstimatedCompletion is when the
	// download client thinks it's done, nil when it doesn't say.
	Size                float64    `json:"size"`
	SizeLeft            float64    `json:"sizeleft"`
	EstimatedCompletion *time.Time `json:"estimatedCompletionTime"`
}

// FullQueue returns every download in Radarr's queue.
func (client *Client) FullQueue() ([]QueueItem, error) {
	var items []QueueItem
	return items, client.Get("/api/v3/queue/details", &items)
}

// OneMovie is a film as Radarr has it.
func (client *Client) OneMovie(movieID int) (Movie, error) {
	var movie Movie
	return movie, client.Get(fmt.Sprintf("/api/v3/movie/%d", movieID), &movie)
}
