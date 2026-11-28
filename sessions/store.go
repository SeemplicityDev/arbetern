package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/store"
)

// State layout: one record per session, its events in batches beside it, an index of thread keys,
// one index of open sessions and one of ended sessions per day, and the branches each conversation created.
const (
	Prefix         = "sessions/"
	KeyPrefix      = "session-keys/"
	branchesPrefix = "session-branches/"
	openIndex      = "session-index/open.json"
	donePrefix     = "session-index/done/"
	seenKept       = 64
)

func recordKey(id string) string { return Prefix + id + ".json" }

func eventsPrefix(id string) string { return Prefix + id + "/events/" }

func eventsKey(id string, first int64) string {
	return eventsPrefix(id) + fmt.Sprintf("%012d", first) + ".json"
}

func stateKey(id, name string) string { return Prefix + id + "/state/" + name }

func keyIndexKey(key string) string { return hashedKey(KeyPrefix, key) }

func hashedKey(prefix, key string) string {
	sum := sha256.Sum256([]byte(key))
	return prefix + hex.EncodeToString(sum[:16]) + ".json"
}

func doneKey(day string) string { return donePrefix + day + ".json" }

type keyRecord struct {
	Key     string `json:"key"`
	Session string `json:"session"`
}

// Summary is the index entry of a session.
type Summary struct {
	ID        string    `json:"id"`
	Kind      Kind      `json:"kind"`
	Key       string    `json:"key,omitempty"`
	Opener    string    `json:"opener"`
	Title     string    `json:"title,omitempty"`
	State     State     `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
}

type index struct {
	Sessions map[string]Summary `json:"sessions"`
}

func summarize(s *Session) Summary {
	return Summary{ID: s.ID, Kind: s.Kind, Key: s.Key, Opener: s.Opener.ID, Title: s.Title, State: s.State, Reason: s.Reason, CreatedAt: s.CreatedAt, EndedAt: s.EndedAt}
}

func (c *Controller) load(ctx context.Context, id string) (*Session, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	s, _, err := store.GetJSON[Session](ctx, c.b, recordKey(id))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	return s, err
}

func (c *Controller) update(ctx context.Context, id string, fn func(*Session) bool) (*Session, error) {
	for attempt := 0; attempt < 6; attempt++ {
		s, tag, err := store.GetJSON[Session](ctx, c.b, recordKey(id))
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if !fn(s) {
			return s, nil
		}
		if _, err := store.PutJSON(ctx, c.b, recordKey(id), s, store.Condition{IfMatch: tag}); err != nil {
			if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
				continue
			}
			return nil, err
		}
		return s, nil
	}
	return nil, fmt.Errorf("session %s: %w", id, store.ErrConflict)
}

func (c *Controller) indexOpen(ctx context.Context, s *Session) {
	_, err := store.Merge(ctx, c.b, openIndex, 0, func(ix *index) {
		if ix.Sessions == nil {
			ix.Sessions = map[string]Summary{}
		}
		ix.Sessions[s.ID] = summarize(s)
	})
	if err != nil {
		c.logf("index of open sessions: %v", err)
	}
}

func (c *Controller) indexDone(ctx context.Context, s *Session) {
	if _, err := store.Merge(ctx, c.b, openIndex, 0, func(ix *index) { delete(ix.Sessions, s.ID) }); err != nil {
		c.logf("index of open sessions: %v", err)
	}
	day := s.EndedAt.UTC().Format(time.DateOnly)
	_, err := store.Merge(ctx, c.b, doneKey(day), 0, func(ix *index) {
		if ix.Sessions == nil {
			ix.Sessions = map[string]Summary{}
		}
		ix.Sessions[s.ID] = summarize(s)
	})
	if err != nil {
		c.logf("index of ended sessions: %v", err)
	}
}

// ListOpen lists the sessions that have not ended, oldest first.
func (c *Controller) ListOpen(ctx context.Context) ([]Summary, error) {
	ix, _, err := store.GetJSON[index](ctx, c.b, openIndex)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sorted(ix.Sessions), nil
}

// ListEnded lists the sessions that ended on a UTC day (YYYY-MM-DD).
func (c *Controller) ListEnded(ctx context.Context, day string) ([]Summary, error) {
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return nil, fmt.Errorf("day %q: %w", day, err)
	}
	ix, _, err := store.GetJSON[index](ctx, c.b, doneKey(day))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sorted(ix.Sessions), nil
}

func sorted(m map[string]Summary) []Summary {
	out := make([]Summary, 0, len(m))
	for _, s := range m {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Events returns the stored events of a session after a sequence number, in order.
func (c *Controller) Events(ctx context.Context, id string, after int64) ([]Event, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	objs, err := c.b.List(ctx, eventsPrefix(id))
	if err != nil {
		return nil, err
	}
	var out []Event
	for i, o := range objs {
		if i+1 < len(objs) && firstSeq(objs[i+1].Key) <= after+1 {
			continue
		}
		batch, _, err := store.GetJSON[[]Event](ctx, c.b, o.Key)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range *batch {
			if e.Seq > after {
				out = append(out, e)
			}
		}
	}
	return out, nil
}

func firstSeq(key string) int64 {
	name := key[strings.LastIndexByte(key, '/')+1:]
	n, _ := strconv.ParseInt(strings.TrimSuffix(name, ".json"), 10, 64)
	return n
}
