package subscriptions

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/tokenhash"
)

const statusTimeout = 5 * time.Second

// Config is what a Registry is made of.
type Config struct {
	State     *store.Backend
	Pods      Pods
	Providers []Provider
	// Max is how many subscriptions may be connected at once, each with an always-on pod.
	Max int
}

// Registry holds every connected subscription and puts model calls to them.
type Registry struct {
	pods      Pods
	docs      *store.Documents[record]
	providers []Provider
	max       int
	now       func() time.Time

	mu       sync.Mutex
	pauses   map[string]time.Time
	pending  map[string]*pending
	checking map[string]bool
}

// New returns a registry with what the state bucket holds.
func New(ctx context.Context, c Config) (*Registry, error) {
	r := &Registry{
		pods: c.Pods, providers: c.Providers, max: c.Max, now: time.Now,
		docs:   store.NewDocuments(c.State, Prefix, keyRe, (*record).check),
		pauses: map[string]time.Time{}, pending: map[string]*pending{}, checking: map[string]bool{},
	}
	return r, r.docs.Load(ctx)
}

// Count is how many subscriptions are connected.
func (r *Registry) Count() int { return r.docs.Len() }

// Max is how many subscriptions may be connected at once.
func (r *Registry) Max() int { return r.max }

// StartRefresh keeps the registry in step with what other replicas store.
func (r *Registry) StartRefresh(ctx context.Context, every time.Duration) {
	r.docs.StartRefresh(ctx, every, nil)
}

// CatchUp reads what other replicas stored.
func (r *Registry) CatchUp(ctx context.Context) error { return r.docs.CatchUp(ctx) }

// Providers lists the providers a subscription can be connected to.
func (r *Registry) Providers() []Info {
	out := make([]Info, len(r.providers))
	for i, p := range r.providers {
		out[i] = p.Info()
	}
	return out
}

func (r *Registry) provider(id string) Provider {
	for _, p := range r.providers {
		if p.Info().ID == id {
			return p
		}
	}
	return nil
}

// List returns a person's subscriptions, in the order of Providers.
func (r *Registry) List(ctx context.Context, person string) []View {
	views := []View{}
	for _, p := range r.providers {
		if rec, ok := r.docs.Get(docKey(person, p.Info().ID)); ok {
			views = append(views, r.viewOf(ctx, rec))
		}
	}
	return views
}

// Everyone returns every person's subscriptions, the one connected last first.
func (r *Registry) Everyone(ctx context.Context) []Held {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	pods, err := r.pods.List(ctx)
	if err != nil {
		logger.Warn("the state of the subscriptions' pods is not known", logs.ErrAttr(err))
	}
	ready := map[string]bool{}
	for _, pod := range pods {
		ready[pod.Name] = pod.Ready
	}
	held := []Held{}
	var asked []*record
	r.docs.Range(func(_ string, rec *record) { asked = append(asked, rec) })
	slices.SortFunc(asked, func(a, b *record) int {
		return cmp.Or(b.ConnectedAt.Compare(a.ConnectedAt), cmp.Compare(a.key(), b.key()))
	})
	for _, rec := range asked {
		h := Held{Person: rec.Person, Pod: rec.Pod}
		// Only a pod that is not ready is asked for by itself, for the reason.
		if err != nil || ready[rec.Pod] {
			r.withPending(rec)
			h.View = rec.view(PodStatus{Present: true, Ready: true}, r.now())
		} else {
			h.View = r.viewOf(ctx, rec)
		}
		held = append(held, h)
	}
	return held
}

func (r *Registry) viewOf(ctx context.Context, rec *record) View {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	pod, err := r.pods.Status(ctx, rec.Pod)
	if err != nil {
		logger.Warn("the state of a subscription's pod is not known", podAttr(rec.Pod), logs.ErrAttr(err))
		pod = PodStatus{Present: true, Ready: true}
	}
	r.withPending(rec)
	return rec.view(pod, r.now())
}

// Connect starts a pod with a person's token, in place of the one they had at the provider.
func (r *Registry) Connect(ctx context.Context, person, provider, pasted string) (View, error) {
	p := r.provider(provider)
	switch {
	case p == nil:
		return View{}, ErrProvider
	case !personRe.MatchString(person):
		return View{}, fmt.Errorf("subscriptions: %q is not a person", person)
	}
	token, err := p.Token(pasted)
	if err != nil {
		return View{}, err
	}
	rec := &record{Person: person, Provider: provider, TokenHash: tokenhash.Sum(token), ConnectedAt: r.now().UTC()}
	if err := r.admit(ctx, rec); err != nil {
		return View{}, err
	}
	if rec.Pod, err = newPodName(); err != nil {
		return View{}, err
	}
	if err := r.pods.Start(ctx, rec.Pod, provider, token); err != nil {
		return View{}, fmt.Errorf("start the subscription's pod: %w", err)
	}
	replaced, err := r.save(ctx, rec)
	if err != nil {
		r.stop(ctx, rec.Pod)
		return View{}, fmt.Errorf("store the subscription: %w", err)
	}
	if replaced != "" {
		r.stop(ctx, replaced)
	}
	logger.Info("subscription connected", logs.UserAttr(person), logs.ProviderAttr(provider), podAttr(rec.Pod))
	return r.viewOf(ctx, rec), nil
}

func (r *Registry) admit(ctx context.Context, rec *record) error {
	if err := r.docs.CatchUp(ctx); err != nil {
		return fmt.Errorf("read the connected subscriptions: %w", err)
	}
	others, taken := 0, false
	r.docs.Range(func(key string, o *record) {
		if key != rec.key() && !o.Gone {
			others++
		}
		taken = taken || o.TokenHash == rec.TokenHash && o.Person != rec.Person
	})
	switch {
	case taken:
		return ErrTaken
	case others >= r.max:
		return ErrFull
	}
	return nil
}

// save stores a new connection over the one it replaces, whose usage it keeps, and returns the pod that one ran in.
func (r *Registry) save(ctx context.Context, rec *record) (replaced string, err error) {
	err = r.docs.Create(ctx, rec.key(), rec)
	if !errors.Is(err, store.ErrConflict) {
		return "", err
	}
	stored, err := r.docs.Update(ctx, rec.key(), func(cur *record) error {
		replaced = cur.Pod
		next := *rec
		next.Days = cur.Days
		*cur = next
		return nil
	})
	if err == nil {
		*rec = *stored
	}
	return replaced, err
}

func (r *Registry) stop(ctx context.Context, pod string) {
	if err := r.pods.Stop(context.WithoutCancel(ctx), pod); err != nil {
		logger.Error("the pod of a subscription that is no longer used was not removed; the next sweep tries again", podAttr(pod), logs.ErrAttr(err))
	}
}

// Disconnect removes a person's subscription, its pod and its token first.
func (r *Registry) Disconnect(ctx context.Context, person, provider string) error {
	rec, err := r.docs.Find(ctx, docKey(person, provider))
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ErrNotConnected
	case err != nil:
		return fmt.Errorf("read the subscription: %w", err)
	}
	if err := r.pods.Stop(ctx, rec.Pod); err != nil {
		return fmt.Errorf("remove the subscription's pod: %w", err)
	}
	if err := r.docs.Delete(ctx, rec.key()); err != nil {
		return fmt.Errorf("remove the subscription: %w", err)
	}
	r.mu.Lock()
	delete(r.pending, rec.key())
	r.mu.Unlock()
	logger.Info("subscription disconnected", logs.UserAttr(person), logs.ProviderAttr(provider), podAttr(rec.Pod))
	return nil
}

func newPodName() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return PodPrefix + hex.EncodeToString(b), nil
}

const (
	orphanAge    = 10 * time.Minute
	checkTimeout = 3 * time.Minute
	checkPause   = 5 * time.Minute
	sweepTimeout = 2 * time.Minute
)

// StartKeeper keeps every subscription's pod as the deployment describes it and checks new tokens, until ctx ends; run it on the leader only.
func (r *Registry) StartKeeper(ctx context.Context, every time.Duration) {
	safego.Tick(ctx, "subscriptions: keep", every, func() {
		for _, rec := range r.keep(ctx) {
			safego.Go("subscriptions: check", func() { r.checkToken(ctx, &rec) })
		}
	})
}

func (r *Registry) keep(ctx context.Context) (unchecked []record) {
	ctx, cancel := context.WithTimeout(ctx, sweepTimeout)
	defer cancel()
	// Listed before the records are read: a pod whose record is stored meanwhile is then never taken for one nobody uses.
	pods, err := r.pods.List(ctx)
	if err == nil {
		err = r.docs.CatchUp(ctx)
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			logger.Warn("subscriptions could not be looked after this time", logs.ErrAttr(err))
		}
		return nil
	}
	used := map[string]record{}
	r.docs.Range(func(_ string, rec *record) { used[rec.Pod] = *rec })
	r.noteGone(ctx, used, pods)
	for _, pod := range pods {
		rec, ok := used[pod.Name]
		switch {
		case !ok && r.now().Sub(pod.CreatedAt) > orphanAge:
			logger.Info("removing a pod that no subscription uses", podAttr(pod.Name))
			r.stop(ctx, pod.Name)
		case ok && !pod.Current:
			if err := r.pods.Renew(ctx, pod.Name, rec.Provider); err != nil {
				logger.Warn("a subscription's pod was not brought up to date", podAttr(pod.Name), logs.ErrAttr(err))
				continue
			}
			logger.Info("subscription's pod brought up to date", podAttr(pod.Name))
		case ok && !rec.checked() && !rec.refused() && !rec.held(r.now()) && !r.paused(checkKey(&rec)):
			unchecked = append(unchecked, rec)
		}
	}
	return unchecked
}

// noteGone marks the subscriptions whose pod an administrator removed, which then serve nobody and take no one's place.
func (r *Registry) noteGone(ctx context.Context, used map[string]record, pods []PodRef) {
	for name, rec := range used {
		exists := slices.ContainsFunc(pods, func(p PodRef) bool { return p.Name == name })
		// A pod that was started since the list was read is not in it.
		gone := !exists && r.now().Sub(rec.ConnectedAt) > orphanAge
		if gone != rec.Gone {
			r.update(ctx, &rec, func(cur *record) { cur.Gone = gone })
		}
	}
}

func (r *Registry) beginCheck(pod string) (begun bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.checking[pod] {
		return false
	}
	r.checking[pod] = true
	return true
}

func (r *Registry) endCheck(pod string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.checking, pod)
}

func checkKey(rec *record) string { return rec.Pod + " check" }

// checkToken makes the smallest call there is: a token serves sessions only once the provider has answered it.
func (r *Registry) checkToken(ctx context.Context, rec *record) {
	p := r.provider(rec.Provider)
	if p == nil || !r.beginCheck(rec.Pod) {
		return
	}
	defer r.endCheck(rec.Pod)
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if pod, err := r.pods.Status(ctx, rec.Pod); err != nil || !pod.Ready {
		return
	}
	call := p.Check()
	answer, failure := r.ask(ctx, rec, p, call)
	if failure != nil {
		r.settle(ctx, rec, call, failure)
	} else {
		failure = answer.finish()
	}
	if failure == nil {
		logger.Info("subscription ready", logs.UserAttr(rec.Person), logs.ProviderAttr(rec.Provider), podAttr(rec.Pod))
		r.flush(ctx)
		return
	}
	logger.Warn("the first call to a subscription failed", logs.UserAttr(rec.Person), logs.ProviderAttr(rec.Provider), podAttr(rec.Pod), logs.ReasonAttr(failure.Detail))
	r.pause(checkKey(rec), r.now().Add(checkPause))
}

// update changes the stored record, unless another pod has taken its place.
func (r *Registry) update(ctx context.Context, rec *record, change func(cur *record)) {
	_, err := r.docs.Update(context.WithoutCancel(ctx), rec.key(), func(cur *record) error {
		if cur.Pod != rec.Pod {
			return errReplaced
		}
		change(cur)
		return nil
	})
	if err != nil && !errors.Is(err, errReplaced) && !errors.Is(err, store.ErrNotFound) {
		logger.Error("what is known of a subscription was not stored", podAttr(rec.Pod), logs.ErrAttr(err))
	}
}

var errReplaced = errors.New("the subscription runs in another pod now")

// Serves reports whether a person's own subscription would take a call to a model right now.
func (r *Registry) Serves(person, api, model string) bool {
	rec, _ := r.serving(person, api, model)
	return rec != nil && !rec.heldFor(model, r.now()) && !r.paused(rec.Pod)
}

func (r *Registry) serving(person, api, model string) (*record, Provider) {
	for _, p := range r.providers {
		if !p.Serves(api, model) {
			continue
		}
		if rec, ok := r.docs.Get(docKey(person, p.Info().ID)); ok && rec.checked() && !rec.Gone {
			return rec, p
		}
	}
	return nil, nil
}

// latest is a record as it is stored: another replica may have learned a moment ago that a limit is reached.
func (r *Registry) latest(ctx context.Context, rec *record) *record {
	stored, err := r.docs.Reload(ctx, rec.key())
	switch {
	case err == nil && stored.checked() && !stored.Gone:
		return stored
	case err == nil, errors.Is(err, store.ErrNotFound):
		return nil
	}
	return rec
}

func (r *Registry) paused(keys ...string) bool {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(keys, func(k string) bool { return now.Before(r.pauses[k]) })
}

func (r *Registry) pause(key string, until time.Time) {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, at := range r.pauses {
		if !now.Before(at) {
			delete(r.pauses, k)
		}
	}
	r.pauses[key] = until
}
