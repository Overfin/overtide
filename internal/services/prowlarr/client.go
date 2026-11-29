// Package prowlarr is Overtide's client of Prowlarr: only whether it
// answers and its health, for the Services page (Overtide searches nothing
// since 2026-11-28). Prowlarr's API is v1, so only arr's requests are used,
// not its v3 calls.
package prowlarr

import (
	"context"
	"time"

	"github.com/overfin/overtide/internal/services/arr"
)

type Client struct{ api *arr.Client }

func New(base, key string) *Client {
	return &Client{arr.New("Prowlarr", base, key).WithTimeout(30 * time.Second)}
}

func (client *Client) WithContext(ctx context.Context) *Client {
	return &Client{client.api.WithContext(ctx)}
}

// Validate checks the address and the key.
func (client *Client) Validate() error {
	var status map[string]any
	return client.api.Get("/api/v1/system/status", &status)
}

// Health asks Prowlarr its version and its failing health checks.
func (client *Client) Health() (string, []arr.Problem, error) {
	return client.api.Health("v1")
}
