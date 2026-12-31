package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// DefaultMergeAttempts is how many times Merge re-reads and re-applies before
// giving up to a competing writer.
const DefaultMergeAttempts = 4

// Writers that all retry at once keep losing to each other, so from the second retry on each waits a random while.
const mergeBackoff = 20 * time.Millisecond

// Merge folds a change into the object at key with a conditional write, and is
// the read-modify-write counterpart to Documents.Update for objects that are
// not part of a cached collection — rolling aggregates and append-only feeds,
// where several replicas write the same object concurrently.
//
// fn receives the stored document, or a zero value when the object does not
// exist yet, and mutates it in place. A write that loses the race against
// another replica is retried against the document that replica left behind, so
// the change is folded into their result rather than overwriting it. The stored
// document is returned, which is the caller's merged view including whatever
// arrived from elsewhere.
//
// fn must be idempotent in the sense that it may run several times on different
// starting documents; it must apply the same change each time, not accumulate.
func Merge[T any](ctx context.Context, b *Backend, key string, attempts int, fn func(*T)) (*T, error) {
	return merge(ctx, b, key, attempts, true, func(doc *T) bool {
		fn(doc)
		return true
	})
}

// Amend is Merge for an object that must exist: it returns ErrNotFound rather than create one, and writes nothing when fn reports no change.
func Amend[T any](ctx context.Context, b *Backend, key string, attempts int, fn func(*T) bool) (*T, error) {
	return merge(ctx, b, key, attempts, false, fn)
}

func merge[T any](ctx context.Context, b *Backend, key string, attempts int, create bool, fn func(*T) bool) (*T, error) {
	if attempts <= 0 {
		attempts = DefaultMergeAttempts
	}
	for attempt := range attempts {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(rand.N(time.Duration(attempt) * mergeBackoff)):
			}
		}
		doc, tag, err := GetJSON[T](ctx, b, key)
		cond := Condition{IfMatch: tag}
		switch {
		case create && errors.Is(err, ErrNotFound):
			doc = new(T)
			cond = Condition{IfNoneMatch: true}
		case err != nil:
			return nil, err
		}
		if !fn(doc) {
			return doc, nil
		}
		// Not PutJSON: indentation doubles the size of a nested document, and these are the ones rewritten most often.
		body, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		if _, err := b.Put(ctx, key, body, "application/json", cond); err != nil {
			if errors.Is(err, ErrConflict) {
				continue
			}
			return nil, err
		}
		return doc, nil
	}
	return nil, ErrConflict
}

// GetEach decodes the objects at keys, a few at a time, in the order of keys; one that is gone leaves a zero value.
func GetEach[T any](ctx context.Context, b *Backend, keys []string, decode func(body []byte) (T, error)) ([]T, error) {
	out := make([]T, len(keys))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(loadConcurrency)
	for i, key := range keys {
		g.Go(func() error {
			body, _, err := b.Get(ctx, key)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if out[i], err = decode(body); err != nil {
				return fmt.Errorf("decode %s: %w", key, err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}

// LoadMatching decodes every JSON object under prefix whose base name starts
// with namePrefix and hands it to fn. It is the boot-time read for rolling
// aggregates kept as one object per period.
//
// An object that disappears between the listing and the read is skipped: at any
// moment another replica may be pruning. Anything else fails the load, because
// an aggregate that cannot be read at boot is a signal worth surfacing rather
// than silently starting from empty.
func LoadMatching[T any](ctx context.Context, b *Backend, prefix, namePrefix string, fn func(key string, v *T)) error {
	objs, err := b.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, o := range objs {
		name := path.Base(o.Key)
		if !strings.HasPrefix(name, namePrefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		v, _, err := GetJSON[T](ctx, b, o.Key)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return fmt.Errorf("%s: %w", o.Key, err)
		}
		fn(o.Key, v)
	}
	return nil
}
