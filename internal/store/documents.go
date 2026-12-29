package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
)

const (
	loadConcurrency   = 8
	maxUpdateAttempts = 4
)

var errInvalid = errors.New("invalid document")

// Documents caches every JSON document under one prefix. Writes go through
// to the bucket first and use the cached ETag so concurrent writers from
// other replicas are detected instead of overwritten; Refresh pulls in what
// other replicas wrote.
type Documents[T any] struct {
	b        *Backend
	prefix   string
	keyRe    *regexp.Regexp
	validate func(*T) error

	mu    sync.RWMutex
	items map[string]*entry[T]
	// rejected remembers the ETag of every object that failed to decode or
	// validate, so it is logged once and not fetched again until it changes.
	rejected map[string]string
	// unreported holds the value Refresh last reported for every key that has
	// since been cached in a version of another replica.
	unreported map[string]*T
	// written holds what this replica last wrote to a key of unreported, so
	// the end of a document Refresh never reported can still be reported.
	written map[string]*T

	// turn admits one CatchUp at a time and guards the fields below it.
	turn     chan struct{}
	onChange func([]Change[T])
	upTo     time.Time // when the last complete refresh started
}

type entry[T any] struct {
	val  *T
	etag string
}

// Change reports one document that differed from the cache during Refresh.
// Old is nil for a new document, New is nil for a deleted one.
type Change[T any] struct {
	Key string
	Old *T
	New *T
}

// NewDocuments returns an empty cache for the documents under prefix whose
// keys match keyRe. validate may be nil; documents it rejects are skipped
// with a log line.
func NewDocuments[T any](b *Backend, prefix string, keyRe *regexp.Regexp, validate func(*T) error) *Documents[T] {
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return &Documents[T]{
		b: b, prefix: prefix, keyRe: keyRe, validate: validate,
		items: map[string]*entry[T]{}, rejected: map[string]string{}, unreported: map[string]*T{},
		written: map[string]*T{},
		turn:    make(chan struct{}, 1),
	}
}

func (d *Documents[T]) accepts(key string) bool {
	if d.keyRe == nil {
		return strings.HasSuffix(key, ".json")
	}
	return d.keyRe.MatchString(key)
}

// Prefix is the object prefix the collection lives under.
func (d *Documents[T]) Prefix() string { return d.prefix }

// Load replaces the cache with everything currently in the bucket.
func (d *Documents[T]) Load(ctx context.Context) error {
	objs, err := d.b.List(ctx, d.prefix)
	if err != nil {
		return err
	}
	items := make(map[string]*entry[T], len(objs))
	rejected := map[string]string{}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
	)
	sem := make(chan struct{}, loadConcurrency)
	for _, o := range objs {
		key := strings.TrimPrefix(o.Key, d.prefix)
		if !d.accepts(key) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			e, err := d.fetch(ctx, key)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, ErrNotFound):
			case errors.Is(err, errInvalid):
				logger.Warn("a stored document is skipped: it cannot be read", logs.ObjectAttr(d.prefix+key), logs.ErrAttr(err))
				rejected[key] = o.ETag
			case err != nil:
				if firstErr == nil {
					firstErr = err
				}
			default:
				items[key] = e
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	d.mu.Lock()
	d.items = items
	d.rejected = rejected
	d.mu.Unlock()
	return nil
}

func (d *Documents[T]) fetch(ctx context.Context, key string) (*entry[T], error) {
	body, tag, err := d.b.Get(ctx, d.prefix+key)
	if err != nil {
		return nil, err
	}
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("%w: %v", errInvalid, err)
	}
	if d.validate != nil {
		if err := d.validate(&v); err != nil {
			return nil, fmt.Errorf("%w: %v", errInvalid, err)
		}
	}
	return &entry[T]{val: &v, etag: tag}, nil
}

// Get returns a shallow copy of the document at key.
func (d *Documents[T]) Get(key string) (*T, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	e, ok := d.items[key]
	if !ok {
		return nil, false
	}
	cp := *e.val
	return &cp, true
}

// Find is Get, except that a document this replica has not cached yet is read from the bucket.
func (d *Documents[T]) Find(ctx context.Context, key string) (*T, error) {
	if v, ok := d.Get(key); ok {
		return v, nil
	}
	return d.Reload(ctx, key)
}

// Range calls fn with a shallow copy of every cached document.
func (d *Documents[T]) Range(fn func(key string, v *T)) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for k, e := range d.items {
		cp := *e.val
		fn(k, &cp)
	}
}

// Len is the number of cached documents.
func (d *Documents[T]) Len() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.items)
}

// Create stores a document that must not exist yet; ErrConflict otherwise.
func (d *Documents[T]) Create(ctx context.Context, key string, v *T) error {
	tag, err := PutJSON(ctx, d.b, d.prefix+key, v, Condition{IfNoneMatch: true})
	if err != nil {
		return err
	}
	d.set(key, &entry[T]{val: v, etag: tag})
	return nil
}

// Update applies fn to a deep copy of the latest document and writes it back,
// re-reading and re-applying when another replica wrote in between. It
// returns the stored document, or ErrNotFound.
func (d *Documents[T]) Update(ctx context.Context, key string, fn func(*T) error) (*T, error) {
	for attempt := 0; ; attempt++ {
		d.mu.RLock()
		e, ok := d.items[key]
		d.mu.RUnlock()
		if !ok {
			var err error
			if e, err = d.reread(ctx, key); err != nil {
				return nil, err
			}
		}
		v, err := clone(e.val)
		if err != nil {
			return nil, err
		}
		if err := fn(v); err != nil {
			return nil, err
		}
		tag, err := PutJSON(ctx, d.b, d.prefix+key, v, Condition{IfMatch: e.etag})
		switch {
		case errors.Is(err, ErrConflict) && attempt < maxUpdateAttempts:
			if _, err := d.reread(ctx, key); err != nil {
				return nil, err
			}
			continue
		case errors.Is(err, ErrNotFound):
			d.mu.Lock()
			d.adoptLocked(key, nil)
			d.mu.Unlock()
			return nil, ErrNotFound
		case err != nil:
			return nil, err
		}
		d.set(key, &entry[T]{val: v, etag: tag})
		cp := *v
		return &cp, nil
	}
}

// Reload re-reads one document, keeping a copy this replica wrote or dropped while the read was under way.
func (d *Documents[T]) Reload(ctx context.Context, key string) (*T, error) {
	if !d.accepts(key) {
		return nil, ErrNotFound
	}
	e, err := d.reread(ctx, key)
	if err != nil {
		return nil, err
	}
	cp := *e.val
	return &cp, nil
}

func (d *Documents[T]) reread(ctx context.Context, key string) (*entry[T], error) {
	d.mu.RLock()
	before := d.items[key]
	d.mu.RUnlock()
	fresh, err := d.fetch(ctx, key)
	d.mu.Lock()
	defer d.mu.Unlock()
	if cur := d.items[key]; cur != before {
		if cur == nil {
			return nil, ErrNotFound
		}
		return cur, nil
	}
	switch {
	case errors.Is(err, ErrNotFound):
		d.adoptLocked(key, nil)
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	d.adoptLocked(key, fresh)
	return fresh, nil
}

func (d *Documents[T]) adoptLocked(key string, fresh *entry[T]) {
	old := d.items[key]
	if fresh == nil {
		delete(d.items, key)
	} else {
		d.items[key] = fresh
		delete(d.rejected, key)
	}
	if old == nil && fresh == nil || old != nil && fresh != nil && old.etag == fresh.etag {
		return
	}
	if _, waiting := d.unreported[key]; !waiting {
		var was *T
		if old != nil {
			was = old.val
		}
		d.unreported[key] = was
	}
}

func (d *Documents[T]) takeChanges() []Change[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	var changes []Change[T]
	for key, old := range d.unreported {
		c := Change[T]{Key: key, Old: old}
		if e, ok := d.items[key]; ok {
			c.New = e.val
		}
		if c.Old == nil && c.New == nil {
			c.Old = d.written[key]
		}
		if c.Old != nil || c.New != nil {
			changes = append(changes, c)
		}
	}
	clear(d.unreported)
	clear(d.written)
	return changes
}

// Delete removes the document; a missing document is not an error.
func (d *Documents[T]) Delete(ctx context.Context, key string) error {
	if err := d.b.Delete(ctx, d.prefix+key, ""); err != nil {
		return err
	}
	d.remove(key)
	return nil
}

// Refresh reconciles the cache with the bucket and reports every document
// that was created, replaced or deleted by someone else.
func (d *Documents[T]) Refresh(ctx context.Context) ([]Change[T], error) {
	d.mu.RLock()
	before := maps.Clone(d.items)
	d.mu.RUnlock()
	objs, err := d.b.List(ctx, d.prefix)
	if err != nil {
		return nil, err
	}
	remote := make(map[string]string, len(objs))
	for _, o := range objs {
		key := strings.TrimPrefix(o.Key, d.prefix)
		if d.accepts(key) {
			remote[key] = o.ETag
		}
	}
	var stale []string
	d.mu.Lock()
	for key, e := range d.items {
		switch tag, ok := remote[key]; {
		case !ok && before[key] == e:
			d.adoptLocked(key, nil)
		case ok && tag != e.etag:
			stale = append(stale, key)
		}
	}
	for key := range d.rejected {
		if _, ok := remote[key]; !ok {
			delete(d.rejected, key)
		}
	}
	for key, tag := range remote {
		if _, ok := d.items[key]; ok {
			continue
		}
		if d.rejected[key] == tag {
			continue
		}
		stale = append(stale, key)
	}
	d.mu.Unlock()

	for _, key := range stale {
		_, err := d.reread(ctx, key)
		switch {
		case err == nil, errors.Is(err, ErrNotFound):
		case errors.Is(err, errInvalid):
			logger.Warn("a stored document is skipped: it cannot be read", logs.ObjectAttr(d.prefix+key), logs.ErrAttr(err))
			d.mu.Lock()
			d.rejected[key] = remote[key]
			d.mu.Unlock()
		default:
			return d.takeChanges(), err
		}
	}
	return d.takeChanges(), nil
}

// CatchUp runs Refresh now and hands its changes to the onChange of StartRefresh.
func (d *Documents[T]) CatchUp(ctx context.Context) error {
	asked := time.Now()
	select {
	case d.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-d.turn }()
	if d.upTo.After(asked) {
		return nil
	}
	started := time.Now()
	changes, err := d.Refresh(ctx)
	if err == nil {
		d.upTo = started
	}
	if len(changes) > 0 && d.onChange != nil {
		d.onChange(changes)
	}
	return err
}

// StartRefresh runs Refresh every interval until ctx ends, handing each
// non-empty change set to onChange.
func (d *Documents[T]) StartRefresh(ctx context.Context, interval time.Duration, onChange func([]Change[T])) {
	d.turn <- struct{}{}
	d.onChange = onChange
	<-d.turn
	name := "store: refresh " + d.prefix
	safego.Go(name, func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				safego.Run(name, func() {
					if err := d.CatchUp(ctx); err != nil {
						logger.Warn("stored documents not refreshed", logs.ObjectAttr(d.prefix), logs.ErrAttr(err))
					}
				})
			}
		}
	})
}

func (d *Documents[T]) set(key string, e *entry[T]) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.items[key] = e
	delete(d.rejected, key)
	if _, waiting := d.unreported[key]; waiting {
		d.written[key] = e.val
	}
}

func (d *Documents[T]) remove(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.items, key)
	delete(d.written, key)
}

func clone[T any](v *T) (*T, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
