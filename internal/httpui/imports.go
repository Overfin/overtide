package httpui

import (
	"errors"
	"net/http"

	"github.com/overfin/overtide/internal/blocked"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/tasks"
)

// importsTaskID is the blocked imports' task, as main registers it.
const importsTaskID = "imports"

// SetImports gives the pages the settling of blocked imports. Without it,
// its routes answer 503.
func (server *Server) SetImports(settler *blocked.Service) {
	server.settler = settler
}

func (server *Server) importsReady(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if server.settler == nil || server.inv == nil {
			fail(w, http.StatusServiceUnavailable, "Blocked imports are unavailable.")
			return
		}
		handler(w, r)
	}
}

// importsList answers GET /api/imports: the mode, the downloads waiting
// and the last run.
func (server *Server) importsList(w http.ResponseWriter, _ *http.Request) {
	mode := server.inv.Config().Imports.Mode
	if mode == "" {
		mode = config.AddingOff
	}
	writeJSON(w, http.StatusOK, struct {
		Mode string `json:"mode"`
		blocked.State
	}{mode, server.settler.Waiting()})
}

// importOptions answers GET /api/imports/{service}/{download}: what the
// operator chooses from.
func (server *Server) importOptions(w http.ResponseWriter, r *http.Request) {
	options, err := server.settler.Options(r.Context(), r.PathValue("service"), r.PathValue("download"))
	switch {
	case errors.Is(err, blocked.ErrUnknown):
		fail(w, http.StatusNotFound, err.Error())
	case err != nil:
		fail(w, http.StatusBadGateway, err.Error())
	default:
		writeJSON(w, http.StatusOK, options)
	}
}

// importChoose answers POST /api/imports/{service}/{download}: files given
// episodes (or the film), or the download ignored; done at the next run,
// asked now.
func (server *Server) importChoose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Files  map[string][]int `json:"files"`
		Ignore bool             `json:"ignore"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(in.Files) == 0 && !in.Ignore {
		fail(w, http.StatusBadRequest, "Say which episodes the files are, or ignore the download.")
		return
	}
	err := server.settler.Choose(blocked.Choice{ServiceID: r.PathValue("service"), DownloadID: r.PathValue("download"), Files: in.Files, Ignore: in.Ignore})
	switch {
	case errors.Is(err, blocked.ErrUnknown):
		fail(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if server.tasks != nil {
		_, _ = server.tasks.Submit(tasks.Request{TaskID: importsTaskID, Kind: tasks.TriggerManual, Priority: tasks.PriorityManual, Cause: "Asked on the Adding page"})
	}
	server.publishUIChange("imports")
	done(w)
}

// importsModeSave answers PUT /api/settings/imports.
func (server *Server) importsModeSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := server.inv.SetImportsMode(in.Mode); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Mode != config.AddingOff && server.tasks != nil {
		_, _ = server.tasks.Submit(tasks.Request{TaskID: importsTaskID, Kind: tasks.TriggerManual, Priority: tasks.PriorityManual, Cause: "Settings saved"})
	}
	server.publishUIChange("settings")
	done(w)
}
