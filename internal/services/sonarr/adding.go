package sonarr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/overfin/overtide/internal/services/arr"
)

// What adding series needs from Sonarr: a series' details before it's
// added, adding it whole (Sonarr then searches for it and follows it
// itself), searching for seasons of a series already there, how each
// series Overtide added stands, and removing one that never completed.

// updateSeries reads the series whole, lets change edit it, and saves it
// unless change says there's nothing to save.
func (client *Client) updateSeries(id int, change func(series map[string]any) bool) error {
	var series map[string]any
	if err := client.Get(fmt.Sprintf("/api/v3/series/%d", id), &series); err != nil {
		return err
	}
	if !change(series) {
		return nil
	}
	return client.Send(http.MethodPut, fmt.Sprintf("/api/v3/series/%d", id), series, nil)
}

// SeriesLookup is a series as Sonarr knows it before it's added.
type SeriesLookup struct {
	Title string `json:"title"`
	Year  int    `json:"year"`
	// raw is the whole answer: adding the series sends it back.
	raw map[string]any
}

func (client *Client) LookupSeries(tvdbID int) (SeriesLookup, error) {
	var raws []map[string]any
	if err := client.Get(fmt.Sprintf("/api/v3/series/lookup?term=tvdb:%d", tvdbID), &raws); err != nil {
		return SeriesLookup{}, err
	}
	if len(raws) == 0 {
		return SeriesLookup{}, &arr.StatusError{App: "Sonarr", Code: http.StatusNotFound, Detail: fmt.Sprintf("no series with TVDB ID %d", tvdbID)}
	}
	encoded, err := json.Marshal(raws[0])
	if err != nil {
		return SeriesLookup{}, err
	}
	var lookup SeriesLookup
	if err := json.Unmarshal(encoded, &lookup); err != nil {
		return SeriesLookup{}, err
	}
	lookup.raw = raws[0]
	return lookup, nil
}

// AddSeries adds the series whole, tagged, in season folders, to the root
// folder with the quality profile: every season monitored (specials
// aside), seasons to come too, and Sonarr searches for what's missing at
// once. From then on it's Sonarr's: it grabs, imports, upgrades, and
// follows new episodes. It returns the series' ID in Sonarr.
func (client *Client) AddSeries(lookup SeriesLookup, rootFolder string, qualityProfileID int, tagID int) (int, error) {
	body := map[string]any{}
	for key, value := range lookup.raw {
		body[key] = value
	}
	body["rootFolderPath"] = rootFolder
	body["qualityProfileId"] = qualityProfileID
	body["monitored"] = true
	body["monitorNewItems"] = "all"
	body["seasonFolder"] = true
	body["seriesType"] = "standard"
	body["tags"] = []int{tagID}
	body["addOptions"] = map[string]any{"monitor": "all", "searchForMissingEpisodes": true, "searchForCutoffUnmetEpisodes": false}
	var added struct {
		ID int `json:"id"`
	}
	return added.ID, client.Send(http.MethodPost, "/api/v3/series", body, &added)
}

// WantSeasons has seasons of a series already in Sonarr monitored, and
// searched for (Sonarr carries a season's monitoring to its episodes).
func (client *Client) WantSeasons(seriesID int, seasons []int) error {
	wanted := map[int]bool{}
	for _, n := range seasons {
		wanted[n] = true
	}
	err := client.updateSeries(seriesID, func(series map[string]any) bool {
		list, _ := series["seasons"].([]any)
		for _, raw := range list {
			season, _ := raw.(map[string]any)
			if number, ok := season["seasonNumber"].(float64); ok && wanted[int(number)] {
				season["monitored"] = true
			}
		}
		series["monitored"] = true
		return true
	})
	if err != nil {
		return err
	}
	for _, n := range seasons {
		if _, err := client.Command(map[string]any{"name": "SeasonSearch", "seriesId": seriesID, "seasonNumber": n}); err != nil {
			return err
		}
	}
	return nil
}

// Series is how a series in Sonarr stands, for adding.
type Series struct {
	ID     int    `json:"id"`
	TVDBID int    `json:"tvdbId"`
	Status string `json:"status"`
	Tags   []int  `json:"tags"`
	// Seasons, each with what it has and what it lacks.
	Seasons []SeasonStats `json:"seasons"`
}

// SeasonStats is a season of a series in Sonarr: Files, the episodes that
// have a file; Wanted, the monitored episodes aired (or with a file).
type SeasonStats struct {
	Number     int  `json:"seasonNumber"`
	Monitored  bool `json:"monitored"`
	Statistics struct {
		Files  int `json:"episodeFileCount"`
		Wanted int `json:"episodeCount"`
		// NextAiring is the season's next episode, when one is known.
		NextAiring *time.Time `json:"nextAiring"`
	} `json:"statistics"`
}

// AllSeries are every series in Sonarr, as adding needs them.
func (client *Client) AllSeries() ([]Series, error) {
	var series []Series
	return series, client.Get("/api/v3/series", &series)
}

// SeriesByTVDB is the series with that TVDB ID in Sonarr, false when
// Sonarr has none.
func (client *Client) SeriesByTVDB(tvdbID int) (Series, bool, error) {
	var all []Series
	if err := client.Get(fmt.Sprintf("/api/v3/series?tvdbId=%d", tvdbID), &all); err != nil {
		return Series{}, false, err
	}
	for _, series := range all {
		if series.TVDBID == tvdbID {
			return series, true, nil
		}
	}
	return Series{}, false, nil
}

// DeleteSeries takes a series out of Sonarr with its files, without adding
// it to the import list exclusions.
func (client *Client) DeleteSeries(seriesID int) error {
	query := url.Values{"deleteFiles": {"true"}, "addImportListExclusion": {"false"}}
	return client.Send(http.MethodDelete, fmt.Sprintf("/api/v3/series/%d?%s", seriesID, query.Encode()), nil, nil)
}

// QueueItem is a download in Sonarr's queue, one per episode.
type QueueItem struct {
	ID         int    `json:"id"`
	DownloadID string `json:"downloadId"`
	SeriesID   int    `json:"seriesId"`
	EpisodeID  int    `json:"episodeId"`
	Title      string `json:"title"`
	// Status is the download's (queued, downloading, completed, failed…);
	// TrackedDownloadState is Sonarr's import of it.
	Status               string `json:"status"`
	TrackedDownloadState string `json:"trackedDownloadState"`
	// Size and SizeLeft are in bytes.
	Size     float64 `json:"size"`
	SizeLeft float64 `json:"sizeleft"`
}

// FullQueue returns every download in Sonarr's queue, one item per
// episode.
func (client *Client) FullQueue() ([]QueueItem, error) {
	var items []QueueItem
	return items, client.Get("/api/v3/queue/details", &items)
}
