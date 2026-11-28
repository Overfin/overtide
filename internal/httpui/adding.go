package httpui

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/overfin/overtide/internal/adding"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/tasks"
)

// Adding's task, as main registers it.
const addingTaskID = "adding"

// SetAdding gives the pages adding. Without it, adding's routes answer 503.
func (server *Server) SetAdding(adder *adding.Service) {
	server.adder = adder
}

// addingReady wraps an adding route: without adding, it answers 503.
func (server *Server) addingReady(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if server.adder == nil || server.inv == nil {
			fail(w, http.StatusServiceUnavailable, "Adding is unavailable.")
			return
		}
		handler(w, r)
	}
}

// addingTasks is where adding's task stands.
func (server *Server) addingTasks() []tasks.Status {
	if server.tasks == nil {
		return nil
	}
	return slices.DeleteFunc(server.tasks.Snapshot(), func(status tasks.Status) bool { return status.ID != addingTaskID })
}

// addingPageData is the Adding page: the mode, the last run's view, when
// the next run goes, and each root folder's day.
type addingPageData struct {
	Mode string `json:"mode"`
	adding.View
	Running bool         `json:"running"`
	NextRun time.Time    `json:"nextRun,omitzero"`
	Days    []addingDays `json:"days"`
}

type addingDays struct {
	Root         string `json:"root"`
	Titles       int    `json:"titles"`
	TitlesPerDay int    `json:"titlesPerDay"`
	Shared       bool   `json:"shared"`
}

// addingPage answers GET /api/adding.
func (server *Server) addingPage(w http.ResponseWriter, _ *http.Request) {
	view, err := server.adder.View()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	data := addingPageData{Mode: server.inv.Config().Adding.Mode, View: view, Days: []addingDays{}}
	if data.Mode == "" {
		data.Mode = config.AddingOff
	}
	for _, status := range server.addingTasks() {
		data.Running, data.NextRun = status.Running, status.NextRun
	}
	for _, day := range server.adder.Days() {
		data.Days = append(data.Days, addingDays{Root: day.Root, Titles: day.Titles, TitlesPerDay: day.TitlesPerDay, Shared: day.SharedTitles})
	}
	writeJSON(w, http.StatusOK, data)
}

// addingRun answers POST /api/adding/run: a run as soon as it can.
func (server *Server) addingRun(w http.ResponseWriter, _ *http.Request) {
	if server.tasks == nil {
		fail(w, http.StatusServiceUnavailable, "the scheduler is unavailable")
		return
	}
	// Accepted manual triggers are durable (Scheduler-Spec 3.2): a restart
	// doesn't lose what was asked.
	if _, err := server.tasks.Submit(tasks.Request{TaskID: addingTaskID, Kind: tasks.TriggerManual, Priority: tasks.PriorityManual, Durable: true, Cause: "Asked on the Adding page"}); err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	done(w)
}

// addingSkip answers POST /api/adding/skip and /api/adding/unskip: a title
// still to come (its id, as the page has it) skipped, or its skip undone.
func (server *Server) addingSkip(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	skip := server.adder.Skip
	if strings.HasSuffix(r.URL.Path, "/unskip") {
		skip = server.adder.Unskip
	}
	switch err := skip(in.ID); {
	case errors.Is(err, adding.ErrNotNext), errors.Is(err, adding.ErrNotSkipped):
		fail(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	server.publishUIChange("adding")
	done(w)
}

func addingTypeLabel(kind string) string {
	for _, known := range allServiceTypes {
		if known.Value == kind {
			return known.Label
		}
	}
	return kind
}

// addingSettingsData is the Settings page's adding section: the mode, the
// titles a day, and where titles go.
type addingSettingsData struct {
	Mode         string           `json:"mode"`
	TitlesPerDay int              `json:"titlesPerDay"`
	SeriesAtOnce int              `json:"seriesAtOnce"`
	Destinations []destinationRow `json:"destinations"`
}

// addingSettings answers GET /api/settings/adding.
func (server *Server) addingSettings(w http.ResponseWriter, r *http.Request) {
	cfg := server.inv.Config()
	data := addingSettingsData{Mode: cfg.Adding.Mode, TitlesPerDay: cfg.Adding.PerDay(), SeriesAtOnce: adding.SeriesAtOnce, Destinations: server.destinationRows(r.Context())}
	if data.Mode == "" {
		data.Mode = config.AddingOff
	}
	writeJSON(w, http.StatusOK, data)
}

type addingForm struct {
	Mode         string `json:"mode"`
	TitlesPerDay int    `json:"titlesPerDay"`
}

// addingSettingsSave saves the adding settings (PUT /api/settings/adding).
// Titles a day left out (0) keep what they were.
func (server *Server) addingSettingsSave(w http.ResponseWriter, r *http.Request) {
	var in addingForm
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.TitlesPerDay == 0 {
		in.TitlesPerDay = server.inv.Config().Adding.PerDay()
	}
	if err := server.inv.SetAdding(in.Mode, in.TitlesPerDay); err != nil {
		fail(w, http.StatusBadRequest, fmt.Sprint(err))
		return
	}
	// Switched on, it runs now, not in five minutes.
	if in.Mode != config.AddingOff && server.tasks != nil {
		_, _ = server.tasks.Submit(tasks.Request{TaskID: addingTaskID, Kind: tasks.TriggerManual, Priority: tasks.PriorityManual, Cause: "Adding settings saved"})
	}
	server.publishUIChange("settings")
	done(w)
}
