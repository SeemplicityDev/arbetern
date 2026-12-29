package gitopssync

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

const (
	// syncTimeout bounds one out-of-band reconcile started from the UI.
	syncTimeout = 5 * time.Minute
	// statusTTL is how long one read of the shared status answers every console poll.
	statusTTL = 2 * time.Second
)

// ErrDisabled is returned by the gitops sync HTTP handler when no
// syncer is configured for that kind (e.g. WORKFLOWS_GITOPS_REPO unset).
var ErrDisabled = errors.New("gitops sync is not enabled for this kind")

// RegisterRoutes mounts the per-kind GitOps inspection endpoints on
// apiMux:
//
//	GET  /api/<kindPlural>/_gitops        → status JSON ({enabled:false} if syncer is nil)
//	POST /api/<kindPlural>/_gitops/sync   → trigger an out-of-band reconcile (202)
//
// Both paths are exact matches and therefore take precedence over the
// `/api/<kindPlural>/` handlers of the kind itself.
func RegisterRoutes(apiMux httpx.Router, kindPlural string, authorize func(*http.Request) bool, statusFn func() any, syncFn func(context.Context) error) {
	// One reconcile at a time per kind, so a double-click cannot stack
	// goroutines waiting on the syncer's own lock.
	var syncing atomic.Bool
	status := ttlcache.New(statusTTL, func(context.Context) (any, error) { return statusFn(), nil })
	apiMux.HandleFunc("GET /api/"+kindPlural+"/_gitops", func(w http.ResponseWriter, r *http.Request) {
		st, _ := status.Get(r.Context())
		if st == nil {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": false})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": true, "status": st})
	})
	apiMux.HandleFunc("POST /api/"+kindPlural+"/_gitops/sync", func(w http.ResponseWriter, r *http.Request) {
		if err := httpx.CheckSameOrigin(r); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if authorize != nil && !authorize(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		st := statusFn()
		if st == nil {
			http.Error(w, ErrDisabled.Error(), http.StatusServiceUnavailable)
			return
		}
		// A reconcile clones a repo and rewrites descriptors; it routinely runs
		// for minutes, which is far longer than a proxy will hold a browser
		// request open. Start it and answer at once — the syncer records
		// `running` and the outcome in the shared status the page already
		// polls, so the result survives the request, the tab and this replica.
		started := syncing.CompareAndSwap(false, true)
		if started {
			safego.Go("gitops: sync "+kindPlural, func() {
				defer syncing.Store(false)
				ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
				defer cancel()
				if err := syncFn(ctx); err != nil {
					statusLogger.Error("a sync started by hand failed", logs.KindAttr(kindPlural), logs.ErrAttr(err))
				}
			})
		}
		status.Invalidate()
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true, "started": started, "status": st})
	})
}
