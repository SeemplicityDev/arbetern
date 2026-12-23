package store

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type memObject struct {
	body     []byte
	etag     string
	modified time.Time
}

type memory struct {
	mu      sync.Mutex
	objects map[string]memObject
	version uint64
}

// NewMemory returns a backend that keeps its objects in process memory, for tests and local runs.
func NewMemory() *Backend {
	return &Backend{bucket: "memory", mem: &memory{objects: map[string]memObject{}}}
}

// ReadOnly returns a view of the same objects whose writes fail with ErrReadOnly.
func (b *Backend) ReadOnly() *Backend {
	c := *b
	c.readOnly = true
	return &c
}

func (m *memory) get(key, have string) ([]byte, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	switch {
	case !ok:
		return nil, "", ErrNotFound
	case have != "" && have == o.etag:
		return nil, "", ErrNotModified
	}
	return append([]byte(nil), o.body...), o.etag, nil
}

func (m *memory) put(key string, body []byte, cond Condition) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, exists := m.objects[key]
	switch {
	case cond.IfNoneMatch && exists:
		return "", ErrConflict
	case cond.IfMatch != "" && !exists:
		return "", ErrNotFound
	case cond.IfMatch != "" && cur.etag != cond.IfMatch:
		return "", ErrConflict
	}
	m.version++
	tag := strconv.FormatUint(m.version, 16)
	m.objects[key] = memObject{body: append([]byte(nil), body...), etag: tag, modified: time.Now().UTC()}
	return tag, nil
}

func (m *memory) delete(key, ifMatch string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, exists := m.objects[key]
	if !exists {
		return nil
	}
	if ifMatch != "" && cur.etag != ifMatch {
		return ErrConflict
	}
	delete(m.objects, key)
	return nil
}

func (m *memory) stat(base, key string) (Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[base+key]
	if !ok {
		return Object{}, ErrNotFound
	}
	return Object{Key: key, ETag: o.etag, Size: int64(len(o.body)), LastModified: o.modified}, nil
}

func (m *memory) list(base, prefix string) []Object {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Object
	for key, o := range m.objects {
		if strings.HasPrefix(key, base+prefix) {
			out = append(out, Object{Key: strings.TrimPrefix(key, base), ETag: o.etag, Size: int64(len(o.body)), LastModified: o.modified})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (m *memory) folder(base, prefix, after string, limit int) Folder {
	var f Folder
	last := after
	for _, o := range m.list(base, prefix) {
		entry := o.Key
		name, _, nested := strings.Cut(strings.TrimPrefix(o.Key, prefix), "/")
		if nested {
			entry = prefix + name + "/"
		}
		if entry <= last || !nested && isFolderMarker(base+entry) {
			continue
		}
		if len(f.Folders)+len(f.Objects) == limit {
			f.Next = last
			break
		}
		if nested {
			f.Folders = append(f.Folders, entry)
		} else {
			f.Objects = append(f.Objects, o)
		}
		last = entry
	}
	return f
}
