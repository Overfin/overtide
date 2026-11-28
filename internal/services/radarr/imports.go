package radarr

import (
	"encoding/json"
	"net/http"
	"net/url"
)

// What settling a blocked download needs from Radarr: its queue, a
// download's files as manual import sees them, and importing one to its
// film.

// ImportItem is a file of a download, as Radarr's manual import sees it.
type ImportItem struct {
	Path         string            `json:"path"`
	FolderName   string            `json:"folderName"`
	Size         int64             `json:"size"`
	Quality      json.RawMessage   `json:"quality"`
	Languages    json.RawMessage   `json:"languages"`
	ReleaseGroup string            `json:"releaseGroup"`
	IndexerFlags int               `json:"indexerFlags"`
	DownloadID   string            `json:"downloadId"`
	Rejections   []ImportRejection `json:"rejections"`
}

// ImportRejection is why Radarr's own import would refuse a file.
type ImportRejection struct {
	Reason string `json:"reason"`
}

// DownloadFiles returns a finished download's files.
func (client *Client) DownloadFiles(downloadID string) ([]ImportItem, error) {
	query := url.Values{"downloadId": {downloadID}, "filterExistingFiles": {"false"}}
	var items []ImportItem
	return items, client.Patient().Get("/api/v3/manualimport?"+query.Encode(), &items)
}

// Import imports the file to the film, as Radarr's manual import does;
// "auto" lets Radarr move or copy (hardlink) by whether the download still
// seeds. It returns the command's ID.
func (client *Client) Import(movieID int, item ImportItem) (int, error) {
	file := map[string]any{"path": item.Path, "folderName": item.FolderName, "movieId": movieID, "quality": item.Quality,
		"languages": item.Languages, "releaseGroup": item.ReleaseGroup, "indexerFlags": item.IndexerFlags, "downloadId": item.DownloadID}
	var command struct {
		ID int `json:"id"`
	}
	return command.ID, client.Send(http.MethodPost, "/api/v3/command", map[string]any{"name": "ManualImport", "files": []any{file}, "importMode": "auto"}, &command)
}

// QueueRecord is one of Radarr's queue records: one per download.
type QueueRecord struct {
	ID         int    `json:"id"`
	DownloadID string `json:"downloadId"`
	MovieID    int    `json:"movieId"`
	Title      string `json:"title"`
	// TrackedDownloadState is Radarr's import of it: importBlocked when
	// Radarr won't import it by itself.
	TrackedDownloadState string `json:"trackedDownloadState"`
}

// Queue returns Radarr's queue.
func (client *Client) Queue() ([]QueueRecord, error) {
	var page struct {
		Records []QueueRecord `json:"records"`
	}
	return page.Records, client.Get("/api/v3/queue?pageSize=5000", &page)
}

// Forget takes queue records out of Radarr's queue: the download stays in
// the client, nothing is blocklisted or searched again.
func (client *Client) Forget(ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	return client.Send(http.MethodDelete, "/api/v3/queue/bulk?removeFromClient=false&blocklist=false&skipRedownload=true", map[string]any{"ids": ids}, nil)
}
