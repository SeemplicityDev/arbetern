// Package metrics records how the platform performs: how long a turn takes,
// how much of that is the model and how much is tools, how many rounds and
// tool calls a turn needs, how often a turn ends without an answer, and how
// the model provider responds under load.
//
// Every sample is deliberately abstract. A sample is keyed by label, entry
// path, model, backend and tool name only — never by the person, channel or
// organisation behind the turn — so the series can be retained and monitored
// indefinitely without carrying anyone's identity. Who asked for what is
// already covered by the usage ledger.
//
// Storage mirrors the usage ledger: one rolling object per calendar month
// (perf-YYYY-MM.json) plus a short feed of recent turns. Samples are buffered
// in memory and merged into the stored aggregates with conditional writes, so
// several replicas record concurrently without losing each other's work.
// Latency is kept as a histogram, so percentiles survive both the merge and the
// month rollup.
package metrics

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/window"
)

// Prefix is the object prefix the performance series is stored under.
const Prefix = "metrics/"

const (
	recentKey        = Prefix + "recent.json"
	maxRecentTurns   = 200
	maxSlowestTurns  = 20
	maxSummaryRecent = 50
	flushInterval    = 20 * time.Second
	maxMergeAttempts = 4
)

// Outcomes a turn can end with. Everything other than OutcomeCompleted means
// the requester did not get an answer.
const (
	OutcomeCompleted = "completed"
	OutcomeMaxRounds = "max_rounds"
	OutcomeMaxTokens = "max_tokens"
	OutcomeNoRoom    = "no_room"
	OutcomeError     = "error"
)

// Turn is one finished turn of a session.
type Turn struct {
	At time.Time `json:"at"`
	// Label is the label of the workflow or dashboard that ran, else the kind of session.
	Label   string        `json:"label"`
	Source  origin.Source `json:"source"`
	Model   string        `json:"model"`
	Outcome string        `json:"outcome"`
	// DurationMS runs from the prompt's arrival to the turn's end, FirstResponseMS from the turn's start to its first
	// text or tool call; ToolMS is the time at least one tool was running.
	DurationMS      int64 `json:"duration_ms"`
	FirstResponseMS int64 `json:"first_response_ms,omitempty"`
	ModelMS         int64 `json:"model_ms,omitempty"`
	ToolMS          int64 `json:"tool_ms,omitempty"`
	Rounds          int   `json:"rounds,omitempty"`
	ToolCalls       int   `json:"tool_calls,omitempty"`
	OutputTokens    int   `json:"output_tokens,omitempty"`
	Failed          bool  `json:"failed,omitempty"`
}

// Call is one round-trip to the model provider.
type Call struct {
	At          time.Time `json:"at"`
	Model       string    `json:"model"`
	Backend     string    `json:"backend"`
	LatencyMS   int64     `json:"latency_ms"`
	Attempts    int       `json:"attempts"`
	RateLimited bool      `json:"rate_limited,omitempty"`
	Failed      bool      `json:"failed,omitempty"`
	// Outcome names how the call ended, for a backend that tells more than whether it failed.
	Outcome string `json:"outcome,omitempty"`
	// Unsent marks a call that never reached its backend.
	Unsent bool `json:"unsent,omitempty"`
	Read   int  `json:"read,omitempty"`
	Cached int  `json:"cached,omitempty"`
	Wrote  int  `json:"wrote,omitempty"`
}

// ToolRun is one tool invocation inside a turn.
type ToolRun struct {
	At        time.Time `json:"at"`
	Name      string    `json:"name"`
	LatencyMS int64     `json:"latency_ms"`
	Failed    bool      `json:"failed,omitempty"`
}

// TurnStat is the rollup of many turns along one dimension.
type TurnStat struct {
	Latency       Stat             `json:"latency"`
	FirstResponse Stat             `json:"first_response"`
	Rounds        int64            `json:"rounds"`
	ToolCalls     int64            `json:"tool_calls"`
	ModelMS       int64            `json:"model_ms"`
	ToolMS        int64            `json:"tool_ms"`
	OutputTokens  int64            `json:"output_tokens"`
	Outcomes      map[string]int64 `json:"outcomes,omitempty"`
}

func (t *TurnStat) add(e Turn) {
	t.Latency.observe(e.DurationMS, e.Failed)
	if e.FirstResponseMS > 0 {
		t.FirstResponse.observe(e.FirstResponseMS, false)
	}
	t.Rounds += int64(e.Rounds)
	t.ToolCalls += int64(e.ToolCalls)
	t.ModelMS += e.ModelMS
	t.ToolMS += e.ToolMS
	t.OutputTokens += int64(e.OutputTokens)
	count(&t.Outcomes, e.Outcome, 1)
}

func count(into *map[string]int64, key string, n int64) {
	if *into == nil {
		*into = map[string]int64{}
	}
	(*into)[key] += n
}

func (t *TurnStat) scaled(f float64) *TurnStat {
	if f == 1 || t == nil {
		return t
	}
	latency := t.Latency.scaled(f)
	f = latency.partOf(&t.Latency)
	return &TurnStat{
		Latency: *latency, FirstResponse: *t.FirstResponse.scaled(f), Rounds: scale(t.Rounds, f), ToolCalls: scale(t.ToolCalls, f),
		ModelMS: scale(t.ModelMS, f), ToolMS: scale(t.ToolMS, f), OutputTokens: scale(t.OutputTokens, f), Outcomes: scaleAll(t.Outcomes, f),
	}
}

func (t *TurnStat) merge(o *TurnStat) {
	if o == nil {
		return
	}
	t.Latency.merge(&o.Latency)
	t.FirstResponse.merge(&o.FirstResponse)
	t.Rounds += o.Rounds
	t.ToolCalls += o.ToolCalls
	t.ModelMS += o.ModelMS
	t.ToolMS += o.ToolMS
	t.OutputTokens += o.OutputTokens
	for k, v := range o.Outcomes {
		count(&t.Outcomes, k, v)
	}
}

// CallStat is the rollup of provider round-trips along one dimension.
type CallStat struct {
	Latency     Stat             `json:"latency"`
	Attempts    int64            `json:"attempts"`
	Retried     int64            `json:"retried"`
	RateLimited int64            `json:"rate_limited"`
	Unsent      int64            `json:"unsent,omitempty"`
	Read        int64            `json:"read,omitempty"`
	Cached      int64            `json:"cached,omitempty"`
	Wrote       int64            `json:"wrote,omitempty"`
	Outcomes    map[string]int64 `json:"outcomes,omitempty"`
}

func (c *CallStat) add(e Call) {
	c.Latency.observe(e.LatencyMS, e.Failed)
	attempts := e.Attempts
	if attempts < 1 {
		attempts = 1
	}
	c.Attempts += int64(attempts)
	if attempts > 1 {
		c.Retried++
	}
	if e.RateLimited {
		c.RateLimited++
	}
	if e.Unsent {
		c.Unsent++
	}
	c.Read += int64(e.Read)
	c.Cached += int64(e.Cached)
	c.Wrote += int64(e.Wrote)
	if e.Outcome != "" {
		count(&c.Outcomes, e.Outcome, 1)
	}
}

func (c *CallStat) scaled(f float64) *CallStat {
	if f == 1 || c == nil {
		return c
	}
	latency := c.Latency.scaled(f)
	f = latency.partOf(&c.Latency)
	return &CallStat{
		Latency: *latency, Attempts: scale(c.Attempts, f), Retried: scale(c.Retried, f), RateLimited: scale(c.RateLimited, f),
		Unsent: scale(c.Unsent, f), Read: scale(c.Read, f), Cached: scale(c.Cached, f), Wrote: scale(c.Wrote, f), Outcomes: scaleAll(c.Outcomes, f),
	}
}

func (c *CallStat) merge(o *CallStat) {
	if o == nil {
		return
	}
	c.Latency.merge(&o.Latency)
	c.Attempts += o.Attempts
	c.Retried += o.Retried
	c.RateLimited += o.RateLimited
	c.Unsent += o.Unsent
	c.Read += o.Read
	c.Cached += o.Cached
	c.Wrote += o.Wrote
	for k, v := range o.Outcomes {
		count(&c.Outcomes, k, v)
	}
}

type split struct {
	Labels  map[string]*TurnStat `json:"labels"`
	Sources map[string]*TurnStat `json:"sources"`
	Models  map[string]*TurnStat `json:"models"`
	Calls   map[string]*CallStat `json:"calls"`
	Tools   map[string]*Stat     `json:"tools"`
}

func (s *split) addTurn(e Turn) {
	bucket(&s.Labels, e.Label).add(e)
	bucket(&s.Sources, string(e.Source)).add(e)
	bucket(&s.Models, e.Model).add(e)
}

func (s *split) addCall(e Call) { bucket(&s.Calls, cmp.Or(e.Model, e.Backend)).add(e) }

func (s *split) addTool(e ToolRun) { bucket(&s.Tools, e.Name).observe(e.LatencyMS, e.Failed) }

func (s *split) merge(o *split, f float64) {
	mergeTurns := func(dst *map[string]*TurnStat, src map[string]*TurnStat) {
		for k, t := range src {
			bucket(dst, k).merge(t.scaled(f))
		}
	}
	mergeTurns(&s.Labels, o.Labels)
	mergeTurns(&s.Sources, o.Sources)
	mergeTurns(&s.Models, o.Models)
	for k, c := range o.Calls {
		bucket(&s.Calls, k).merge(c.scaled(f))
	}
	for k, t := range o.Tools {
		bucket(&s.Tools, k).merge(t.scaled(f))
	}
}

type daySplit struct {
	split
	Slowest []Turn `json:"slowest,omitempty"`
}

// monthData is the persisted shape of one calendar month.
type monthData struct {
	Month  string               `json:"month"`
	Totals TurnStat             `json:"totals"`
	Days   map[string]*TurnStat `json:"days"`
	split
	// DaySplits breaks down the days recorded since it exists.
	DaySplits map[string]*daySplit `json:"day_splits,omitempty"`
}

func (m *monthData) day(at time.Time) (*TurnStat, *daySplit) {
	key := window.Day(at)
	return bucket(&m.Days, key), bucket(&m.DaySplits, key)
}

func (m *monthData) addTurn(e Turn) {
	total, by := m.day(e.At)
	m.Totals.add(e)
	total.add(e)
	m.split.addTurn(e)
	by.addTurn(e)
	by.Slowest = slowest(append(by.Slowest, e))
}

func (m *monthData) addCall(e Call) {
	_, by := m.day(e.At)
	m.split.addCall(e)
	by.addCall(e)
}

func (m *monthData) addTool(e ToolRun) {
	_, by := m.day(e.At)
	m.split.addTool(e)
	by.addTool(e)
}

func (m *monthData) splitDay(day string) *daySplit {
	s := m.DaySplits[day]
	if s == nil {
		return nil
	}
	covered := int64(0)
	for _, t := range s.Labels {
		covered += t.Latency.Count
	}
	// Less when part of the day was recorded before splits existed.
	if covered != m.Days[day].Latency.Count {
		return nil
	}
	return s
}

func (m *monthData) mergeWindow(w window.Window, out *split) (estimated string) {
	if w.HasMonth(m.Month) {
		out.merge(&m.split, 1)
		return ""
	}
	rest := int64(0)
	for _, day := range slices.Sorted(maps.Keys(m.Days)) {
		if !w.Has(day) {
			continue
		}
		if s := m.splitDay(day); s != nil {
			out.merge(&s.split, 1)
			continue
		}
		rest += m.Days[day].Latency.Count
		estimated = day
	}
	if rest > 0 {
		// Days without a split of their own get their share of the month's, by their number of turns.
		out.merge(&m.split, float64(rest)/float64(m.Totals.Latency.Count))
	}
	return estimated
}

func bucket[T any](m *map[string]*T, k string) *T {
	if k == "" {
		k = "(unknown)"
	}
	t := (*m)[k]
	if t == nil {
		t = new(T)
		if *m == nil {
			*m = map[string]*T{}
		}
		(*m)[k] = t
	}
	return t
}

func monthObjectKey(month string) string { return Prefix + "perf-" + month + ".json" }

// monthRe validates a month key read back from the bucket, since the key
// becomes the variable part of the object name on the next flush.
var monthRe = regexp.MustCompile(`^\d{4}-\d{2}$`)

type pending struct {
	turns []Turn
	calls []Call
	tools []ToolRun
}

func (p *pending) empty() bool { return len(p.turns)+len(p.calls)+len(p.tools) == 0 }

// Store aggregates performance samples in memory and merges them into the
// bucket. Safe for concurrent use.
type Store struct {
	b       *store.Backend
	startAt time.Time

	mu      sync.RWMutex
	months  map[string]*monthData
	recent  []Turn
	pending map[string]*pending
	// tags holds the ETag of each object as Refresh last read it.
	tags map[string]string

	queueStats   func() any
	dependencies func() any
}

// New constructs a Store over b, loading the stored aggregates.
func New(ctx context.Context, b *store.Backend) (*Store, error) {
	s := &Store{
		b:       b,
		startAt: time.Now().UTC(),
		months:  map[string]*monthData{},
		pending: map[string]*pending{},
		tags:    map[string]string{},
	}
	if err := s.load(ctx); err != nil {
		return nil, fmt.Errorf("load metrics: %w", err)
	}
	if n := s.Months(); n > 0 {
		logger.Info("performance data loaded", logs.MonthsAttr(n), logs.ObjectAttr(fmt.Sprint(b)))
	}
	return s, nil
}

// Months is the number of calendar months with recorded samples.
func (s *Store) Months() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.months)
}

// SetQueueStats installs a lookup for the deferred-work backlog, surfaced
// alongside the latency series so a slow queue is visible next to slow turns.
func (s *Store) SetQueueStats(fn func() any) {
	s.mu.Lock()
	s.queueStats = fn
	s.mu.Unlock()
}

// SetDependencies installs a lookup for the optional endpoints the platform
// stops calling when they misbehave, so an operator reading a latency spike can
// see that one of them is out of the path instead of inferring it.
func (s *Store) SetDependencies(fn func() any) {
	s.mu.Lock()
	s.dependencies = fn
	s.mu.Unlock()
}

func (s *Store) bufferFor(mk string) (*monthData, *pending) {
	m := s.months[mk]
	if m == nil {
		m = &monthData{Month: mk}
		s.months[mk] = m
	}
	p := s.pending[mk]
	if p == nil {
		p = &pending{}
		s.pending[mk] = p
	}
	return m, p
}

// RecordTurn tallies one finished turn. Never returns an error: recording must
// never break a turn.
func (s *Store) RecordTurn(e Turn) {
	if s == nil || e.DurationMS < 0 {
		return
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	if e.Outcome == "" {
		e.Outcome = OutcomeCompleted
	}
	s.mu.Lock()
	m, p := s.bufferFor(window.Month(e.At))
	m.addTurn(e)
	p.turns = append(p.turns, e)
	s.recent = capRecent(append(s.recent, e))
	s.mu.Unlock()
}

// RecordCall tallies one provider round-trip.
func (s *Store) RecordCall(e Call) {
	if s == nil {
		return
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	s.mu.Lock()
	m, p := s.bufferFor(window.Month(e.At))
	m.addCall(e)
	p.calls = append(p.calls, e)
	s.mu.Unlock()
}

// RecordTool tallies one tool invocation.
func (s *Store) RecordTool(e ToolRun) {
	if s == nil || e.Name == "" {
		return
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	s.mu.Lock()
	m, p := s.bufferFor(window.Month(e.At))
	m.addTool(e)
	p.tools = append(p.tools, e)
	s.mu.Unlock()
}

// StartFlusher merges buffered samples into the bucket on a timer until stop is
// closed, then once more. The returned channel closes after that final flush.
func (s *Store) StartFlusher(stop <-chan struct{}) <-chan struct{} {
	return safego.Every("metrics: flush", flushInterval, stop, func() { s.flush(context.Background()) })
}

func (s *Store) flush(ctx context.Context) {
	s.mu.Lock()
	batch := s.pending
	s.pending = map[string]*pending{}
	s.mu.Unlock()
	var flushed []Turn
	for mk, p := range batch {
		if p.empty() {
			continue
		}
		if err := s.mergeMonth(ctx, mk, p); err != nil {
			logger.Error("a month of performance data was not stored", logs.MonthAttr(mk), logs.ErrAttr(err))
			s.mu.Lock()
			_, cur := s.bufferFor(mk)
			cur.turns = append(p.turns, cur.turns...)
			cur.calls = append(p.calls, cur.calls...)
			cur.tools = append(p.tools, cur.tools...)
			s.mu.Unlock()
			continue
		}
		flushed = append(flushed, p.turns...)
	}
	if len(flushed) > 0 {
		if err := s.mergeRecent(ctx, flushed); err != nil {
			logger.Error("recent performance data was not stored", logs.ErrAttr(err))
		}
	}
}

// mergeMonth folds a batch into the stored month and adopts the merged result
// locally, so samples recorded by other replicas show up here too.
func (s *Store) mergeMonth(ctx context.Context, mk string, p *pending) error {
	merged, err := store.Merge(ctx, s.b, monthObjectKey(mk), maxMergeAttempts, func(m *monthData) {
		m.Month = mk
		apply(m, p)
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if cur := s.pending[mk]; cur != nil {
		apply(merged, cur)
	}
	s.months[mk] = merged
	s.mu.Unlock()
	return nil
}

func apply(m *monthData, p *pending) {
	for _, e := range p.turns {
		m.addTurn(e)
	}
	for _, e := range p.calls {
		m.addCall(e)
	}
	for _, e := range p.tools {
		m.addTool(e)
	}
}

// mergeRecent appends to the stored turn feed and adopts the merged feed.
func (s *Store) mergeRecent(ctx context.Context, added []Turn) error {
	merged, err := store.Merge(ctx, s.b, recentKey, maxMergeAttempts, func(list *[]Turn) {
		*list = capRecent(append(*list, added...))
	})
	if err != nil {
		return err
	}
	list := *merged
	s.mu.Lock()
	for _, p := range s.pending {
		list = append(list, p.turns...)
	}
	s.recent = capRecent(list)
	s.mu.Unlock()
	return nil
}

func capRecent(list []Turn) []Turn {
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
	if len(list) > maxRecentTurns {
		list = list[len(list)-maxRecentTurns:]
	}
	return list
}

// activeMonths are the aggregates a refresh re-reads: the current month and the
// one before it. A sample is stamped when it is recorded and flushed within
// seconds, so an older aggregate can no longer change — re-reading the whole
// history every interval would be waste that grows with the deployment's age.
func activeMonths(now time.Time) []string {
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return []string{window.Month(now), window.Month(first.AddDate(0, 0, -1))}
}

// Refresh picks up what other replicas wrote, then re-applies whatever this one
// has buffered but not yet flushed.
//
// Without it a replica only ever saw the samples it recorded itself: the merge
// on flush adopts the shared document, but a replica serving nothing but the
// console never flushes, so it would report zero while its siblings reported
// the truth — and which one answered the request decided what you saw.
func (s *Store) Refresh(ctx context.Context) error {
	s.mu.RLock()
	have := maps.Clone(s.tags)
	s.mu.RUnlock()
	fresh := map[string]*monthData{}
	for _, mk := range activeMonths(time.Now()) {
		key := monthObjectKey(mk)
		m, tag, err := store.GetChangedJSON[monthData](ctx, s.b, key, have[key])
		switch {
		case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrNotModified):
			continue
		case err != nil:
			return err
		}
		have[key] = tag
		if !monthRe.MatchString(m.Month) {
			continue
		}
		fresh[m.Month] = m
	}
	recent, tag, err := s.loadRecent(ctx, have[recentKey])
	unchanged := errors.Is(err, store.ErrNotModified)
	if err != nil && !unchanged {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Only a month that was just replaced by the stored copy needs its buffered
	// samples put back: every other cached month still carries them from when
	// they were recorded, and applying them again would count them twice.
	for mk, m := range fresh {
		s.months[mk] = m
		if p := s.pending[mk]; p != nil {
			apply(m, p)
		}
	}
	if !unchanged {
		// The feed, by contrast, is replaced wholesale, so everything buffered here
		// goes back on top of it.
		for _, p := range s.pending {
			recent = append(recent, p.turns...)
		}
		s.recent = capRecent(recent)
		have[recentKey] = tag
	}
	s.tags = have
	return nil
}

func (s *Store) loadRecent(ctx context.Context, have string) ([]Turn, string, error) {
	rec, tag, err := store.GetChangedJSON[[]Turn](ctx, s.b, recentKey, have)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, "", nil
	case err != nil:
		return nil, "", err
	}
	return *rec, tag, nil
}

// load reads every stored month at boot, when the set of them is not yet known.
func (s *Store) load(ctx context.Context) error {
	err := store.LoadMatching(ctx, s.b, Prefix, "perf-", func(key string, m *monthData) {
		if !monthRe.MatchString(m.Month) {
			logger.Warn("a stored month is skipped: its month cannot be read", logs.ObjectAttr(key), logs.MonthAttr(m.Month))
			return
		}
		s.months[m.Month] = m
	})
	if err != nil {
		return err
	}
	recent, _, err := s.loadRecent(ctx, "")
	if err != nil {
		return err
	}
	s.recent = capRecent(recent)
	return nil
}

// StartRefresh reconciles with the bucket every interval until ctx ends.
func (s *Store) StartRefresh(ctx context.Context, interval time.Duration) {
	safego.Tick(ctx, "metrics: refresh", interval, func() {
		if err := s.Refresh(ctx); err != nil {
			logger.Warn("performance data not refreshed", logs.ErrAttr(err))
		}
	})
}

// Runtime is the live process picture that no stored series can give.
type Runtime struct {
	UptimeSeconds int64  `json:"uptime_seconds"`
	Uptime        string `json:"uptime"`
	Goroutines    int    `json:"goroutines"`
	HeapMB        int64  `json:"heap_mb"`
	GCCycles      uint32 `json:"gc_cycles"`
}

func snapshotRuntime(since time.Time) Runtime {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	up := time.Since(since)
	return Runtime{
		UptimeSeconds: int64(up.Seconds()),
		Uptime:        up.Round(time.Second).String(),
		Goroutines:    runtime.NumGoroutine(),
		HeapMB:        int64(ms.HeapAlloc / (1 << 20)),
		GCCycles:      ms.NumGC,
	}
}
