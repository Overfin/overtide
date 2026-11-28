package model

import "strings"

// Adding's tags in Radarr and Sonarr: each marks a title Overtide added,
// and says where it came from.
const (
	// TagAdded: Overtide added it, from Overfin's suggestions.
	TagAdded = "overtide-added"
	// TagRequested: Overtide added it, requested in Overfin.
	TagRequested = "overtide-requested"
)

// sameTag reports whether label is tag, case aside.
func sameTag(label, tag string) bool {
	return strings.EqualFold(label, tag)
}
