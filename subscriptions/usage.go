package subscriptions

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
)

const flushEvery = 10 * time.Second

type pending struct {
	rec        record
	days       map[string]Tally
	answeredAt time.Time
	windows    []Window
	reportedAt time.Time
}

func (p *pending) empty() bool {
	return len(p.days) == 0 && p.answeredAt.IsZero() && p.reportedAt.IsZero()
}

func (p *pending) addTo(rec *record) {
	days := maps.Clone(rec.Days)
	if days == nil {
		days = map[string]Tally{}
	}
	for day, t := range p.days {
		sum := days[day]
		sum.add(t.Usage)
		sum.FellBack += t.FellBack
		days[day] = sum
	}
	rec.Days = days
	if p.answeredAt.After(rec.AnsweredAt) {
		rec.AnsweredAt = p.answeredAt
		if rec.Problem != nil && !rec.Problem.At.After(p.answeredAt) {
			rec.Problem = nil
		}
		// An answer is proof that the token is accepted again, but not that a limit has more to give.
		if rec.refused() && p.answeredAt.After(rec.Hold.Since) || rec.Hold != nil && !p.answeredAt.Before(rec.Hold.Until) {
			rec.Hold = nil
		}
	}
	if p.reportedAt.After(rec.ReportedAt) {
		rec.Windows, rec.ReportedAt = p.windows, p.reportedAt
	}
}

func (r *Registry) learn(rec *record, note func(p *pending, now time.Time)) {
	now := r.now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.pending[rec.key()]
	if p == nil {
		p = &pending{rec: *rec, days: map[string]Tally{}}
		r.pending[rec.key()] = p
	} else if p.rec.Pod != rec.Pod {
		p = &pending{rec: *rec, days: p.days}
		r.pending[rec.key()] = p
	}
	note(p, now)
}

func (r *Registry) answered(rec *record, u Usage, whole bool) {
	if u == (Usage{}) && !whole {
		return
	}
	u.Requests = 1
	r.learn(rec, func(p *pending, now time.Time) {
		t := p.days[dayOf(now)]
		t.add(u)
		p.days[dayOf(now)] = t
		if whole {
			p.answeredAt = now
		}
	})
}

func (r *Registry) fellBack(rec *record) {
	r.learn(rec, func(p *pending, now time.Time) {
		t := p.days[dayOf(now)]
		t.FellBack++
		p.days[dayOf(now)] = t
	})
}

// reported keeps what the provider says of the plan. A reached limit is stored at once, so that no replica asks again before it is lifted.
func (r *Registry) reported(rec *record, model string, l Limits) {
	r.learn(rec, func(p *pending, now time.Time) {
		if len(l.Windows) > 0 {
			p.windows, p.reportedAt = l.Windows, now
		}
	})
	if l.Reached == nil {
		return
	}
	now := r.now().UTC()
	hold := Hold{Reason: holdLimit, Window: l.Reached.Window, Since: now, Until: l.Reached.Until.UTC()}
	switch {
	case hold.Until.After(now):
	case l.OfModel:
		hold.Until = now.Add(paidModelHold)
	default:
		return
	}
	about := []any{logs.UserAttr(rec.Person), logs.ProviderAttr(rec.Provider), podAttr(rec.Pod), windowAttr(hold.Window), logs.UntilAttr(hold.Until.Format(time.RFC3339))}
	if l.OfModel {
		logger.Info("a subscription has no more room for a model", append(about, logs.ModelAttr(model))...)
		r.update(context.Background(), rec, func(cur *record) { cur.holdModel(model, hold.Until, now) })
		return
	}
	logger.Info("a subscription's limit is reached", about...)
	r.update(context.Background(), rec, func(cur *record) { cur.Hold = &hold })
}

func (r *Registry) withPending(rec *record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.pending[rec.key()]; p != nil && p.rec.Pod == rec.Pod {
		p.addTo(rec)
	}
}

// StartFlusher stores what this replica learned of the subscriptions until stop is closed, then once more; the returned channel closes after that.
func (r *Registry) StartFlusher(stop <-chan struct{}) <-chan struct{} {
	return safego.Every("subscriptions: flush", flushEvery, stop, func() { r.flush(context.Background()) })
}

func (r *Registry) flush(ctx context.Context) {
	r.mu.Lock()
	batch := slices.Collect(maps.Values(r.pending))
	clear(r.pending)
	r.mu.Unlock()
	for _, p := range batch {
		if p.empty() {
			continue
		}
		_, err := r.docs.Update(ctx, p.rec.key(), func(cur *record) error {
			// A replaced token starts a pod of its own, but the days are its person's.
			next := *p
			if cur.Pod != p.rec.Pod {
				next.answeredAt, next.reportedAt = time.Time{}, time.Time{}
			}
			next.addTo(cur)
			cur.forgetOldDays(r.now())
			return nil
		})
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			logger.Warn("a subscription's usage was not stored and is kept for the next try", podAttr(p.rec.Pod), logs.ErrAttr(err))
			r.putBack(p)
		}
	}
}

func (r *Registry) putBack(p *pending) {
	r.mu.Lock()
	defer r.mu.Unlock()
	newer := r.pending[p.rec.key()]
	if newer == nil {
		r.pending[p.rec.key()] = p
		return
	}
	for day, t := range p.days {
		sum := newer.days[day]
		sum.add(t.Usage)
		sum.FellBack += t.FellBack
		newer.days[day] = sum
	}
	if newer.rec.Pod != p.rec.Pod {
		return
	}
	if newer.answeredAt.IsZero() {
		newer.answeredAt = p.answeredAt
	}
	if newer.reportedAt.IsZero() {
		newer.windows, newer.reportedAt = p.windows, p.reportedAt
	}
}
