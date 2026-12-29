package gitopssync

import (
	"context"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

// statusStale is how long a stored "running" status is believed before it is assumed to come from a crashed reconcile.
const statusStale = 10 * time.Minute

type storedStatus struct {
	Status
	UpdatedAt time.Time `json:"updated_at"`
}

func statusKey(kind string) string { return "gitops/" + kind + ".json" }

// PersistStatus shares a syncer's status through the bucket, since only
// the scheduling replica runs the reconcile loop.
func PersistStatus(b *store.Backend, kind string) func(Status) {
	return func(st Status) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := store.PutJSON(ctx, b, statusKey(kind), storedStatus{Status: st, UpdatedAt: time.Now().UTC()}, store.Condition{}); err != nil {
			statusLogger.Warn("the sync status was not stored", logs.KindAttr(kind), logs.ErrAttr(err))
		}
	}
}

// SharedStatus serves the status stored by whichever replica last
// reconciled, falling back to this replica's own view.
func SharedStatus(b *store.Backend, kind string, local func() any) func() any {
	return func() any {
		own := local()
		if own == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, _, err := store.GetJSON[storedStatus](ctx, b, statusKey(kind))
		if err != nil {
			return own
		}
		if st.Running && time.Since(st.UpdatedAt) > statusStale {
			st.Running = false
		}
		return st.Status
	}
}

// Open builds the syncer of a kind and shares its status; nil when no repository is set, or it cannot be read.
func Open(b *store.Backend, gh *github.Client, kindPlural string, settings Config, build func(Config) (*Syncer, error)) *Syncer {
	if settings.Repo == "" {
		return nil
	}
	if gh == nil {
		statusLogger.Warn("a GitOps repository is set but GitHub access is not, so nothing is synced from git", logs.KindAttr(kindPlural))
		return nil
	}
	s, err := build(settings)
	if err != nil {
		statusLogger.Warn("a sync could not be set up", logs.KindAttr(kindPlural), logs.ErrAttr(err))
		return nil
	}
	s.OnStatus(PersistStatus(b, kindPlural))
	return s
}
