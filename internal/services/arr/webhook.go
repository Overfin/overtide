package arr

import (
	"fmt"
	"net/http"
	"strings"
)

// The app's Connect entries (notifications). Overtide no longer makes one
// (its Adding only reads Radarr and Sonarr): what's left is taking away
// the Webhook an older Overtide made.

// Notifications returns the app's Connect entries.
func (client *Client) Notifications() ([]map[string]any, error) {
	var out []map[string]any
	return out, client.Get("/api/v3/notification", &out)
}

// RemoveOldWebhook deletes the Webhook an older Overtide made (named
// "Overtide", sending to its /events/arr), and reports whether there was
// one. Nothing else is touched.
func (client *Client) RemoveOldWebhook() (bool, error) {
	entries, err := client.Notifications()
	if err != nil {
		return false, err
	}
	removed := false
	for _, entry := range entries {
		name, _ := entry["name"].(string)
		address, _ := Field(entry, "url").(string)
		id, _ := entry["id"].(float64)
		if name != "Overtide" || !strings.HasSuffix(address, "/events/arr") || id <= 0 {
			continue
		}
		if err := client.Send(http.MethodDelete, fmt.Sprintf("/api/v3/notification/%d", int(id)), nil, nil); err != nil {
			return removed, err
		}
		removed = true
	}
	return removed, nil
}

// Field is one of an entry's fields, nil when it has none by that name.
func Field(entry map[string]any, name string) any {
	fields, _ := entry["fields"].([]any)
	for _, f := range fields {
		if field, ok := f.(map[string]any); ok && field["name"] == name {
			return field["value"]
		}
	}
	return nil
}
