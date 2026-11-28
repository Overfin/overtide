package sonarr

import (
	"fmt"
	"net/http"
	"time"
)

// Title is a series: its folder and size, its tags, whether Sonarr looks
// for it, and when it was added.
type Title struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Year   int    `json:"year"`
	Path   string `json:"path"`
	TVDBID int    `json:"tvdbId"`
	// TMDBID is Sonarr's own TMDB ID for the series (Sonarr 4); Overfin
	// knows some series by it alone.
	TMDBID     int    `json:"tmdbId"`
	IMDBID     string `json:"imdbId"`
	Statistics struct {
		SizeOnDisk int64 `json:"sizeOnDisk"`
	} `json:"statistics"`
	// SeriesType is standard, daily or anime.
	SeriesType string    `json:"seriesType"`
	Tags       []int     `json:"tags"`
	Monitored  bool      `json:"monitored"`
	Added      time.Time `json:"added"`
	// MonitorNewItems is "all" when Sonarr monitors new seasons itself.
	MonitorNewItems string `json:"monitorNewItems"`
	Seasons         []struct {
		SeasonNumber int  `json:"seasonNumber"`
		Monitored    bool `json:"monitored"`
		Statistics   struct {
			EpisodeFileCount  int `json:"episodeFileCount"`
			TotalEpisodeCount int `json:"totalEpisodeCount"`
		} `json:"statistics"`
	} `json:"seasons"`
}

// Titles returns every series in Sonarr.
func (client *Client) Titles() ([]Title, error) {
	var titles []Title
	return titles, client.Get("/api/v3/series", &titles)
}

// EditTags adds the tag to the series, or takes it off them, in one call.
func (client *Client) EditTags(ids []int, tagID int, add bool) error {
	if len(ids) == 0 {
		return nil
	}
	apply := "remove"
	if add {
		apply = "add"
	}
	return client.Send(http.MethodPut, "/api/v3/series/editor", map[string]any{"seriesIds": ids, "tags": []int{tagID}, "applyTags": apply}, nil)
}

// Episode is one episode: whether it has its file, whether Sonarr looks
// for it, and when it airs.
type Episode struct {
	ID            int `json:"id"`
	SeriesID      int `json:"seriesId"`
	SeasonNumber  int `json:"seasonNumber"`
	EpisodeNumber int `json:"episodeNumber"`
	// AbsoluteNumber is its number through the whole series, for anime.
	AbsoluteNumber int       `json:"absoluteEpisodeNumber"`
	Title          string    `json:"title"`
	HasFile        bool      `json:"hasFile"`
	EpisodeFileID  int       `json:"episodeFileId"`
	Monitored      bool      `json:"monitored"`
	AirDateUTC     time.Time `json:"airDateUtc"`
	// AirDate is the day it aired where it aired (YYYY-MM-DD), as TMDB
	// gives it.
	AirDate string `json:"airDate"`
}

// Episodes returns a series' episodes.
func (client *Client) Episodes(seriesID int) ([]Episode, error) {
	var episodes []Episode
	return episodes, client.Get(fmt.Sprintf("/api/v3/episode?seriesId=%d", seriesID), &episodes)
}

// MultiEpisodeStyle is how Sonarr names a file holding several episodes:
// 0 extend (S01E01-02), 1 duplicate (S01E01.S01E02), 2 repeat (S01E01E02),
// 3 scene (S01E01-E02), 4 range (S01E01-02), 5 prefixed range (S01E01-E02).
func (client *Client) MultiEpisodeStyle() (int, error) {
	var naming struct {
		MultiEpisodeStyle int `json:"multiEpisodeStyle"`
	}
	return naming.MultiEpisodeStyle, client.Get("/api/v3/config/naming", &naming)
}

// ReadableMultiEpisode reports whether a style names a file of several
// episodes so that Jellyfin reads them all: each number after an "E".
func ReadableMultiEpisode(style int) bool {
	return style == 2 || style == 3 || style == 5
}
