// Package pullstats keeps a ledger of every pull request arbetern opened, so
// that how many are opened, merged and closed, for whom and how fast can be
// reviewed over any window.
//
// Data lives under Prefix in the state bucket: one object per calendar month
// (YYYY-MM.json) with the pull requests opened in it, and sync.json with how
// far the ledger follows GitHub. One replica reads what changed on GitHub
// every few hours; every replica answers from its own copy of the ledger, so
// no page view waits for GitHub.
package pullstats

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/window"
)

// Prefix is the object prefix the ledger is stored under.
const Prefix = "pulls/"

const (
	syncKey = Prefix + "sync.json"
	// syncOverlap is read again by every sync, for changes GitHub's search index showed late.
	syncOverlap = 24 * time.Hour
	syncTimeout = 15 * time.Minute
	dueCheck    = time.Minute
	retryAfter  = 5 * time.Minute
)

var monthRe = regexp.MustCompile(`^\d{4}-\d{2}\.json$`)

// Lister reads arbetern's pull requests from GitHub.
type Lister interface {
	ListAuthoredPullRequests(ctx context.Context, since time.Time) ([]github.AuthoredPR, error)
}

// month is the persisted shape of one calendar month; pull requests are keyed by their GitHub node id.
type month struct {
	Pulls map[string]*github.AuthoredPR `json:"pulls"`
}

type syncState struct {
	// SyncedAt is when the last complete sync began: every change before it is in the ledger.
	SyncedAt time.Time `json:"synced_at,omitzero"`
	TriedAt  time.Time `json:"tried_at,omitzero"`
	Error    string    `json:"error,omitempty"`
}

// Store is the ledger. Safe for concurrent use.
type Store struct {
	b     *store.Backend
	gh    Lister
	every time.Duration
	docs  *store.Documents[month]

	mu      sync.RWMutex
	state   syncState
	tag     string
	resolve func(github.AutomatedPR) string
}

// New loads the ledger from b, to be synced from gh at every interval; a nil gh serves no figures.
func New(ctx context.Context, b *store.Backend, gh Lister, every time.Duration) (*Store, error) {
	s := &Store{b: b, gh: gh, every: every, docs: store.NewDocuments[month](b, Prefix, monthRe, nil)}
	if err := s.docs.Load(ctx); err != nil {
		return nil, fmt.Errorf("load pull requests: %w", err)
	}
	if err := s.refreshState(ctx); err != nil {
		return nil, fmt.Errorf("load pull requests: %w", err)
	}
	return s, nil
}

// SetNameResolver installs a lookup for the current name of what a pull request was opened for.
func (s *Store) SetNameResolver(fn func(pr github.AutomatedPR) string) {
	s.mu.Lock()
	s.resolve = fn
	s.mu.Unlock()
}

// Count is the number of pull requests in the ledger.
func (s *Store) Count() (n int) {
	s.docs.Range(func(_ string, m *month) { n += len(m.Pulls) })
	return n
}

// StartSync keeps the ledger in step with GitHub until ctx ends, on the interval since the last sync of any replica.
func (s *Store) StartSync(ctx context.Context) {
	if s.gh == nil {
		return
	}
	safego.Tick(ctx, "pullstats: sync", dueCheck, func() {
		if !s.due(time.Now()) {
			return
		}
		if err := s.Sync(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("pull requests not synced", logs.ErrAttr(err))
		}
	})
}

func (s *Store) due(now time.Time) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return now.Sub(s.state.SyncedAt) >= s.every && now.Sub(s.state.TriedAt) >= retryAfter
}

// Sync reads what changed on GitHub since the last complete sync into the ledger, or everything when there was none.
func (s *Store) Sync(ctx context.Context) error {
	work, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	began := time.Now().UTC()
	s.mu.Lock()
	s.state.TriedAt = began
	next := s.state
	s.mu.Unlock()

	err := s.pull(work, next.SyncedAt)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	next.Error = ""
	if err != nil {
		next.Error = github.APIMessage(err)
	} else {
		next.SyncedAt = began
	}
	tag, putErr := store.PutJSON(ctx, s.b, syncKey, next, store.Condition{})
	if putErr != nil {
		return errors.Join(err, putErr)
	}
	s.mu.Lock()
	s.state, s.tag = next, tag
	s.mu.Unlock()
	return err
}

func (s *Store) pull(ctx context.Context, since time.Time) error {
	if !since.IsZero() {
		since = since.Add(-syncOverlap)
	}
	listed, err := s.gh.ListAuthoredPullRequests(ctx, since)
	if err != nil {
		return err
	}
	changed := map[string][]*github.AuthoredPR{}
	n := 0
	for i := range listed {
		pr := &listed[i]
		key := window.Month(pr.CreatedAt) + ".json"
		if m, ok := s.docs.Get(key); ok && m.Pulls[pr.ID] != nil && m.Pulls[pr.ID].UpdatedAt.Equal(pr.UpdatedAt) {
			continue
		}
		changed[key] = append(changed[key], pr)
		n++
	}
	for key, prs := range changed {
		if _, err := store.Merge(ctx, s.b, Prefix+key, store.DefaultMergeAttempts, func(m *month) {
			if m.Pulls == nil {
				m.Pulls = map[string]*github.AuthoredPR{}
			}
			for _, pr := range prs {
				m.Pulls[pr.ID] = pr
			}
		}); err != nil {
			return err
		}
	}
	if n > 0 {
		logger.Info("pull requests new or changed", logs.CountAttr(n))
	}
	_, err = s.docs.Refresh(ctx)
	return err
}

// Refresh picks up what the syncing replica wrote.
func (s *Store) Refresh(ctx context.Context) error {
	if _, err := s.docs.Refresh(ctx); err != nil {
		return err
	}
	return s.refreshState(ctx)
}

func (s *Store) refreshState(ctx context.Context) error {
	s.mu.RLock()
	have := s.tag
	s.mu.RUnlock()
	state, tag, err := store.GetChangedJSON[syncState](ctx, s.b, syncKey, have)
	switch {
	case errors.Is(err, store.ErrNotFound) && have != "":
		// The ledger was deleted to have all of it read again.
		state = &syncState{}
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrNotModified):
		return nil
	case err != nil:
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tag == have {
		s.state, s.tag = *state, tag
	}
	return nil
}

// StartRefresh reconciles with the bucket every interval until ctx ends.
func (s *Store) StartRefresh(ctx context.Context, interval time.Duration) {
	safego.Tick(ctx, "pullstats: refresh", interval, func() {
		if err := s.Refresh(ctx); err != nil {
			logger.Warn("pull request ledger not refreshed", logs.ErrAttr(err))
		}
	})
}
