package sessions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/tokenhash"
)

const (
	pollTick      = 2 * time.Second
	seenEvery     = 30 * time.Second
	relayClaimTTL = 45 * time.Second
	closingGrace  = 2 * time.Minute
	lostAfter     = 3 * time.Minute
)

// Config bounds what sessions may use.
type Config struct {
	IdleTimeout   time.Duration
	MaxLifetime   time.Duration
	StartDeadline time.Duration
	// StartGrace is how long past StartDeadline a session may still start while its pod exists and has not failed:
	// a new node and a first image pull take minutes, and ending the session then would fail work about to run.
	StartGrace   time.Duration
	PollWait     time.Duration
	MaxOpen      int
	MaxPerPerson int
	MaxSteps     int
	// MaxTokens bounds what one session spends at the model, cached input included; zero is no limit.
	MaxTokens int64
	// MaxContext is how many tokens a conversation may hold before it is summarised; zero is as many as the model takes.
	MaxContext int
	// MaxSubagents is how many subagents a turn may run at once, whatever it asks for; zero turns them off.
	MaxSubagents int
	// MaxAttachmentBytes is the largest file a session may hand over; zero turns attachments off.
	MaxAttachmentBytes int64
	// AttachmentRetention is how long a handed-over file is kept.
	AttachmentRetention time.Duration
}

func (c Config) withDefaults() Config {
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&c.IdleTimeout, 30*time.Minute)
	def(&c.MaxLifetime, 8*time.Hour)
	def(&c.StartDeadline, 2*time.Minute)
	def(&c.StartGrace, 8*time.Minute)
	def(&c.PollWait, 25*time.Second)
	def(&c.AttachmentRetention, DefaultAttachmentRetention)
	if c.MaxOpen <= 0 {
		c.MaxOpen = 40
	}
	if c.MaxPerPerson <= 0 {
		c.MaxPerPerson = 4
	}
	if c.MaxSteps <= 0 {
		c.MaxSteps = 200
	}
	return c
}

// Controller owns the session records: it opens sessions, feeds them prompts and takes their events.
type Controller struct {
	b      *store.Backend
	runner Runner
	cfg    Config
	now    func() time.Time

	mu     sync.Mutex
	hooks  map[Kind]Hooks
	wakers map[string]chan struct{}

	draining  chan struct{}
	drainOnce sync.Once
}

// NewController returns a controller over the state bucket that starts sessions with r.
func NewController(b *store.Backend, r Runner, cfg Config) *Controller {
	return &Controller{b: b, runner: r, cfg: cfg.withDefaults(), now: time.Now, hooks: map[Kind]Hooks{}, wakers: map[string]chan struct{}{}, draining: make(chan struct{})}
}

// Draining is closed once Drain has been called.
func (c *Controller) Draining() <-chan struct{} { return c.draining }

// Drain makes waiting polls answer at once and later ones not wait, so a replica can stop without holding its long polls open.
func (c *Controller) Drain() {
	c.drainOnce.Do(func() { close(c.draining) })
}

// Config returns the limits in effect.
func (c *Controller) Config() Config { return c.cfg }

// Register sets the hooks of one kind of session.
func (c *Controller) Register(k Kind, h Hooks) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hooks[k] = h
}

// Hooks returns the hooks registered for one kind of session.
func (c *Controller) Hooks(k Kind) Hooks {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hooks[k]
}

func (c *Controller) waiter(id string) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := c.wakers[id]
	if ch == nil {
		ch = make(chan struct{})
		c.wakers[id] = ch
	}
	return ch
}

func (c *Controller) wake(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.wakers[id]; ch != nil {
		close(ch)
		delete(c.wakers, id)
	}
}

// Spec describes a session to open.
type Spec struct {
	Kind     Kind
	Key      string
	Source   origin.Source
	Opener   access.Principal
	Ceiling  access.Grant
	Channel  string
	ThreadTS string
	Title    string
	Ref      map[string]string
	// Viewers, when set, limit who besides its opener and state viewers may see the session.
	Viewers []string
	Harness *Harness
	First   *Prompt
	// Reserve stores the session without starting its pod; Launch starts it once its harness is known.
	Reserve bool
	// HarnessWait holds the pod back until SetHarness is called or the wait runs out, whichever is first.
	HarnessWait time.Duration
	IdleTimeout time.Duration
	MaxLifetime time.Duration
	// MaxSteps replaces Config.MaxSteps for this session when it is positive.
	MaxSteps int
}

// Open starts a session. While an open session already holds spec.Key that session is returned and created is false.
func (c *Controller) Open(ctx context.Context, spec Spec) (s *Session, created bool, err error) {
	if spec.Harness == nil && !spec.Reserve {
		return nil, false, errors.New("sessions: a session needs a harness")
	}
	if spec.Key != "" {
		if holder, err := c.Find(ctx, spec.Key); err != nil || holder != nil {
			return holder, false, err
		}
	}
	if err := c.capacity(ctx, spec.Opener); err != nil {
		return nil, false, err
	}
	id, token, err := NewCredentials()
	if err != nil {
		return nil, false, err
	}
	now := c.now().UTC()
	idle, life := spec.IdleTimeout, spec.MaxLifetime
	if idle <= 0 {
		idle = c.cfg.IdleTimeout
	}
	if life <= 0 {
		life = c.cfg.MaxLifetime
	}
	s = &Session{
		ID: id, Kind: spec.Kind, Key: spec.Key, Source: spec.Source, Opener: spec.Opener, Ceiling: spec.Ceiling,
		Channel: spec.Channel, ThreadTS: spec.ThreadTS, Title: spec.Title, Ref: spec.Ref, Viewers: spec.Viewers, Harness: spec.Harness,
		State: Starting, TokenHash: HashToken(token), CreatedAt: now, ActiveAt: now,
		StartBy: now.Add(c.cfg.StartDeadline), ExpiresAt: now.Add(life), IdleSeconds: int(idle.Seconds()), MaxSteps: max(spec.MaxSteps, 0),
	}
	if spec.HarnessWait > 0 {
		s.HarnessBy = now.Add(spec.HarnessWait)
	}
	if spec.First != nil {
		first := *spec.First
		if first.At.IsZero() {
			first.At = now
		}
		s.Pending = []Prompt{first}
	}
	if _, err := store.PutJSON(ctx, c.b, recordKey(id), s, store.Condition{IfNoneMatch: true}); err != nil {
		return nil, false, fmt.Errorf("sessions: write %s: %w", id, err)
	}
	if spec.Key != "" {
		// The key is claimed only once the record exists: a claim whose session cannot be read is taken over as a leftover.
		holder, err := c.claimKey(ctx, spec.Key, id)
		if err != nil || holder != nil {
			c.discard(ctx, spec.Key, id)
			return holder, false, err
		}
	}
	c.indexOpen(ctx, s)
	if spec.Reserve {
		return s, true, nil
	}
	s, err = c.start(ctx, s, token)
	return s, err == nil, err
}

// Launch starts the pod of a reserved session on the harness; its start deadline and its harness wait count from here.
func (c *Controller) Launch(ctx context.Context, id string, h Harness, harnessWait time.Duration) (*Session, error) {
	token, err := newToken(id)
	if err != nil {
		return nil, err
	}
	launched := false
	s, err := c.update(ctx, id, func(s *Session) bool {
		launched = s.State == Starting && s.Runner == "" && s.ClosingAt.IsZero()
		if !launched {
			return false
		}
		now := c.now().UTC()
		s.Harness, s.TokenHash, s.StartBy, s.HarnessBy = &h, HashToken(token), now.Add(c.cfg.StartDeadline), time.Time{}
		if harnessWait > 0 {
			s.HarnessBy = now.Add(harnessWait)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	if !launched {
		return s, ErrClosed
	}
	return c.start(ctx, s, token)
}

func (c *Controller) start(ctx context.Context, s *Session, token string) (*Session, error) {
	name, err := c.runner.Start(ctx, s, token)
	if err != nil {
		if _, ferr := c.finish(context.WithoutCancel(ctx), s.ID, ReasonNotStarted, err.Error()); ferr != nil {
			logger.Error("a session whose start failed could not be ended", logs.SessionAttr(s.ID), logs.ErrAttr(ferr))
		}
		return nil, fmt.Errorf("sessions: start %s: %w", s.ID, err)
	}
	if name != "" {
		if cur, err := c.update(ctx, s.ID, func(s *Session) bool { s.Runner = name; return true }); err == nil {
			s = cur
		}
	}
	return s, nil
}

func (c *Controller) capacity(ctx context.Context, opener access.Principal) error {
	open, err := c.ListOpen(ctx)
	if err != nil {
		return err
	}
	if len(open) >= c.cfg.MaxOpen {
		return fmt.Errorf("%w: %d sessions are open", ErrCapacity, len(open))
	}
	if opener.Kind == access.Service {
		return nil
	}
	mine := 0
	for _, o := range open {
		if o.Opener == opener.ID {
			mine++
		}
	}
	if mine >= c.cfg.MaxPerPerson {
		return fmt.Errorf("%w: you already have %d open sessions", ErrCapacity, mine)
	}
	return nil
}

func (c *Controller) claimKey(ctx context.Context, key, id string) (*Session, error) {
	for attempt := 0; attempt < 4; attempt++ {
		_, err := store.PutJSON(ctx, c.b, keyIndexKey(key), keyRecord{Key: key, Session: id}, store.Condition{IfNoneMatch: true})
		if err == nil {
			return nil, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return nil, err
		}
		cur, tag, err := store.GetJSON[keyRecord](ctx, c.b, keyIndexKey(key))
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// The claim is already ours when the store applied the write and only its retry met the conflict.
		if cur.Session == id {
			return nil, nil
		}
		holder, err := c.load(ctx, cur.Session)
		if err == nil && holder.accepting() {
			return holder, nil
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if err := c.b.Delete(ctx, keyIndexKey(key), tag); err != nil && !errors.Is(err, store.ErrConflict) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("sessions: key %q: %w", key, store.ErrConflict)
}

func (c *Controller) releaseKey(ctx context.Context, key, id string) {
	if key == "" {
		return
	}
	cur, tag, err := store.GetJSON[keyRecord](ctx, c.b, keyIndexKey(key))
	if err != nil || cur.Session != id {
		return
	}
	if err := c.b.Delete(ctx, keyIndexKey(key), tag); err != nil && !errors.Is(err, store.ErrConflict) {
		logger.Warn("the key of a session could not be released", logs.SessionAttr(id), logs.ErrAttr(err))
	}
}

func (c *Controller) discard(ctx context.Context, key, id string) {
	ctx = context.WithoutCancel(ctx)
	c.releaseKey(ctx, key, id)
	if err := c.b.Delete(ctx, recordKey(id), ""); err != nil {
		logger.Warn("a session that did not get its key could not be removed", logs.SessionAttr(id), logs.ErrAttr(err))
	}
}

func (s *Session) accepting() bool { return s.State.Open() && s.ClosingAt.IsZero() }

func (s *Session) unoccupied(time.Time) bool { return s.Turn == nil && len(s.Pending) == 0 }

func (s *Session) knows(key string) bool {
	if s.Turn != nil && s.Turn.Key == key {
		return true
	}
	if slices.Contains(s.Seen, key) {
		return true
	}
	return slices.ContainsFunc(s.Pending, func(p Prompt) bool { return p.Key == key })
}

func (s *Session) remember(key string) {
	s.Seen = append(s.Seen, key)
	if len(s.Seen) > seenKept {
		s.Seen = s.Seen[len(s.Seen)-seenKept:]
	}
}

// Find returns the session that holds key and still takes prompts, or nil.
func (c *Controller) Find(ctx context.Context, key string) (*Session, error) {
	cur, _, err := store.GetJSON[keyRecord](ctx, c.b, keyIndexKey(key))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s, err := c.load(ctx, cur.Session)
	if errors.Is(err, ErrNotFound) || (err == nil && !s.accepting()) {
		return nil, nil
	}
	return s, err
}

// Get returns a session by id.
func (c *Controller) Get(ctx context.Context, id string) (*Session, error) { return c.load(ctx, id) }

// SetHarness hands a waiting session its harness (pod size unchanged) and releases the pod; applied is false once the pod has checked in.
func (c *Controller) SetHarness(ctx context.Context, id string, h Harness, key, text string) (applied bool, err error) {
	_, err = c.update(ctx, id, func(s *Session) bool {
		applied = s.CheckedInAt.IsZero()
		if !applied {
			return false
		}
		next := h
		if s.Harness != nil && next.Size != s.Harness.Size {
			next.Notes = append(slices.Clone(next.Notes), fmt.Sprintf("The pod was already started as %s, so it stays that size.", s.Harness.Size))
			next.Size = s.Harness.Size
		}
		s.Harness = &next
		s.HarnessBy = time.Time{}
		s.rewrite(key, text)
		return true
	})
	c.wake(id)
	return applied && err == nil, err
}

func (s *Session) rewrite(key, text string) {
	for i := range s.Pending {
		if s.Pending[i].Key == key && text != "" {
			s.Pending[i].Text = text
			return
		}
	}
}

// Deliver queues a prompt; queued is false when the session already has a prompt with that key.
func (c *Controller) Deliver(ctx context.Context, id string, p Prompt) (queued bool, err error) {
	return c.deliver(ctx, id, p, func(*Session) bool { return true })
}

// Join is Deliver for what a speaker with the access in have asks: it returns ErrUncovered when the session takes more by the time it is queued.
func (c *Controller) Join(ctx context.Context, id string, p Prompt, have access.Grant) (queued bool, err error) {
	return c.deliver(ctx, id, p, func(s *Session) bool { return s.Admits(p.Speaker, have) })
}

func (c *Controller) deliver(ctx context.Context, id string, p Prompt, admits func(*Session) bool) (queued bool, err error) {
	if p.Key == "" {
		return false, errors.New("sessions: a prompt needs a key")
	}
	if p.At.IsZero() {
		p.At = c.now().UTC()
	}
	var refused error
	_, err = c.update(ctx, id, func(s *Session) bool {
		refused, queued = nil, false
		switch {
		case !s.accepting():
			refused = ErrClosed
		case s.knows(p.Key):
		case !admits(s):
			refused = ErrUncovered
		default:
			s.Pending = append(s.Pending, p)
			s.ActiveAt = c.now().UTC()
			queued = true
		}
		return queued
	})
	if err = cmp.Or(err, refused); err != nil {
		return false, err
	}
	c.wake(id)
	return queued, nil
}

// Stop asks the turn in progress to stop; the session stays open.
func (c *Controller) Stop(ctx context.Context, id string) (stopping bool, err error) {
	_, err = c.update(ctx, id, func(s *Session) bool {
		stopping = s.State.Open() && s.Turn != nil
		if !stopping || s.Stop == s.Turn.Key {
			return false
		}
		s.Stop = s.Turn.Key
		return true
	})
	c.wake(id)
	return stopping, err
}

// Close asks a session to end; its pod exits on its next poll.
func (c *Controller) Close(ctx context.Context, id, reason string) error {
	_, err := c.closeWhile(ctx, id, reason, nil)
	return err
}

func (c *Controller) closeWhile(ctx context.Context, id, reason string, while condition) (*Session, error) {
	s, err := c.update(ctx, id, func(s *Session) bool {
		now := c.now().UTC()
		if !s.accepting() || while != nil && !while(s, now) {
			return false
		}
		s.ClosingAt = now
		s.Reason = reason
		return true
	})
	c.wake(id)
	return s, err
}

// Mark keeps a small value with the session for its hooks.
func (c *Controller) Mark(ctx context.Context, id, name, value string) error {
	_, err := c.update(ctx, id, func(s *Session) bool {
		if s.Marks[name] == value {
			return false
		}
		s.mark(name, value)
		return true
	})
	return err
}

// MarkOnce sets a mark that has no value yet and reports whether this call set it, so only one replica acts on it.
func (c *Controller) MarkOnce(ctx context.Context, id, name, value string) (set bool, err error) {
	_, err = c.update(ctx, id, func(s *Session) bool {
		if set = s.Marks[name] == ""; set {
			s.mark(name, value)
		}
		return set
	})
	return set && err == nil, err
}

func (s *Session) mark(name, value string) {
	if value == "" {
		delete(s.Marks, name)
		return
	}
	if s.Marks == nil {
		s.Marks = map[string]string{}
	}
	s.Marks[name] = value
}

// NoteUse records that the session used an integration, which is what another speaker must cover to continue it.
func (c *Controller) NoteUse(ctx context.Context, s *Session, integration string, a access.Action) {
	if s.Used.Allows(integration, a) {
		return
	}
	_, err := c.update(ctx, s.ID, func(cur *Session) bool {
		if cur.Used.Allows(integration, a) {
			return false
		}
		cur.Used = cur.Used.With(integration, a)
		return true
	})
	if err != nil {
		logger.Error("use of an integration not recorded", logs.SessionAttr(s.ID), logs.IntegrationAttr(integration), logs.ErrAttr(err))
	}
}

// BeginWrite records that the session is about to write to an integration, before it does; false means it takes no more work.
func (c *Controller) BeginWrite(ctx context.Context, s *Session, integration string) bool {
	if s.Used.Allows(integration, access.Write) {
		return true
	}
	ok := false
	_, err := c.update(ctx, s.ID, func(cur *Session) bool {
		if ok = cur.accepting(); !ok || cur.Used.Allows(integration, access.Write) {
			return false
		}
		cur.Used = cur.Used.With(integration, access.Write)
		return true
	})
	if err != nil {
		logger.Error("write to an integration not recorded, so it was not made", logs.SessionAttr(s.ID), logs.IntegrationAttr(integration), logs.ErrAttr(err))
		return false
	}
	return ok
}

// BeginSensitive records that the session is about to read from a sensitive integration, before it does; false means the read must not happen.
func (c *Controller) BeginSensitive(ctx context.Context, s *Session, integration string) bool {
	if slices.Contains(s.Sensitive, integration) {
		return true
	}
	_, err := c.update(ctx, s.ID, func(cur *Session) bool {
		if slices.Contains(cur.Sensitive, integration) {
			return false
		}
		cur.Sensitive = append(cur.Sensitive, integration)
		slices.Sort(cur.Sensitive)
		return true
	})
	if err != nil {
		logger.Error("sensitive read not recorded, so it was not made", logs.SessionAttr(s.ID), logs.IntegrationAttr(integration), logs.ErrAttr(err))
		return false
	}
	return true
}

// Held returns the sessions created at or after since that hold or held key, the one still holding it first.
func (c *Controller) Held(ctx context.Context, key string, since time.Time) ([]*Session, error) {
	var out []*Session
	seen := map[string]bool{}
	add := func(id string) error {
		if seen[id] {
			return nil
		}
		seen[id] = true
		s, err := c.load(ctx, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err == nil && s.Key == key && !s.CreatedAt.Before(since) {
			out = append(out, s)
		}
		return err
	}
	cur, _, err := store.GetJSON[keyRecord](ctx, c.b, keyIndexKey(key))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err == nil {
		if err := add(cur.Session); err != nil {
			return nil, err
		}
	}
	today := c.now().UTC().Truncate(24 * time.Hour)
	for day := since.UTC().Truncate(24 * time.Hour); !day.After(today); day = day.AddDate(0, 0, 1) {
		ended, err := c.ListEnded(ctx, day.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		for _, sum := range ended {
			if sum.Key != key || sum.CreatedAt.Before(since) {
				continue
			}
			if err := add(sum.ID); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// AddUsage adds a model call to the session's total; fixed is how many of its tokens were not the conversation.
func (c *Controller) AddUsage(ctx context.Context, id string, u Usage, fixed int64) error {
	_, err := c.update(ctx, id, func(s *Session) bool {
		if s.Fixed == 0 {
			s.Fixed = fixed
		}
		s.Usage.Requests += u.Requests
		s.Usage.Input += u.Input
		s.Usage.Output += u.Output
		s.Usage.CacheRead += u.CacheRead
		s.Usage.CacheWrite += u.CacheWrite
		s.Usage.CacheWriteHour += u.CacheWriteHour
		s.Usage.ModelMS += u.ModelMS
		s.Usage.CostUSD += u.CostUSD
		s.Usage.Unpriced += u.Unpriced
		return true
	})
	return err
}

// Authenticate returns the open session a token belongs to.
func (c *Controller) Authenticate(ctx context.Context, token string) (*Session, error) {
	id, ok := TokenID(token)
	if !ok {
		return nil, ErrToken
	}
	s, err := c.load(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrToken
	}
	if err != nil {
		return nil, err
	}
	if !s.State.Open() || !tokenhash.Matches(token, s.TokenHash) {
		return nil, ErrToken
	}
	return s, nil
}

// CheckIn marks the pod as running; ready is false while the harness is still being compiled.
func (c *Controller) CheckIn(ctx context.Context, id string) (s *Session, ready bool, err error) {
	s, err = c.update(ctx, id, func(s *Session) bool {
		now := c.now().UTC()
		ready = s.State.Open() && (s.HarnessBy.IsZero() || !now.Before(s.HarnessBy))
		if !ready || s.State == Live {
			return false
		}
		s.State = Live
		s.CheckedInAt, s.SeenAt, s.ActiveAt = now, now, now
		s.HarnessBy = time.Time{}
		return true
	})
	if err != nil {
		return nil, false, err
	}
	if !s.State.Open() {
		return s, false, ErrClosed
	}
	if ready && s.State == Live {
		c.indexOpen(ctx, s)
	}
	return s, ready, nil
}

// PollResult is what a supervisor's poll returns.
type PollResult struct {
	Prompt  *Prompt
	Control string
}

// Poll acknowledges a finished prompt and waits for the next prompt or control.
func (c *Controller) Poll(ctx context.Context, id, ack string, busy bool) (PollResult, error) {
	deadline := time.Now().Add(c.cfg.PollWait)
	for {
		wait := c.waiter(id)
		res, err := c.pollOnce(ctx, id, ack, busy)
		if err != nil || res.Control == ControlExit {
			c.wake(id)
		}
		if err != nil || res.Prompt != nil || res.Control != "" {
			return res, err
		}
		ack = ""
		left := time.Until(deadline)
		if left <= 0 {
			return PollResult{}, nil
		}
		select {
		case <-ctx.Done():
			return PollResult{}, ctx.Err()
		case <-c.draining:
			return PollResult{}, nil
		case <-wait:
		case <-time.After(min(pollTick, left)):
		}
	}
}

func (c *Controller) pollOnce(ctx context.Context, id, ack string, busy bool) (PollResult, error) {
	var res PollResult
	acked := false
	s, err := c.update(ctx, id, func(s *Session) bool {
		res, acked = PollResult{}, false
		now := c.now().UTC()
		changed := false
		if ack != "" && s.Turn != nil && s.Turn.Key == ack {
			s.remember(ack)
			if sp := s.Turn.Speaker; !sp.IsZero() {
				s.LastSpeaker = &sp
			}
			s.Turn, s.Stop = nil, ""
			s.Turns++
			s.ActiveAt = now
			changed, acked = true, true
		}
		if now.Sub(s.SeenAt) > seenEvery {
			s.SeenAt = now
			changed = true
		}
		switch {
		case !s.State.Open(), !s.ClosingAt.IsZero():
			res.Control = ControlExit
		case busy:
			if s.Turn != nil && s.Stop == s.Turn.Key {
				res.Control = ControlInterrupt
			}
		case s.Turn != nil:
			p := *s.Turn
			res.Prompt = &p
		default:
			if len(s.Pending) > 0 {
				p := s.Pending[0]
				s.Pending = s.Pending[1:]
				p.Tally = &Tally{Usage: s.Usage}
				s.Turn = &p
				s.ActiveAt = now
				res.Prompt = &p
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		return PollResult{}, err
	}
	if !acked || res.Prompt != nil || res.Control != "" || len(s.Pending) > 0 {
		return res, nil
	}
	idle := c.Hooks(s.Kind).Idle
	if idle == nil {
		return res, nil
	}
	next, done := idle(ctx, s)
	switch {
	case next != nil:
		if _, err := c.Deliver(ctx, id, *next); err != nil {
			return PollResult{}, err
		}
		return c.pollOnce(ctx, id, "", busy)
	case done:
		reason := ReasonCompleted
		if s.knows(wrapUpKey) {
			reason = ReasonMaxTokens
		}
		s, err := c.closeWhile(ctx, id, reason, (*Session).unoccupied)
		if err != nil {
			return PollResult{}, err
		}
		if s.accepting() {
			return c.pollOnce(ctx, id, "", busy)
		}
		return PollResult{Control: ControlExit}, nil
	}
	return res, nil
}

// Record stores a batch of events and runs the session's hooks on the ones not handled before.
func (c *Controller) Record(ctx context.Context, id string, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	for i := range events {
		if events[i].Seq <= 0 || (i > 0 && events[i].Seq != events[i-1].Seq+1) {
			return fmt.Errorf("sessions: events of %s are not consecutive", id)
		}
	}
	// Read afresh: a sensitive read noted by a call on another replica must apply before an event carrying its result is stored.
	cur, err := c.load(ctx, id)
	if err != nil {
		return err
	}
	if t := cur.Turn; t != nil && !t.Speaker.IsZero() {
		events = slices.Clone(events)
		for i := range events {
			if events[i].Type == EventTurnStarted && events[i].Turn == t.Key {
				events[i].By, events[i].ByID = cmp.Or(t.Speaker.Name, t.Speaker.Email), t.Speaker.ID
				events[i].WrapUp = t.WrapUp
			}
		}
	}
	stored := events
	if cur.Withholds() {
		stored = Withhold(events)
	}
	body, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if _, err := c.b.Put(ctx, eventsKey(id, events[0].Seq), body, "application/json", store.Condition{IfNoneMatch: true}); err != nil && !errors.Is(err, store.ErrConflict) {
		return err
	}
	last, me := events[len(events)-1].Seq, store.InstanceID()
	wrapUp := c.Hooks(cur.Kind).WrapUp
	run := false
	var from int64
	s, err := c.update(ctx, id, func(s *Session) bool {
		run = false
		now := c.now().UTC()
		for _, e := range events {
			switch {
			case e.Seq <= s.Events:
			case e.Type == EventToolCalled:
				s.ToolCalls++
			case e.Type == EventNote && e.Text == NoteSummarised:
				s.Summaries++
			}
		}
		if t := s.Turn; t != nil {
			limit := now.Sub(s.turnStart())
			for _, e := range events {
				if e.Seq <= s.Events || e.Turn != t.Key {
					continue
				}
				if t.Tally != nil {
					t.Tally.add(e, limit)
				}
				if e.Type == EventTurnEnded && e.Outcome == OutcomeMaxTokens {
					s.askToWrapUp(wrapUp, now)
				}
			}
		}
		s.Events = max(s.Events, last)
		// Only work on a request counts as activity, or a pod could hold itself open by uploading events.
		if s.Turn != nil {
			s.ActiveAt = now
		}
		if last <= s.Relayed {
			return true
		}
		if r := s.Relaying; r != nil && r.Seq >= last && r.By != me && now.Sub(r.At) < relayClaimTTL {
			return true
		}
		s.Relaying = &relayClaim{Seq: last, By: me, At: now}
		from, run = s.Relayed, true
		return true
	})
	if err != nil {
		return err
	}
	defer c.wake(id)
	if !run {
		return nil
	}
	if hook := c.Hooks(s.Kind).Event; hook != nil {
		for _, e := range events {
			if e.Seq > from {
				hook(ctx, s, e)
			}
		}
	}
	_, err = c.update(ctx, id, func(s *Session) bool {
		s.Relayed = max(s.Relayed, last)
		s.Relaying = nil
		return true
	})
	return err
}

// Finish ends a session: its token dies, its key is released and its hooks are told.
func (c *Controller) Finish(ctx context.Context, id, reason, detail string) error {
	_, err := c.finish(ctx, id, reason, detail)
	return err
}

func (c *Controller) finish(ctx context.Context, id, reason, detail string) (*Session, error) {
	return c.finishWhile(ctx, id, reason, detail, nil)
}

func (c *Controller) finishWhile(ctx context.Context, id, reason, detail string, while condition) (*Session, error) {
	ended := false
	s, err := c.update(ctx, id, func(s *Session) bool {
		ended = s.State.Open() && (while == nil || while(s, c.now().UTC()))
		if !ended {
			return false
		}
		if s.Reason == "" || strings.HasPrefix(reason, interruptedPrefix) || reason == ReasonError {
			s.Reason = reason
		}
		s.State = Done
		if s.Reason == ReasonError || s.Interrupted() {
			s.State = Failed
		}
		s.Detail = detail
		s.EndedAt = c.now().UTC()
		s.TokenHash = ""
		s.Relaying = nil
		return true
	})
	if err != nil || !ended {
		return s, err
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "session ended", endedAttrs(s)...)
	c.releaseKey(ctx, s.Key, s.ID)
	c.indexDone(ctx, s)
	if hook := c.Hooks(s.Kind).Ended; hook != nil {
		hook(ctx, s)
	}
	c.wake(id)
	return s, nil
}

// Wait blocks until the turn of the prompt with this key has ended, and returns its closing event and its text.
func (c *Controller) Wait(ctx context.Context, id, key string) (Event, error) {
	var after int64
	for {
		wait := c.waiter(id)
		events, err := c.Events(ctx, id, after)
		if err != nil {
			return Event{}, err
		}
		for _, e := range events {
			after = max(after, e.Seq)
			if e.Type == EventTurnEnded && e.Turn == key {
				return e, nil
			}
		}
		s, err := c.load(ctx, id)
		if err != nil {
			return Event{}, err
		}
		if !s.State.Open() {
			c.wake(id)
			return Event{}, fmt.Errorf("session %s ended before the turn did: %s %s: %w", id, s.Reason, s.Detail, ErrClosed)
		}
		select {
		case <-ctx.Done():
			return Event{}, ctx.Err()
		case <-wait:
		case <-time.After(pollTick):
		}
	}
}
