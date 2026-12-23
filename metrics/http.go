package metrics

import (
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/window"
)

// RegisterRoutes mounts the read-only performance API behind the console gate:
//
//	GET /api/metrics/summary?days → aggregated latency/throughput JSON
func (s *Store) RegisterRoutes(apiMux httpx.Router) {
	apiMux.HandleFunc("/api/metrics/summary", window.Handler(s.Summarize))
}
