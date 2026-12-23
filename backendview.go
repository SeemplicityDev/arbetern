package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/internal/vectors"
)

const (
	backendPageEntries    = 500
	backendPageTTL        = 30 * time.Second
	backendPagesKept      = 32
	backendMaxObjectBytes = 1 << 20
	backendMaxKeyLength   = 1024
	backendVectorSample   = 200
	backendMask           = "[redacted]"
)

var sensitiveKeyRe = regexp.MustCompile(`(?i)(token|secret|passw|authorization|api[_-]?key|private[_-]?key|cookie|credential|_hash(es)?$)`)

// backendView exposes the state bucket and the vector index read-only to the
// console, for the users its allow function admits.
type backendView struct {
	store   *store.Backend
	index   atomic.Pointer[vectors.Index]
	allow   func(*http.Request) bool
	pages   *ttlcache.Keyed[backendPage, backendListing]
	counter *folderCounter
}

type backendPage struct{ prefix, after string }

type backendObject struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified"`
}

type backendSummary struct {
	State struct {
		Bucket string `json:"bucket"`
		Prefix string `json:"prefix"`
		Region string `json:"region"`
	} `json:"state"`
	Vectors *vectors.Info `json:"vectors"`
}

type backendListing struct {
	Folders []string        `json:"folders"`
	Objects []backendObject `json:"objects"`
	Next    string          `json:"next,omitempty"`
}

type backendTotals struct {
	Folders  map[string]folderTotal `json:"folders"` // without those still being counted, or that could not be listed
	Counting bool                   `json:"counting"`
}

type backendFile struct {
	backendObject
	Kind    string `json:"kind"`
	Content string `json:"content,omitempty"`
}

type backendVectors struct {
	Index     vectors.Info     `json:"index"`
	Vectors   []vectors.Vector `json:"vectors"`
	Truncated bool             `json:"truncated"`
}

func newBackendView(b *store.Backend, allow func(*http.Request) bool) *backendView {
	v := &backendView{store: b, allow: allow, counter: newFolderCounter(b)}
	v.pages = ttlcache.NewKeyed(backendPageTTL, backendPagesKept, ttlcache.Detached(sharedFetchTimeout, v.list))
	return v
}

func (v *backendView) setIndex(ix *vectors.Index) {
	if ix != nil {
		v.index.Store(ix)
	}
}

func (v *backendView) mount(mux httpx.Router) {
	mux.HandleFunc("/api/backend", v.guard(v.handleSummary))
	mux.HandleFunc("/api/backend/objects", v.guard(v.handleObjects))
	mux.HandleFunc("/api/backend/totals", v.guard(v.handleTotals))
	mux.HandleFunc("/api/backend/object", v.guard(v.handleObject))
	mux.HandleFunc("/api/backend/vectors", v.guard(v.handleVectors))
}

func (v *backendView) guard(next http.HandlerFunc) http.HandlerFunc {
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

func (v *backendView) writeJSON(w http.ResponseWriter, payload any) {
	httpx.WriteJSON(w, http.StatusOK, payload)
}

func (v *backendView) handleSummary(w http.ResponseWriter, _ *http.Request) {
	var out backendSummary
	out.State.Bucket, out.State.Prefix, out.State.Region = v.store.Bucket(), v.store.Prefix(), v.store.Region()
	if ix := v.index.Load(); ix != nil {
		info := ix.Describe()
		out.Vectors = &info
	}
	v.writeJSON(w, out)
}

func (v *backendView) list(ctx context.Context, p backendPage) (backendListing, error) {
	f, err := v.store.ListFolder(ctx, p.prefix, p.after, backendPageEntries)
	if err != nil {
		return backendListing{}, err
	}
	out := backendListing{Folders: append([]string{}, f.Folders...), Objects: make([]backendObject, 0, len(f.Objects)), Next: f.Next}
	for _, o := range f.Objects {
		out.Objects = append(out.Objects, backendObject{Key: o.Key, Size: o.Size, LastModified: o.LastModified})
	}
	return out, nil
}

func (v *backendView) listing(w http.ResponseWriter, r *http.Request) (backendListing, bool) {
	q := r.URL.Query()
	p := backendPage{prefix: q.Get("prefix"), after: q.Get("after")}
	for _, key := range []string{p.prefix, p.after} {
		if key != "" && !validObjectKey(key) {
			http.Error(w, "invalid prefix or after", http.StatusBadRequest)
			return backendListing{}, false
		}
	}
	l, err := v.pages.Get(r.Context(), p)
	if err != nil {
		log.Printf("[api] backend objects: %v", err)
		http.Error(w, "failed to list state objects", http.StatusBadGateway)
		return backendListing{}, false
	}
	return l, true
}

func (v *backendView) handleObjects(w http.ResponseWriter, r *http.Request) {
	if l, ok := v.listing(w, r); ok {
		v.writeJSON(w, l)
	}
}

func (v *backendView) handleTotals(w http.ResponseWriter, r *http.Request) {
	if l, ok := v.listing(w, r); ok {
		totals, counting := v.counter.totals(r.Context(), l.Folders)
		v.writeJSON(w, backendTotals{Folders: totals, Counting: counting})
	}
}

func validObjectKey(key string) bool {
	if key == "" || len(key) > backendMaxKeyLength || strings.HasPrefix(key, "/") {
		return false
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (v *backendView) handleObject(w http.ResponseWriter, r *http.Request) {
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
	out := backendFile{backendObject: backendObject{Key: meta.Key, Size: meta.Size, LastModified: meta.LastModified}}
	if meta.Size > backendMaxObjectBytes {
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

// renderObject classifies the body and returns it as displayable text, with
// secret-looking JSON values masked.
func renderObject(body []byte) (kind, content string) {
	if !utf8.Valid(body) {
		return "binary", ""
	}
	var doc any
	if err := json.Unmarshal(body, &doc); err == nil {
		pretty, err := json.MarshalIndent(redactSensitive(doc), "", "  ")
		if err == nil {
			return "json", string(pretty)
		}
	}
	return "text", string(body)
}

func redactSensitive(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			held, isMap := val.(map[string]any)
			switch {
			case isMap && strings.EqualFold(k, "headers"):
				// Any header can carry a credential, whatever its name says.
				for name := range held {
					held[name] = backendMask
				}
			case !isMap && sensitiveKeyRe.MatchString(k):
				t[k] = backendMask
			default:
				t[k] = redactSensitive(val)
			}
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactSensitive(t[i])
		}
		return t
	}
	return v
}

func (v *backendView) handleVectors(w http.ResponseWriter, r *http.Request) {
	ix := v.index.Load()
	if ix == nil {
		http.Error(w, "vector index not configured", http.StatusServiceUnavailable)
		return
	}
	sample, truncated, err := ix.Sample(r.Context(), backendVectorSample)
	if err != nil {
		log.Printf("[api] backend vectors: %v", err)
		http.Error(w, "failed to list vectors", http.StatusBadGateway)
		return
	}
	for i := range sample {
		if m, ok := redactSensitive(sample[i].Metadata).(map[string]any); ok {
			sample[i].Metadata = m
		}
	}
	v.writeJSON(w, backendVectors{ix.Describe(), sample, truncated})
}
