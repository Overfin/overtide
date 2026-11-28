package sonarr

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/overfin/overtide/internal/services/arr"
)

// What settling a blocked download needs from Sonarr: its files as manual
// import sees them, importing some of them to the episodes said, and the
// series they're for.

// ImportItem is a file of a download, as Sonarr's manual import sees it.
type ImportItem struct {
	Path         string `json:"path"`
	FolderName   string `json:"folderName"`
	SeasonNumber *int   `json:"seasonNumber"`
	// Episodes are what Sonarr made of the file's name: a guess.
	Episodes []ImportEpisode `json:"episodes"`
	// Rejections are why Sonarr's own import would refuse it.
	Rejections   []ImportRejection `json:"rejections"`
	ReleaseGroup string            `json:"releaseGroup"`
	Quality      json.RawMessage   `json:"quality"`
	Languages    json.RawMessage   `json:"languages"`
	IndexerFlags int               `json:"indexerFlags"`
	ReleaseType  json.RawMessage   `json:"releaseType"`
	DownloadID   string            `json:"downloadId"`
	// ByAbsolute: Overtide placed it by its absolute number.
	ByAbsolute bool `json:"-"`
}

// ImportEpisode is an episode Sonarr's manual import has a file on.
type ImportEpisode struct {
	ID int `json:"id"`
}

// ImportRejection is why Sonarr's own import would refuse a file.
type ImportRejection struct {
	Reason string `json:"reason"`
}

// DownloadFiles returns a finished download's files. With a series ID,
// Sonarr would list the series' folder instead, so none is given. Sonarr has
// no list for a download still going: it errors, or answers none.
func (client *Client) DownloadFiles(downloadID string) ([]ImportItem, error) {
	query := url.Values{"downloadId": {downloadID}, "filterExistingFiles": {"false"}}
	var items []ImportItem
	return items, client.Patient().Get("/api/v3/manualimport?"+query.Encode(), &items)
}

// StillGoing reports whether an error from DownloadFiles is Sonarr's answer
// about a download with no list yet, rather than Sonarr not answering.
func StillGoing(err error) bool {
	var status *arr.StatusError
	return errors.As(err, &status)
}

// Import imports the files as Sonarr's manual import does, each to the
// episodes given, replacing their files; "auto" lets Sonarr move or copy
// (hardlink) by whether the download still seeds. It returns the command's
// ID.
func (client *Client) Import(seriesID int, items []ImportItem) (int, error) {
	return client.ImportAs(seriesID, items, "auto")
}

// ImportAs is Import with Sonarr's import mode: "copy" leaves the file
// where it is (a hardlink, with Sonarr's hardlinks on).
func (client *Client) ImportAs(seriesID int, items []ImportItem, mode string) (int, error) {
	files := make([]map[string]any, 0, len(items))
	for _, item := range items {
		ids := make([]int, 0, len(item.Episodes))
		for _, e := range item.Episodes {
			ids = append(ids, e.ID)
		}
		files = append(files, map[string]any{"path": item.Path, "folderName": item.FolderName, "seriesId": seriesID, "episodeIds": ids,
			"quality": item.Quality, "languages": item.Languages, "releaseGroup": item.ReleaseGroup, "indexerFlags": item.IndexerFlags,
			"releaseType": item.ReleaseType, "downloadId": item.DownloadID})
	}
	var command struct {
		ID int `json:"id"`
	}
	return command.ID, client.Send(http.MethodPost, "/api/v3/command", map[string]any{"name": "ManualImport", "files": files, "importMode": mode}, &command)
}

// OneSeries is a series as Sonarr has it.
func (client *Client) OneSeries(seriesID int) (Title, error) {
	var series Title
	return series, client.Get(fmt.Sprintf("/api/v3/series/%d", seriesID), &series)
}

// Queue returns Sonarr's queue, a record per episode, with what blocks each.
func (client *Client) Queue() ([]QueueRecord, error) {
	var page struct {
		Records []QueueRecord `json:"records"`
	}
	return page.Records, client.Get("/api/v3/queue?pageSize=5000", &page)
}

// QueueRecord is one of Sonarr's queue records: one per episode of a
// download.
type QueueRecord struct {
	ID         int    `json:"id"`
	DownloadID string `json:"downloadId"`
	SeriesID   int    `json:"seriesId"`
	EpisodeID  int    `json:"episodeId"`
	Title      string `json:"title"`
	// TrackedDownloadState is Sonarr's import of it: importBlocked when
	// Sonarr won't import it by itself.
	TrackedDownloadState string `json:"trackedDownloadState"`
	StatusMessages       []struct {
		Title    string   `json:"title"`
		Messages []string `json:"messages"`
	} `json:"statusMessages"`
}

// Forget takes queue records out of Sonarr's queue: the download stays in
// the client, nothing is blocklisted or searched again.
func (client *Client) Forget(ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	return client.Send(http.MethodDelete, "/api/v3/queue/bulk?removeFromClient=false&blocklist=false&skipRedownload=true", map[string]any{"ids": ids}, nil)
}

// FolderItems returns the files in a folder as Sonarr's manual import reads
// them, imported already or not. Sonarr pins each to a series by its name;
// the caller keeps only the files it means.
func (client *Client) FolderItems(folder string) ([]ImportItem, error) {
	query := url.Values{"folder": {folder}, "filterExistingFiles": {"false"}}
	var items []ImportItem
	return items, client.Patient().Get("/api/v3/manualimport?"+query.Encode(), &items)
}

// MissingEpisodes are the monitored episodes aired without a file, as
// Sonarr's Wanted list has them, page after page.
func (client *Client) MissingEpisodes() ([]Episode, error) {
	var out []Episode
	for page := 1; page <= 100; page++ {
		var answer struct {
			TotalRecords int       `json:"totalRecords"`
			Records      []Episode `json:"records"`
		}
		query := url.Values{"page": {fmt.Sprint(page)}, "pageSize": {"1000"}, "monitored": {"true"}}
		if err := client.Get("/api/v3/wanted/missing?"+query.Encode(), &answer); err != nil {
			return nil, err
		}
		out = append(out, answer.Records...)
		if len(answer.Records) == 0 || len(out) >= answer.TotalRecords {
			break
		}
	}
	return out, nil
}
