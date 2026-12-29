package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
)

// Exact paths, so they win over the prefix handlers of each kind.
func (a *API) registerSearch(mux httpx.Router) {
	for _, kind := range []string{catalog.KindWorkflow, catalog.KindDashboard} {
		mux.HandleFunc("/api/"+kind+"s/_search", func(w http.ResponseWriter, r *http.Request) {
			q := strings.TrimSpace(r.URL.Query().Get("q"))
			if q == "" {
				http.Error(w, "q is required", http.StatusBadRequest)
				return
			}
			hits, err := a.o.Catalog.Search(r.Context(), kind, crud.LabelParam(r.URL.Query()), q, catalog.MaxResults)
			switch {
			case errors.Is(err, catalog.ErrDisabled):
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			case err != nil:
				catalogLogger.Warn("search by meaning failed", logs.KindAttr(kind), logs.ErrAttr(err))
				http.Error(w, "search failed", http.StatusInternalServerError)
				return
			}
			if kind == catalog.KindDashboard {
				hits = slices.DeleteFunc(hits, func(h catalog.Hit) bool {
					d, ok := a.o.Dashboards.Get(h.Label, h.ID)
					return ok && !a.callerMayView(r, a.o.Dashboards.ViewersOf(d))
				})
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"query": q, "kind": kind, "hits": hits})
		})
	}
}
