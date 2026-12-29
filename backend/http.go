package backend

import (
	"errors"
	"net/http"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

// RegisterRoutes mounts the view behind the console gate.
func (v *View) RegisterRoutes(mux httpx.Router) {
	mux.HandleFunc("/api/backend", v.guard(v.handleSummary))
	mux.HandleFunc("/api/backend/objects", v.guard(v.handleObjects))
	mux.HandleFunc("/api/backend/totals", v.guard(v.handleTotals))
	mux.HandleFunc("/api/backend/object", v.guard(v.handleObject))
	mux.HandleFunc("/api/backend/vectors", v.guard(v.handleVectors))
}

func (v *View) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !v.allow(r) {
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next(w, r)
	}
}

func (v *View) writeJSON(w http.ResponseWriter, payload any) {
	httpx.WriteJSON(w, http.StatusOK, payload)
}

func (v *View) handleSummary(w http.ResponseWriter, _ *http.Request) {
	var out Summary
	out.State.Bucket, out.State.Prefix, out.State.Region = v.store.Bucket(), v.store.Prefix(), v.store.Region()
	if ix := v.index.Load(); ix != nil {
		info := ix.Describe()
		out.Vectors = &info
	}
	v.writeJSON(w, out)
}

func (v *View) listing(w http.ResponseWriter, r *http.Request) (Listing, bool) {
	q := r.URL.Query()
	p := page{prefix: q.Get("prefix"), after: q.Get("after")}
	for _, key := range []string{p.prefix, p.after} {
		if key != "" && !validObjectKey(key) {
			http.Error(w, "invalid prefix or after", http.StatusBadRequest)
			return Listing{}, false
		}
	}
	l, err := v.pages.Get(r.Context(), p)
	if err != nil {
		logger.Error("stored objects could not be listed", logs.ErrAttr(err))
		http.Error(w, "failed to list state objects", http.StatusBadGateway)
		return Listing{}, false
	}
	return l, true
}

func (v *View) handleObjects(w http.ResponseWriter, r *http.Request) {
	if l, ok := v.listing(w, r); ok {
		v.writeJSON(w, l)
	}
}

func (v *View) handleTotals(w http.ResponseWriter, r *http.Request) {
	if l, ok := v.listing(w, r); ok {
		totals, counting := v.counter.totals(r.Context(), l.Folders)
		v.writeJSON(w, Totals{Folders: totals, Counting: counting})
	}
}

func (v *View) handleObject(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if !validObjectKey(key) {
		http.Error(w, "invalid key", http.StatusBadRequest)
		return
	}
	meta, err := v.store.Stat(r.Context(), key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "object not found", http.StatusNotFound)
		return
	case err != nil:
		http.Error(w, "failed to read object", http.StatusBadGateway)
		return
	}
	out := File{Object: Object{Key: meta.Key, Size: meta.Size, LastModified: meta.LastModified}}
	if meta.Size > maxObjectBytes {
		out.Kind = "large"
		v.writeJSON(w, out)
		return
	}
	body, _, err := v.store.Get(r.Context(), key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "object not found", http.StatusNotFound)
		return
	case err != nil:
		http.Error(w, "failed to read object", http.StatusBadGateway)
		return
	}
	out.Kind, out.Content = renderObject(body)
	v.writeJSON(w, out)
}

func (v *View) handleVectors(w http.ResponseWriter, r *http.Request) {
	ix := v.index.Load()
	if ix == nil {
		http.Error(w, "vector index not configured", http.StatusServiceUnavailable)
		return
	}
	sample, truncated, err := ix.Sample(r.Context(), vectorSample)
	if err != nil {
		logger.Error("stored vectors could not be listed", logs.ErrAttr(err))
		http.Error(w, "failed to list vectors", http.StatusBadGateway)
		return
	}
	for i := range sample {
		if m, ok := redactSensitive(sample[i].Metadata).(map[string]any); ok {
			sample[i].Metadata = m
		}
	}
	v.writeJSON(w, Vectors{ix.Describe(), sample, truncated})
}
