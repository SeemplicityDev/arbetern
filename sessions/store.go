package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

// State layout: one record per session, its events in batches and its inference records beside it, an index of thread
// keys, one index of open sessions and one of ended sessions per day, the branches each conversation created, the sessions
// of each Slack thread, and a marker under each person for every confirmation that waits for them.
const (
	Prefix         = "sessions/"
	KeyPrefix      = "session-keys/"
	branchesPrefix = "session-branches/"
	threadsPrefix  = "session-threads/"
	askedPrefix    = "session-asked/"
	openIndex      = "session-index/open.json"
	donePrefix     = "session-index/done/"
	seenKept       = 64
	maxInferences  = 100
	batchesAtOnce  = 32

	// The usage, the events and the polls of a session are written side by side, so one write can lose many rounds.
	updateAttempts = 20
	updateBackoff  = 20 * time.Millisecond
)

func recordKey(id string) string { return Prefix + id + ".json" }

func eventsPrefix(id string) string { return Prefix + id + "/events/" }

func eventsKey(id string, first int64) string {
	return eventsPrefix(id) + fmt.Sprintf("%012d", first) + ".json"
}

func stateKey(id, name string) string { return Prefix + id + "/state/" + name }

func inferencePrefix(id string) string { return Prefix + id + "/inference/" }

func inferenceKey(id string, at time.Time, name string) string {
	return inferencePrefix(id) + fmt.Sprintf("%019d-%s", at.UnixNano(), name) + ".json"
}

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
	ID         string       `json:"id"`
	Kind       Kind         `json:"kind"`
	Key        string       `json:"key,omitempty"`
	Opener     string       `json:"opener"`
	OpenerName string       `json:"opener_name,omitempty"`
	Title      string       `json:"title,omitempty"`
	State      State        `json:"state"`
	Reason     string       `json:"reason,omitempty"`
	Share      []ShareEntry `json:"share,omitempty"`
	CreatedAt  time.Time    `json:"created_at"`
	EndedAt    time.Time    `json:"ended_at,omitzero"`
}

type index struct {
	Sessions map[string]Summary `json:"sessions"`
}

func summarize(s *Session) Summary {
	return Summary{
		ID: s.ID, Kind: s.Kind, Key: s.Key, Opener: s.Opener.ID, OpenerName: s.Opener.Name, Title: s.Title, State: s.State, Reason: s.Reason,
		Share: s.Share, CreatedAt: s.CreatedAt, EndedAt: s.EndedAt,
	}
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
	for attempt := range updateAttempts {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(rand.N(time.Duration(attempt) * updateBackoff)):
			}
		}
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
	_, err := store.Merge(ctx, c.b, openIndex, recordAttempts, func(ix *index) {
		if ix.Sessions == nil {
			ix.Sessions = map[string]Summary{}
		}
		ix.Sessions[s.ID] = summarize(s)
	})
	if err != nil {
		logger.Error("index of open sessions not updated", logs.SessionAttr(s.ID), logs.ErrAttr(err))
	}
}

func (c *Controller) indexDone(ctx context.Context, s *Session) {
	day := s.EndedAt.UTC().Format(time.DateOnly)
	// Written first: a session that did not reach it stays among the open ones, where the reaper tries again.
	_, err := store.Merge(ctx, c.b, doneKey(day), recordAttempts, func(ix *index) {
		if ix.Sessions == nil {
			ix.Sessions = map[string]Summary{}
		}
		ix.Sessions[s.ID] = summarize(s)
	})
	if err != nil {
		logger.Error("index of ended sessions not updated", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		return
	}
	if _, err := store.Merge(ctx, c.b, openIndex, recordAttempts, func(ix *index) { delete(ix.Sessions, s.ID) }); err != nil {
		logger.Error("index of open sessions not updated", logs.SessionAttr(s.ID), logs.ErrAttr(err))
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

// Newest lists the sessions that match, the newest first and at most most: open ones and those that ended in the last days.
func (c *Controller) Newest(ctx context.Context, days, most int, match func(Summary) bool) ([]Summary, error) {
	var out []Summary
	take := func(list []Summary) {
		for _, s := range slices.Backward(list) {
			if len(out) < most && match(s) {
				out = append(out, s)
			}
		}
	}
	open, err := c.ListOpen(ctx)
	if err != nil {
		return nil, err
	}
	take(open)
	today := c.now().UTC()
	for ago := 0; ago < days && len(out) < most; ago++ {
		ended, err := c.ListEnded(ctx, today.AddDate(0, 0, -ago).Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		take(ended)
	}
	return out, nil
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
	return c.EventsUpTo(ctx, id, after, 0)
}

// EventsUpTo is Events that stops reading once it has at least most of them; zero reads them all.
func (c *Controller) EventsUpTo(ctx context.Context, id string, after int64, most int) ([]Event, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	objs, err := c.b.List(ctx, eventsPrefix(id))
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(objs))
	for i, o := range objs {
		if i+1 == len(objs) || firstSeq(objs[i+1].Key) > after+1 {
			keys = append(keys, o.Key)
		}
	}
	atOnce := max(len(keys), 1)
	if most > 0 {
		atOnce = batchesAtOnce
	}
	var out []Event
	for some := range slices.Chunk(keys, atOnce) {
		batches, err := store.GetEach(ctx, c.b, some, decodeJSON[[]Event])
		if err != nil {
			return nil, err
		}
		for _, batch := range batches {
			if batch == nil {
				continue
			}
			for _, e := range *batch {
				if e.Seq > after {
					out = append(out, e)
				}
			}
		}
		if most > 0 && len(out) >= most {
			break
		}
	}
	return out, nil
}

func decodeJSON[T any](body []byte) (*T, error) {
	v := new(T)
	return v, json.Unmarshal(body, v)
}

// AddInference stores one inference record of a session, without its text when it is marked Withheld or the session withholds.
func (c *Controller) AddInference(ctx context.Context, id string, in Inference) error {
	cur, err := c.load(ctx, id)
	if err != nil {
		return err
	}
	if in.Withheld || cur.Withholds() {
		in = in.withheld()
	}
	if in.At.IsZero() {
		in.At = c.now().UTC()
	}
	name, err := store.NewID()
	if err != nil {
		return err
	}
	in.ID = ""
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if _, err := c.b.Put(ctx, inferenceKey(id, in.At, name), body, "application/json", store.Condition{IfNoneMatch: true}); err != nil {
		return err
	}
	_, err = c.update(ctx, id, func(s *Session) bool {
		s.Inferences++
		return true
	})
	return err
}

// Inferences returns the newest inference records of a session, oldest first.
func (c *Controller) Inferences(ctx context.Context, id string) ([]Inference, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	objs, err := c.b.List(ctx, inferencePrefix(id))
	if err != nil {
		return nil, err
	}
	slices.SortFunc(objs, func(a, b store.Object) int { return strings.Compare(a.Key, b.Key) })
	objs = objs[max(0, len(objs)-maxInferences):]
	stored, err := store.GetEach(ctx, c.b, keysOf(objs), decodeJSON[Inference])
	if err != nil {
		return nil, err
	}
	out := make([]Inference, 0, len(stored))
	for i, in := range stored {
		if in == nil {
			continue
		}
		in.ID = strings.TrimSuffix(path.Base(objs[i].Key), ".json")
		out = append(out, *in)
	}
	return out, nil
}

func keysOf(objs []store.Object) []string {
	keys := make([]string, len(objs))
	for i, o := range objs {
		keys[i] = o.Key
	}
	return keys
}

func firstSeq(key string) int64 {
	name := key[strings.LastIndexByte(key, '/')+1:]
	n, _ := strconv.ParseInt(strings.TrimSuffix(name, ".json"), 10, 64)
	return n
}
