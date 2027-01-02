// Package billing tracks the model token cost of every session and aggregates
// it so usage and spend can be reviewed per label, model, source, person and
// workflow.
//
// Data lives under Prefix in the state bucket: one rolling object per calendar
// month (usage-YYYY-MM.json) plus a recent-events feed (recent.json). Events
// are buffered in memory and merged into the stored aggregates with
// conditional writes, so several replicas can record concurrently without
// losing each other's turns. Pricing is synced daily from a single source of
// truth (PRICE_SOURCE_URL) and overridable via LLM_PRICE_OVERRIDES; price
// changes only affect future turns.
package billing

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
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

// Prefix is the object prefix the ledger is stored under.
const Prefix = "billing/"

// maxRecentEvents bounds the stored activity feed shown in the UI.
const maxRecentEvents = 500

// flushInterval is how often buffered events are merged into the bucket.
const flushInterval = 15 * time.Second

const (
	recentKey        = Prefix + "recent.json"
	maxMergeAttempts = 4
)

// Event is one billable model call; its cost is derived from the model and the tokens when it is recorded.
type Event struct {
	At time.Time `json:"at"`
	// Label is the label of the workflow or dashboard that ran, else the kind of session.
	Label              string        `json:"label"`
	Source             origin.Source `json:"source"`
	UserID             string        `json:"user_id,omitempty"`
	WorkflowID         string        `json:"workflow_id,omitempty"`
	WorkflowName       string        `json:"workflow_name,omitempty"`
	Model              string        `json:"model"`
	Requests           int           `json:"requests,omitempty"` // model calls behind an aggregated event; one when absent
	PromptTokens       int           `json:"prompt_tokens"`
	CachedPromptTokens int           `json:"cached_prompt_tokens,omitempty"`
	CacheWriteTokens   int           `json:"cache_write_tokens,omitempty"`
	CompletionTokens   int           `json:"completion_tokens"`
	TotalTokens        int           `json:"total_tokens"`
	CostUSD            float64       `json:"cost_usd"`
	Unpriced           bool          `json:"unpriced,omitempty"`
}

// Counts is a rolled-up tally shared by every aggregation dimension.
type Counts struct {
	Requests           int     `json:"requests"`
	PromptTokens       int64   `json:"prompt_tokens"`
	CachedPromptTokens int64   `json:"cached_prompt_tokens"`
	CacheWriteTokens   int64   `json:"cache_write_tokens"`
	CompletionTokens   int64   `json:"completion_tokens"`
	TotalTokens        int64   `json:"total_tokens"`
	CostUSD            float64 `json:"cost_usd"`
	Unpriced           int     `json:"unpriced"`
}

func (c *Counts) add(e Event) {
	c.Requests += max(e.Requests, 1)
	c.PromptTokens += int64(e.PromptTokens)
	c.CachedPromptTokens += int64(e.CachedPromptTokens)
	c.CacheWriteTokens += int64(e.CacheWriteTokens)
	c.CompletionTokens += int64(e.CompletionTokens)
	c.TotalTokens += int64(e.TotalTokens)
	c.CostUSD += e.CostUSD
	if e.Unpriced {
		c.Unpriced++
	}
}

// wfCounts is a per-workflow tally carrying display metadata.
type wfCounts struct {
	Label  string `json:"label"`
	Name   string `json:"name"`
	Counts        // embedded; flattened in JSON
}

type split struct {
	Labels    map[string]*Counts   `json:"labels"`
	Models    map[string]*Counts   `json:"models"`
	Sources   map[string]*Counts   `json:"sources"`
	Users     map[string]*Counts   `json:"users"`
	Workflows map[string]*wfCounts `json:"workflows"`
}

func (s *split) add(e Event) {
	bucket(&s.Labels, e.Label).add(e)
	bucket(&s.Models, e.Model).add(e)
	bucket(&s.Sources, string(e.Source)).add(e)
	if e.UserID != "" {
		bucket(&s.Users, e.UserID).add(e)
	}
	if e.WorkflowID != "" {
		s.workflow(e.Label+"/"+e.WorkflowID, e.Label, e.WorkflowName).add(e)
	}
}

func (s *split) workflow(key, label, name string) *wfCounts {
	wf := s.Workflows[key]
	if wf == nil {
		wf = &wfCounts{Label: label}
		if s.Workflows == nil {
			s.Workflows = map[string]*wfCounts{}
		}
		s.Workflows[key] = wf
	}
	if name != "" {
		wf.Name = name
	}
	return wf
}

func (s *split) merge(o *split, of func(*Counts) *Counts) {
	for _, d := range []struct {
		dst *map[string]*Counts
		src map[string]*Counts
	}{{&s.Labels, o.Labels}, {&s.Models, o.Models}, {&s.Sources, o.Sources}, {&s.Users, o.Users}} {
		for k, c := range d.src {
			bucket(d.dst, k).addCounts(of(c))
		}
	}
	for k, wf := range o.Workflows {
		s.workflow(k, wf.Label, wf.Name).addCounts(of(&wf.Counts))
	}
}

// monthData is the persisted shape of one calendar month.
type monthData struct {
	Month  string             `json:"month"`
	Totals Counts             `json:"totals"`
	Days   map[string]*Counts `json:"days"`
	split
	// DaySplits breaks down the days recorded since it exists.
	DaySplits map[string]*split `json:"day_splits,omitempty"`
}

// add tallies one event into every dimension of the month and of its day.
func (m *monthData) add(e Event) {
	day := window.Day(e.At)
	m.Totals.add(e)
	bucket(&m.Days, day).add(e)
	m.split.add(e)
	if m.DaySplits == nil {
		m.DaySplits = map[string]*split{}
	}
	if m.DaySplits[day] == nil {
		m.DaySplits[day] = &split{}
	}
	m.DaySplits[day].add(e)
}

func (m *monthData) splitDay(day string) *split {
	s := m.DaySplits[day]
	if s == nil {
		return nil
	}
	covered := 0
	for _, c := range s.Labels {
		covered += c.Requests
	}
	// Less when part of the day was recorded before splits existed.
	if covered != m.Days[day].Requests {
		return nil
	}
	return s
}

func (m *monthData) mergeWindow(w window.Window, out *split) (estimated string) {
	whole := func(c *Counts) *Counts { return c }
	if w.HasMonth(m.Month) {
		out.merge(&m.split, whole)
		return ""
	}
	var rest Counts
	for _, day := range slices.Sorted(maps.Keys(m.Days)) {
		if !w.Has(day) {
			continue
		}
		if s := m.splitDay(day); s != nil {
			out.merge(s, whole)
			continue
		}
		rest.addCounts(m.Days[day])
		estimated = day
	}
	if estimated != "" {
		// Days without a split of their own get their share of the month's.
		out.merge(&m.split, func(c *Counts) *Counts { return c.share(&rest, &m.Totals) })
	}
	return estimated
}

func monthObjectKey(month string) string { return Prefix + "usage-" + month + ".json" }

// Store aggregates usage events in memory and merges them into the bucket.
// Safe for concurrent use.
type Store struct {
	b *store.Backend

	mu      sync.RWMutex
	months  map[string]*monthData
	recent  []Event
	pending map[string][]Event
	// tags holds the ETag of each object as Refresh last read it.
	tags map[string]string

	resolveName func(userID string) string
}

// SetUserNameResolver installs a best-effort user ID → display name lookup
// used to label users in summaries. Nil or "" results leave the raw ID.
func (s *Store) SetUserNameResolver(fn func(userID string) string) {
	s.mu.Lock()
	s.resolveName = fn
	s.mu.Unlock()
}

// New constructs a Store over b, loading the stored aggregates.
func New(ctx context.Context, b *store.Backend) (*Store, error) {
	s := &Store{
		b:       b,
		months:  map[string]*monthData{},
		pending: map[string][]Event{},
		tags:    map[string]string{},
	}
	if err := s.load(ctx); err != nil {
		return nil, fmt.Errorf("load billing: %w", err)
	}
	if n := s.Months(); n > 0 {
		logger.Info("usage loaded", logs.MonthsAttr(n), logs.ObjectAttr(fmt.Sprint(b)))
	}
	return s, nil
}

// Months is the number of calendar months with recorded usage.
func (s *Store) Months() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.months)
}

// monthRe validates a month key read back from the bucket. Keys become the
// variable part of the usage-<month>.json object name on the next flush, so a
// hand-edited document must not be able to steer that write elsewhere.
var monthRe = regexp.MustCompile(`^\d{4}-\d{2}$`)

func bucket(m *map[string]*Counts, k string) *Counts {
	c := (*m)[k]
	if c == nil {
		c = &Counts{}
		if *m == nil {
			*m = map[string]*Counts{}
		}
		(*m)[k] = c
	}
	return c
}

// Record tallies one turn. Cost is computed from the model price table unless
// the caller already set CostUSD. Empty/zero-token events are ignored so the
// feed only reflects real spend. Never returns an error: billing must never
// break a turn.
func (s *Store) Record(e Event) {
	if e.TotalTokens == 0 && e.PromptTokens == 0 && e.CompletionTokens == 0 {
		return
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	e.Source = e.Source.OrDefault()
	if e.CostUSD == 0 {
		cost, ok := Cost(e.Model, Tokens{Input: e.PromptTokens, CacheRead: e.CachedPromptTokens, CacheWrite: e.CacheWriteTokens, Output: e.CompletionTokens})
		e.CostUSD = cost
		e.Unpriced = !ok
	}

	mk := window.Month(e.At)
	s.mu.Lock()
	m := s.months[mk]
	if m == nil {
		m = &monthData{Month: mk}
		s.months[mk] = m
	}
	m.add(e)
	s.recent = append(s.recent, e)
	if len(s.recent) > maxRecentEvents {
		s.recent = s.recent[len(s.recent)-maxRecentEvents:]
	}
	s.pending[mk] = append(s.pending[mk], e)
	s.mu.Unlock()
}

// StartFlusher merges buffered events into the bucket on a timer until stop is
// closed, then once more. The returned channel closes after that final flush.
func (s *Store) StartFlusher(stop <-chan struct{}) <-chan struct{} {
	return safego.Every("billing: flush", flushInterval, stop, func() { s.flush(context.Background()) })
}

func (s *Store) flush(ctx context.Context) {
	s.mu.Lock()
	pending := s.pending
	s.pending = map[string][]Event{}
	s.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	var flushed []Event
	for mk, evs := range pending {
		if err := s.mergeMonth(ctx, mk, evs); err != nil {
			logger.Error("a month of usage was not stored", logs.MonthAttr(mk), logs.ErrAttr(err))
			s.mu.Lock()
			s.pending[mk] = append(evs, s.pending[mk]...)
			s.mu.Unlock()
			continue
		}
		flushed = append(flushed, evs...)
	}
	if len(flushed) > 0 {
		if err := s.mergeRecent(ctx, flushed); err != nil {
			logger.Error("recent usage was not stored", logs.ErrAttr(err))
		}
	}
}

// mergeMonth folds evs into the stored month and adopts the merged result as
// the local view, so turns recorded by other replicas show up here too.
func (s *Store) mergeMonth(ctx context.Context, mk string, evs []Event) error {
	merged, err := store.Merge(ctx, s.b, monthObjectKey(mk), maxMergeAttempts, func(m *monthData) {
		m.Month = mk
		for _, e := range evs {
			m.add(e)
		}
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, e := range s.pending[mk] {
		merged.add(e)
	}
	s.months[mk] = merged
	s.mu.Unlock()
	return nil
}

// mergeRecent appends added to the stored activity feed and adopts the merged
// feed locally.
func (s *Store) mergeRecent(ctx context.Context, added []Event) error {
	merged, err := store.Merge(ctx, s.b, recentKey, maxMergeAttempts, func(list *[]Event) {
		*list = capRecent(append(*list, added...))
	})
	if err != nil {
		return err
	}
	list := *merged
	s.mu.Lock()
	for _, evs := range s.pending {
		list = append(list, evs...)
	}
	s.recent = capRecent(list)
	s.mu.Unlock()
	return nil
}

func capRecent(list []Event) []Event {
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
	if len(list) > maxRecentEvents {
		list = list[len(list)-maxRecentEvents:]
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
	// events put back: every other cached month still carries them from when
	// they were recorded, and applying them again would count them twice.
	for mk, m := range fresh {
		s.months[mk] = m
		for _, e := range s.pending[mk] {
			m.add(e)
		}
	}
	if !unchanged {
		// The feed, by contrast, is replaced wholesale, so everything buffered here
		// goes back on top of it.
		for _, evs := range s.pending {
			recent = append(recent, evs...)
		}
		s.recent = capRecent(recent)
		have[recentKey] = tag
	}
	s.tags = have
	return nil
}

func (s *Store) loadRecent(ctx context.Context, have string) ([]Event, string, error) {
	rec, tag, err := store.GetChangedJSON[[]Event](ctx, s.b, recentKey, have)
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
	err := store.LoadMatching(ctx, s.b, Prefix, "usage-", func(key string, m *monthData) {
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
	safego.Tick(ctx, "billing: refresh", interval, func() {
		if err := s.Refresh(ctx); err != nil {
			logger.Warn("usage not refreshed", logs.ErrAttr(err))
		}
	})
}

// Row pairs a key with its tally for sorted JSON output.
type Row struct {
	Key    string `json:"key"`
	Name   string `json:"name,omitempty"`
	Label  string `json:"label,omitempty"`
	Counts Counts `json:"counts"`
}

// TrendRow is the tally of one point of the spend chart.
type TrendRow struct {
	window.Point
	Counts Counts `json:"counts"`
}

// Summary is the aggregated view served to the UI for a trailing window.
type Summary struct {
	Days  int    `json:"days"`
	Since string `json:"since"`
	// EstimatedThrough is the last day whose part in the breakdowns is a share of its month's, having none of its own.
	EstimatedThrough string `json:"estimated_through,omitempty"`

	Totals     Counts      `json:"totals"`
	ByLabel    []Row       `json:"by_label"`
	ByModel    []Row       `json:"by_model"`
	BySource   []Row       `json:"by_source"`
	ByUser     []Row       `json:"by_user"`
	ByWorkflow []Row       `json:"by_workflow"`
	Daily      []TrendRow  `json:"daily"`
	Recent     []Event     `json:"recent"`
	Months     []string    `json:"months"`
	Pricing    PriceSource `json:"pricing"`
}

// Summarize aggregates the trailing `days` (UTC) into a single view. days<=0
// means the full retained history.
func (s *Store) Summarize(days int) Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	w := window.Last(days, now)
	out := Summary{Days: days, Since: w.Since, Daily: []TrendRow{}, Pricing: SourceInfo()}
	first := ""
	for _, m := range s.months {
		first = window.Earliest(first, m.Days)
	}
	points := w.Points(first, now, window.MaxBars)
	for _, p := range points {
		out.Daily = append(out.Daily, TrendRow{Point: p})
	}
	var by split
	// In order, so that an unchanged ledger gives the same bytes every time and the console's copy stays valid.
	out.Months = slices.Sorted(maps.Keys(s.months))
	for _, mk := range out.Months {
		m := s.months[mk]
		for _, day := range slices.Sorted(maps.Keys(m.Days)) {
			if !w.Has(day) {
				continue
			}
			out.Totals.addCounts(m.Days[day])
			if i := window.PointOf(points, day); i >= 0 {
				out.Daily[i].Counts.addCounts(m.Days[day])
			}
		}
		out.EstimatedThrough = max(out.EstimatedThrough, m.mergeWindow(w, &by))
	}
	out.ByLabel = rows(by.Labels)
	out.ByModel = rows(by.Models)
	out.BySource = rows(by.Sources)
	out.ByUser = rows(by.Users)
	out.ByWorkflow = wfRows(by.Workflows)
	s.labelUsers(out.ByUser)
	out.Recent = recentIn(s.recent, w)
	return out
}

func (c *Counts) addCounts(o *Counts) {
	c.Requests += o.Requests
	c.PromptTokens += o.PromptTokens
	c.CachedPromptTokens += o.CachedPromptTokens
	c.CacheWriteTokens += o.CacheWriteTokens
	c.CompletionTokens += o.CompletionTokens
	c.TotalTokens += o.TotalTokens
	c.CostUSD += o.CostUSD
	c.Unpriced += o.Unpriced
}

func (c *Counts) share(part, whole *Counts) *Counts {
	of := func(n, part, whole int64) int64 {
		if whole == 0 {
			return 0
		}
		return int64(math.Round(float64(n) * float64(part) / float64(whole)))
	}
	out := &Counts{
		Requests:           int(of(int64(c.Requests), int64(part.Requests), int64(whole.Requests))),
		PromptTokens:       of(c.PromptTokens, part.PromptTokens, whole.PromptTokens),
		CachedPromptTokens: of(c.CachedPromptTokens, part.CachedPromptTokens, whole.CachedPromptTokens),
		CacheWriteTokens:   of(c.CacheWriteTokens, part.CacheWriteTokens, whole.CacheWriteTokens),
		CompletionTokens:   of(c.CompletionTokens, part.CompletionTokens, whole.CompletionTokens),
		TotalTokens:        of(c.TotalTokens, part.TotalTokens, whole.TotalTokens),
		Unpriced:           int(of(int64(c.Unpriced), int64(part.Unpriced), int64(whole.Unpriced))),
	}
	if whole.CostUSD > 0 {
		out.CostUSD = c.CostUSD * part.CostUSD / whole.CostUSD
	}
	return out
}

func rows(m map[string]*Counts) []Row {
	out := make([]Row, 0, len(m))
	for k, c := range m {
		if *c == (Counts{}) {
			continue
		}
		if k == "" {
			k = "(unknown)"
		}
		out = append(out, Row{Key: k, Counts: *c})
	}
	sortRows(out)
	return out
}

// labelUsers fills Row.Name from the configured resolver. Called under the
// read lock; the resolver is expected to cache and never block for long.
func (s *Store) labelUsers(rows []Row) {
	if s.resolveName == nil {
		return
	}
	for i := range rows {
		if name := s.resolveName(rows[i].Key); name != "" && name != rows[i].Key {
			rows[i].Name = name
		}
	}
}

func wfRows(m map[string]*wfCounts) []Row {
	out := make([]Row, 0, len(m))
	for k, c := range m {
		if c.Counts != (Counts{}) {
			out = append(out, Row{Key: k, Name: c.Name, Label: c.Label, Counts: c.Counts})
		}
	}
	sortRows(out)
	return out
}

func sortRows(out []Row) {
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Counts.CostUSD != b.Counts.CostUSD:
			return a.Counts.CostUSD > b.Counts.CostUSD
		case a.Counts.TotalTokens != b.Counts.TotalTokens:
			return a.Counts.TotalTokens > b.Counts.TotalTokens
		}
		return a.Key < b.Key
	})
}

func recentIn(all []Event, w window.Window) []Event {
	out := make([]Event, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		if !w.Has(window.Day(all[i].At)) {
			continue
		}
		out = append(out, all[i])
		if len(out) >= 100 {
			break
		}
	}
	return out
}
