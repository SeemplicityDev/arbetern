package metrics

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

const (
	summaryTTL       = 10 * time.Second
	maxCachedWindows = 8
)

// RegisterRoutes mounts the read-only performance API behind the console gate:
//
//	GET /api/metrics/summary?days → aggregated latency/throughput JSON
func (s *Store) RegisterRoutes(apiMux httpx.Router) {
	summaries := ttlcache.NewKeyed(summaryTTL, maxCachedWindows, func(_ context.Context, days int) (Summary, error) {
		return s.Summarize(days), nil
	})
	apiMux.HandleFunc("/api/metrics/summary", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		days := 30
		if v := r.URL.Query().Get("days"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				days = n
			}
		}
		sum, err := summaries.Get(r.Context(), days)
		if err != nil {
			return
		}
		httpx.WriteJSON(w, http.StatusOK, sum)
	})
}
