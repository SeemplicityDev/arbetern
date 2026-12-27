// Package backend is the console's read-only view of what arbetern keeps: the state bucket and the vector index.
package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/internal/vectors"
)

const (
	pageEntries    = 500
	pageTTL        = 30 * time.Second
	fetchTimeout   = 20 * time.Second
	pagesKept      = 32
	maxObjectBytes = 1 << 20
	maxKeyLength   = 1024
	vectorSample   = 200
	mask           = "[redacted]"
)

var sensitiveKeyRe = regexp.MustCompile(`(?i)(token|secret|passw|authorization|api[_-]?key|private[_-]?key|cookie|credential|_hash(es)?$)`)

// View exposes the state bucket and the vector index read-only to the
// console, for the users its allow function admits.
type View struct {
	store   *store.Backend
	index   atomic.Pointer[vectors.Index]
	allow   func(*http.Request) bool
	pages   *ttlcache.Keyed[page, Listing]
	counter *folderCounter
}

type page struct{ prefix, after string }

// Object is one stored object as a listing shows it.
type Object struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified"`
}

// Summary says where state is kept.
type Summary struct {
	State struct {
		Bucket string `json:"bucket"`
		Prefix string `json:"prefix"`
		Region string `json:"region"`
	} `json:"state"`
	Vectors *vectors.Info `json:"vectors"`
}

// Listing is one page of what is directly under a prefix.
type Listing struct {
	Folders []string `json:"folders"`
	Objects []Object `json:"objects"`
	Next    string   `json:"next,omitempty"`
}

// Totals is how much the folders of a page hold.
type Totals struct {
	Folders  map[string]FolderTotal `json:"folders"` // without those still being counted, or that could not be listed
	Counting bool                   `json:"counting"`
}

// File is one stored object with what is in it.
type File struct {
	Object
	Kind    string `json:"kind"`
	Content string `json:"content,omitempty"`
}

// Vectors is a sample of the vector index.
type Vectors struct {
	Index     vectors.Info     `json:"index"`
	Vectors   []vectors.Vector `json:"vectors"`
	Truncated bool             `json:"truncated"`
}

// New returns the view of b for whoever allow admits.
func New(b *store.Backend, allow func(*http.Request) bool) *View {
	v := &View{store: b, allow: allow, counter: newFolderCounter(b)}
	v.pages = ttlcache.NewKeyed(pageTTL, pagesKept, ttlcache.Detached(fetchTimeout, v.list))
	return v
}

// SetIndex gives the view the vector index once it is open; nil changes nothing.
func (v *View) SetIndex(ix *vectors.Index) {
	if ix != nil {
		v.index.Store(ix)
	}
}

func (v *View) list(ctx context.Context, p page) (Listing, error) {
	f, err := v.store.ListFolder(ctx, p.prefix, p.after, pageEntries)
	if err != nil {
		return Listing{}, err
	}
	out := Listing{Folders: append([]string{}, f.Folders...), Objects: make([]Object, 0, len(f.Objects)), Next: f.Next}
	for _, o := range f.Objects {
		out.Objects = append(out.Objects, Object{Key: o.Key, Size: o.Size, LastModified: o.LastModified})
	}
	return out, nil
}

func validObjectKey(key string) bool {
	if key == "" || len(key) > maxKeyLength || strings.HasPrefix(key, "/") {
		return false
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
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
					held[name] = mask
				}
			case !isMap && sensitiveKeyRe.MatchString(k):
				t[k] = mask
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
