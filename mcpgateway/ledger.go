package mcpgateway

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
)

const flushEvery = 10 * time.Second

type ledger struct {
	docs *store.Documents[record]
	now  func() time.Time

	mu      sync.Mutex
	pending map[string]*record
}

func openLedger(ctx context.Context, state *store.Backend) (*ledger, error) {
	l := &ledger{docs: store.NewDocuments(state, Prefix, keyRe, (*record).check), now: time.Now, pending: map[string]*record{}}
	return l, l.docs.Load(ctx)
}

func (l *ledger) learn(person string, note func(r *record, now time.Time)) {
	now := l.now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.pending[person]
	if r == nil {
		r = newRecord(person)
		l.pending[person] = r
	}
	note(r, now)
}

func (l *ledger) seen(person string, c Client) {
	l.learn(person, func(r *record, now time.Time) { r.see(c, now, now) })
}

func (l *ledger) called(person string, c Client, source string, t Tally) {
	l.learn(person, func(r *record, now time.Time) { r.count(dayOf(now), c.Name, source, t) })
}

func (l *ledger) known(person string) *record {
	r := newRecord(person)
	if stored, ok := l.docs.Get(docKey(person)); ok {
		r.add(stored)
	}
	l.mu.Lock()
	if p := l.pending[person]; p != nil {
		r.add(p)
	}
	l.mu.Unlock()
	r.forgetOld(l.now())
	return r
}

func (l *ledger) everyone() []Person {
	people := map[string]bool{}
	l.docs.Range(func(_ string, r *record) { people[r.Person] = true })
	l.mu.Lock()
	for person := range l.pending {
		people[person] = true
	}
	l.mu.Unlock()
	out := []Person{}
	for person := range people {
		if r := l.known(person); len(r.Clients) > 0 {
			out = append(out, Person{Person: person, View: r.view()})
		}
	}
	slices.SortFunc(out, func(a, b Person) int {
		return cmp.Or(b.Clients[0].LastSeen.Compare(a.Clients[0].LastSeen), cmp.Compare(a.Person, b.Person))
	})
	return out
}

func (l *ledger) flush(ctx context.Context) {
	l.mu.Lock()
	batch := slices.Collect(maps.Values(l.pending))
	clear(l.pending)
	l.mu.Unlock()
	for _, r := range batch {
		if err := l.store(ctx, r); err != nil {
			logger.Warn("what a person's clients did was not stored and is kept for the next try", logs.UserAttr(r.Person), logs.ErrAttr(err))
			l.mu.Lock()
			if newer := l.pending[r.Person]; newer != nil {
				r.add(newer)
			}
			l.pending[r.Person] = r
			l.mu.Unlock()
		}
	}
}

func (l *ledger) store(ctx context.Context, r *record) error {
	_, err := l.docs.Update(ctx, docKey(r.Person), func(cur *record) error {
		sum := newRecord(cur.Person)
		sum.add(cur)
		sum.add(r)
		sum.forgetOld(l.now())
		*cur = *sum
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		r.forgetOld(l.now())
		return l.docs.Create(ctx, docKey(r.Person), r)
	}
	return err
}

func (l *ledger) sweep(ctx context.Context) {
	var gone []string
	oldest := dayOf(l.now().AddDate(0, 0, 1-DaysKept))
	l.docs.Range(func(key string, r *record) {
		if dayOf(r.lastSeen()) < oldest {
			gone = append(gone, key)
		}
	})
	for _, key := range gone {
		if err := l.docs.Delete(ctx, key); err != nil {
			logger.Warn("the record of clients nobody uses any more was not removed", logs.ObjectAttr(Prefix+key), logs.ErrAttr(err))
		}
	}
}

// StartFlusher stores what this replica learned of people's clients until stop is closed, then once more; the returned channel closes after that.
func (g *Gateway) StartFlusher(stop <-chan struct{}) <-chan struct{} {
	return safego.Every("gateway: flush", flushEvery, stop, func() { g.ledger.flush(context.Background()) })
}

// StartRefresh keeps the records in step with what other replicas store.
func (g *Gateway) StartRefresh(ctx context.Context, every time.Duration) {
	g.ledger.docs.StartRefresh(ctx, every, nil)
}

// StartSweep removes the records of clients that were not used for DaysKept days, until ctx ends; run it on the leader only.
func (g *Gateway) StartSweep(ctx context.Context, every time.Duration) {
	safego.Tick(ctx, "gateway: sweep", every, func() { g.ledger.sweep(ctx) })
}

// Used returns the clients a person connected and what they called.
func (g *Gateway) Used(person string) View { return g.ledger.known(person).view() }

// Everyone returns everyone who connected a client, whoever used one last first.
func (g *Gateway) Everyone() []Person { return g.ledger.everyone() }
