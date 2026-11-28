package config

import (
	"fmt"
	"slices"
)

// AddingConfig is how Overtide brings titles in.
type AddingConfig struct {
	// Mode is AddingOff (also what empty means), AddingDryRun or AddingOn.
	Mode string `json:"mode"`
	// TitlesPerDay is what was set server-wide before each root folder had
	// its own (FolderSettings): the default of a root folder without its
	// own. 0 means DefaultTitlesPerDay.
	TitlesPerDay int `json:"titles_per_day,omitempty"`
	// Destinations say where titles go, in order (see DestinationFor).
	Destinations []Destination `json:"destinations,omitempty"`
}

// Destination is where titles go: a Radarr (films) or a Sonarr (series),
// its root folder and quality profile; for one of Overfin's categories
// (its ID), or for every title of that kind (Category "").
type Destination struct {
	Category         string `json:"category,omitempty"`
	ServiceID        string `json:"service_id"`
	RootFolder       string `json:"root_folder"`
	QualityProfileID int    `json:"quality_profile_id"`
}

// DestinationFor is where a title of a kind ("radarr" for a film,
// "sonarr" for a series) goes, given the categories it fits: the first
// destination of a category it fits, else the first of every title of
// that kind. False when none is set: the first Radarr or Sonarr then,
// with its only root folder and quality profile.
func (configuration Config) DestinationFor(serviceType string, categories []string) (Destination, bool) {
	ofKind := func(d Destination) bool {
		svc, ok := configuration.service(d.ServiceID)
		return ok && svc.Type == serviceType
	}
	for _, d := range configuration.Adding.Destinations {
		if d.Category != "" && ofKind(d) && slices.Contains(categories, d.Category) {
			return d, true
		}
	}
	for _, d := range configuration.Adding.Destinations {
		if d.Category == "" && ofKind(d) {
			return d, true
		}
	}
	return Destination{}, false
}

func (configuration Config) service(id string) (Service, bool) {
	for _, svc := range configuration.Services {
		if svc.ID == id {
			return svc, true
		}
	}
	return Service{}, false
}

// SetDestination adds a destination (index -1) or replaces one; the
// caller checked its folder and profile with the service.
func SetDestination(configuration Config, index int, d Destination) (Config, error) {
	svc, ok := configuration.service(d.ServiceID)
	switch {
	case !ok || (svc.Type != "radarr" && svc.Type != "sonarr"):
		return configuration, fmt.Errorf("a destination is a Radarr or a Sonarr")
	case d.RootFolder == "" || d.QualityProfileID <= 0:
		return configuration, fmt.Errorf("a destination needs a root folder and a quality profile")
	case index >= len(configuration.Adding.Destinations):
		return configuration, fmt.Errorf("destination not found")
	}
	updated := configuration
	updated.Adding.Destinations = append([]Destination(nil), configuration.Adding.Destinations...)
	if index < 0 {
		updated.Adding.Destinations = append(updated.Adding.Destinations, d)
	} else {
		updated.Adding.Destinations[index] = d
	}
	return updated, nil
}

// RemoveDestination takes a destination out.
func RemoveDestination(configuration Config, index int) (Config, error) {
	if index < 0 || index >= len(configuration.Adding.Destinations) {
		return configuration, fmt.Errorf("destination not found")
	}
	updated := configuration
	updated.Adding.Destinations = slices.Delete(slices.Clone(configuration.Adding.Destinations), index, index+1)
	return updated, nil
}

// DefaultTitlesPerDay and MaxTitlesPerDay bound AddingConfig.TitlesPerDay.
const (
	DefaultTitlesPerDay = 10
	MaxTitlesPerDay     = 500
)

// PerDay is how many titles may start downloading in 24 hours.
func (adding AddingConfig) PerDay() int {
	if adding.TitlesPerDay <= 0 {
		return DefaultTitlesPerDay
	}
	return min(adding.TitlesPerDay, MaxTitlesPerDay)
}

// SetTitlesPerDay sets how many titles may start downloading in 24 hours.
func SetTitlesPerDay(configuration Config, titles int) (Config, error) {
	if titles < 1 || titles > MaxTitlesPerDay {
		return configuration, fmt.Errorf("titles a day must be between 1 and %d", MaxTitlesPerDay)
	}
	updated := configuration
	updated.Adding.TitlesPerDay = titles
	return updated, nil
}

const (
	AddingOff    = "off"
	AddingDryRun = "dry_run"
	AddingOn     = "on"
)

// SetAddingMode sets how titles are brought in.
func SetAddingMode(configuration Config, mode string) (Config, error) {
	switch mode {
	case AddingOff, AddingDryRun, AddingOn:
	default:
		return configuration, fmt.Errorf("adding mode must be one of %q, %q, %q", AddingOff, AddingDryRun, AddingOn)
	}
	updated := configuration
	updated.Adding.Mode = mode
	return updated, nil
}

// SetImportsMode sets whether Overtide settles blocked imports: AddingOff,
// AddingDryRun or AddingOn.
func SetImportsMode(configuration Config, mode string) (Config, error) {
	switch mode {
	case AddingOff, AddingDryRun, AddingOn:
	default:
		return configuration, fmt.Errorf("blocked imports mode must be one of %q, %q, %q", AddingOff, AddingDryRun, AddingOn)
	}
	updated := configuration
	updated.Imports.Mode = mode
	return updated, nil
}
