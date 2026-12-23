package pullstats

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/window"
)

// RegisterRoutes mounts the read-only pull request figures behind the console gate:
//
//	GET /api/pulls/summary?days → aggregated pull request JSON
func (s *Store) RegisterRoutes(apiMux httpx.Router) {
	summary := window.Handler(s.Summarize)
	apiMux.HandleFunc("/api/pulls/summary", func(w http.ResponseWriter, r *http.Request) {
		if s.gh == nil {
			http.Error(w, "GitHub integration not configured", http.StatusServiceUnavailable)
			return
		}
		summary(w, r)
	})
}
