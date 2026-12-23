package billing

import (
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/window"
)

// RegisterRoutes mounts the read-only usage API behind the console gate:
//
//	GET /api/billing/summary?days → aggregated usage/spend JSON
func (s *Store) RegisterRoutes(apiMux httpx.Router) {
	apiMux.HandleFunc("/api/billing/summary", window.Handler(s.Summarize))
}
