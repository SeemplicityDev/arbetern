package browser

import (
	"context"
	"encoding/json"
	"time"
)

// State is a sign-in in Playwright's storage-state form, which the browser loads when it opens.
type State struct {
	Cookies []json.RawMessage `json:"cookies"`
	Origins []Origin          `json:"origins"`
}

// Origin is the local storage one origin starts with.
type Origin struct {
	Origin       string `json:"origin"`
	LocalStorage []Item `json:"localStorage"`
}

// Item is one local-storage entry.
type Item struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Login signs a session's browser in.
type Login interface {
	// State returns a sign-in and the time it stops working.
	State(ctx context.Context) (State, time.Time, error)
}
