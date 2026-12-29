package crud

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

var (
	// ErrNotFound marks a move of an item that does not exist.
	ErrNotFound = errors.New("not found")
	// ErrBusy marks an item that cannot move while it runs.
	ErrBusy = errors.New("it is running")
	// ErrTaken marks a move whose destination already holds an item.
	ErrTaken = errors.New("already exists")
)

const relocateAttempts = 4

// CheckLabel reports why label cannot be a label, or nil.
func CheckLabel(label string) error {
	if !store.LabelRe.MatchString(label) {
		return fmt.Errorf("invalid label %q: lowercase letters, digits and hyphens, at most %d characters, starting with a letter or digit", label, store.MaxSegment)
	}
	return nil
}

// GitOpsLabelNote answers a request to change the label of an item managed from git.
func GitOpsLabelNote(kind string) string {
	return kind + ` is managed via GitOps, so its label is changed in git: set "label" in its descriptor and the next sync moves it with its history`
}

// Relocate stores the document at from under to, changed by relabel, and removes it from from without losing a concurrent write.
func Relocate[T any](ctx context.Context, b *store.Backend, docs *store.Documents[T], from, to string, relabel func(*T)) (*T, error) {
	prefix := docs.Prefix()
	cleanup := context.WithoutCancel(ctx)
	copied := false
	undo := func() {
		if !copied {
			return
		}
		if err := docs.Delete(cleanup, to); err != nil {
			logger.Warn("an object is left behind by a failed move", logs.ObjectAttr(prefix+to), logs.MovedFromAttr(from), logs.ErrAttr(err))
		}
	}
	for range relocateAttempts {
		v, tag, err := store.GetJSON[T](ctx, b, prefix+from)
		if err != nil {
			undo()
			return nil, err
		}
		relabel(v)
		if copied {
			_, err = docs.Update(ctx, to, func(cur *T) error { *cur = *v; return nil })
		} else if err = docs.Create(ctx, to, v); errors.Is(err, store.ErrConflict) {
			return nil, ErrTaken
		}
		// A create that answered with an error may still have stored the copy, which undo then removes.
		copied = true
		if err != nil {
			undo()
			return nil, err
		}
		// Only the version that was copied is deleted; a write that landed since is copied again.
		err = b.Delete(ctx, prefix+from, tag)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			// A delete that answered with an error may still have happened: the copy goes only while the source is certainly there.
			if _, _, gerr := b.Get(cleanup, prefix+from); !errors.Is(gerr, store.ErrNotFound) {
				if gerr == nil {
					undo()
				}
				return nil, err
			}
		}
		// The object is already gone; this only drops the cached copy.
		_ = docs.Delete(cleanup, from)
		moved, _ := docs.Get(to)
		return moved, nil
	}
	undo()
	return nil, fmt.Errorf("%s kept changing while it moved: %w", from, store.ErrConflict)
}

// MoveStatus is the HTTP status that answers a failed move.
func MoveStatus(err error) int {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrBusy), errors.Is(err, ErrTaken), errors.Is(err, store.ErrConflict):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}
