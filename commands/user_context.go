package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aws/smithy-go/document"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/queue"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/vectors"
)

// UserContextStore keeps each person's turns in the state bucket, recalls the ones that matter to a new question and builds the person's profile.
type UserContextStore struct {
	b      *store.Backend
	index  atomic.Pointer[vectors.Index]
	tasks  atomic.Pointer[queue.Queue]
	enrich atomic.Pointer[ProfileEnricher]
	budget atomic.Int64
}

// ProfileEnricher supplies what a profile needs beyond the stored turns; every answer is best-effort.
type ProfileEnricher interface {
	// Link returns the other keys the same person is stored under.
	Link(ctx context.Context, id string) []string
	Person(ctx context.Context, ids []string) PersonFacts
	// Channel says what the workspace knows of a channel; known is false when it could not be asked just now.
	Channel(ctx context.Context, id string) (facts ChannelFacts, known bool)
	// Repositories says what the organization's repositories are; known is false when they could not be listed just now.
	Repositories(ctx context.Context) (repos []RepositoryFacts, known bool)
	// Summarize writes the prose of a person, a channel or the organization; ErrNoSummarizer means nothing writes prose here, ErrSummarizerBusy that it cannot take the work now.
	Summarize(ctx context.Context, in SummaryInput) (string, error)
}

// SummaryInput is what prose is written from: the prose there is, the turns, newest first, and in Facts what else is known of the subject.
type SummaryInput struct {
	About   string
	Current string
	Turns   []UserContextTurn
	Facts   []SummaryFact
}

// SummaryFact is one named piece of what is known of a subject besides its turns.
type SummaryFact struct {
	Name string
	Text string
}

// The subjects prose is written about.
const (
	AboutPerson       = "person"
	AboutChannel      = "channel"
	AboutOrganization = "organization"
)

// ChannelFacts is what the workspace says about a channel: the label to show, or in Note the reason there is none, and whether everyone in the workspace can read it.
type ChannelFacts struct {
	Label  string `json:"label,omitempty"`
	Note   string `json:"note,omitempty"`
	Public bool   `json:"public"`
}

// The ways Summarize declines without blaming the person: nothing writes prose here, or the summarizer is busy or away.
var (
	ErrNoSummarizer   = errors.New("user context: no summarizer")
	ErrSummarizerBusy = errors.New("user context: summarizer busy or away")
)

// PersonFacts is what the platform knows about a person outside their turns.
type PersonFacts struct {
	Name     string `json:"name,omitempty"`
	Title    string `json:"title,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}

// UserContextLabel is the key segment every person's turns are stored under.
const UserContextLabel = "assistant"

// UserContextTTL is how long a person's turns survive without activity.
const UserContextTTL = 30 * 24 * time.Hour

const (
	userContextPrefix = "user-context/"
	userContextDocs   = userContextPrefix + UserContextLabel + "/"
	userProfilePrefix = "user-profiles/"
	vectorLabelField  = "label"

	// An indexed store keeps more history, because only the relevant part of it is recalled.
	userContextMaxEntries         = 50
	userContextMaxEntriesIndexed  = 200
	userContextMaxDocBytes        = 96 * 1024
	userContextMaxDocBytesIndexed = 512 * 1024
	userContextMaxAnswerLen       = 1200
	userContextMaxQuestionLen     = 800

	userContextTopK         = 8
	userContextSearchWindow = 90 * 24 * time.Hour
	// Cosine distance: a match must be close to the question and not much farther than the best match.
	userContextMaxDistance    = 0.6
	userContextDistanceSpread = 0.2

	userContextIndexTimeout = 30 * time.Second
	// Everything a recall fetches is optional, so a degraded embeddings or vector backend costs a request this much and no more.
	userContextReadTimeout = 20 * time.Second
	// A vector this young may belong to a document write still in flight, so the repair leaves it alone.
	userContextOrphanGrace = time.Hour

	userProfileMaxTurns     = 300
	userProfileMaxBytes     = 256 * 1024
	userProfileTopCounts    = 12
	userProfileWriteTimeout = 60 * time.Second

	// Prose costs a model call, so one pass asks for at most this many, rewrites one only when it is this old and stops asking after this many failures in a row.
	userProfileSummaryBudget   = 6
	userProfileSummaryMinAge   = 6 * time.Hour
	userProfileSummaryFailures = 3
	// Includes the wait for a planner with nothing else to do.
	userProfileSummaryTimeout = 10 * time.Minute
	// A person whose prose failed is asked again once their turns change or this long after.
	userProfileSummaryBackoff = 24 * time.Hour
	// The prose is written from this many of the newest questions, each cut to this length, without the answers.
	userProfileSummaryTurns    = 20
	userProfileSummaryQuestion = 160
)

var (
	safeIDRe      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	userIDCleanRe = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// UserContextID maps a Slack ID or an email address to a stable identifier that is safe inside a key.
func UserContextID(user string) string {
	user = strings.TrimSpace(user)
	if user == "" {
		return ""
	}
	if safeIDRe.MatchString(user) {
		return user
	}
	lower := strings.ToLower(user)
	slug := strings.Trim(userIDCleanRe.ReplaceAllString(lower, "_"), "_")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	sum := sha256.Sum256([]byte(lower))
	return slug + "-" + hex.EncodeToString(sum[:4])
}

type userContextDoc struct {
	Entries []userContextEntry `json:"entries"`
}

type userContextEntry struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Channel  string    `json:"c,omitempty"`
	Question string    `json:"q"`
	Answer   string    `json:"a"`
}

func (e userContextEntry) turn(identity string) UserContextTurn {
	return UserContextTurn{ID: e.ID, Identity: identity, At: e.At, Channel: e.Channel, Question: e.Question, Answer: e.Answer}
}

func (d *userContextDoc) size() int {
	n := 0
	for _, e := range d.Entries {
		n += len(e.Question) + len(e.Answer) + 96
	}
	return n
}

// UserContextRecall is what a new request is told about the person asking; Turns are oldest first.
type UserContextRecall struct {
	Profile string
	Turns   []UserContextTurn
}

// NewUserContextStore returns a store over b; without an index, recall goes by recency until SetIndex installs one.
func NewUserContextStore(b *store.Backend, index *vectors.Index) *UserContextStore {
	s := &UserContextStore{b: b}
	s.index.Store(index)
	return s
}

// SetIndex switches recall to the given vector index, or back to recency with nil.
func (s *UserContextStore) SetIndex(index *vectors.Index) {
	if s != nil {
		s.index.Store(index)
	}
}

// SetEnricher installs what profiles are built with beyond the stored turns; without one they are counted but not described.
func (s *UserContextStore) SetEnricher(e ProfileEnricher) {
	if s != nil && e != nil {
		s.enrich.Store(&e)
	}
}

func (s *UserContextStore) enricher() ProfileEnricher {
	if s == nil {
		return nil
	}
	if e := s.enrich.Load(); e != nil {
		return *e
	}
	return nil
}

// SetSummaryBudget sets how many profiles one hourly pass may ask prose for; n below one keeps the default.
func (s *UserContextStore) SetSummaryBudget(n int) {
	if s != nil && n > 0 {
		s.budget.Store(int64(n))
	}
}

func (s *UserContextStore) summaryBudget() int {
	if n := s.budget.Load(); n > 0 {
		return int(n)
	}
	return userProfileSummaryBudget
}

// Semantic reports whether recall is similarity-based.
func (s *UserContextStore) Semantic() bool { return s != nil && s.index.Load() != nil }

func userContextKey(userID string) string {
	if !safeIDRe.MatchString(userID) {
		return ""
	}
	return userContextDocs + userID + ".json"
}

func docUser(key string) (string, bool) {
	name, under := strings.CutPrefix(key, userContextDocs)
	userID, isJSON := strings.CutSuffix(name, ".json")
	return userID, under && isJSON && safeIDRe.MatchString(userID)
}

func vectorKeyPrefix(userID string) string { return UserContextLabel + "/" + userID + "/" }

func profileKey(id string) string { return userProfilePrefix + id + ".json" }

func (s *UserContextStore) read(ctx context.Context, userID string) (userContextDoc, int64, error) {
	key := userContextKey(userID)
	if key == "" {
		return userContextDoc{}, 0, nil
	}
	body, _, err := s.b.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return userContextDoc{}, 0, nil
	}
	if err != nil {
		return userContextDoc{}, 0, err
	}
	var doc userContextDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return userContextDoc{}, 0, fmt.Errorf("decode %s: %w", key, err)
	}
	return doc, int64(len(body)), nil
}

// WrittenProfile returns the person's written profile, or "" when there is none.
func (s *UserContextStore) WrittenProfile(ctx context.Context, userID string) string {
	if s == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, userContextReadTimeout)
	defer cancel()
	if prof := s.cachedProfile(ctx, []string{UserContextID(userID)}); prof != nil {
		return prof.Summary
	}
	return ""
}

// Recall returns the person's written profile and at most n of their earlier requests, oldest first: the latest and those closest to question, or the latest n when there is no vector index to ask.
func (s *UserContextStore) Recall(ctx context.Context, userID, question string, n int) UserContextRecall {
	var out UserContextRecall
	if s == nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, userContextReadTimeout)
	defer cancel()
	userID = UserContextID(userID)
	ids := []string{userID}
	prof := s.cachedProfile(ctx, ids)
	if prof != nil {
		out.Profile = prof.Summary
		if len(prof.Identities) > 0 {
			ids = prof.Identities
		}
	}
	doc, _, err := s.read(ctx, userID)
	if err != nil {
		contextLogger.Warn("what is remembered of a person could not be read", logs.UserAttr(userID), logs.ErrAttr(err))
	}
	turns := slices.DeleteFunc(mergedTurns(doc, prof, userID), func(t UserContextTurn) bool { return strings.TrimSpace(t.Question) == "" })
	out.Turns = lastTurns(turns, n)
	if index := s.index.Load(); index != nil && len(out.Turns) > 0 && strings.TrimSpace(question) != "" {
		picked, err := s.relevant(ctx, index, ids, question, turns, n)
		if err != nil {
			contextLogger.Warn("semantic retrieval failed", logs.UserAttr(userID), logs.ErrAttr(err))
		} else {
			out.Turns = picked
		}
	}
	return out
}

// The person's own document is the authority for the identity it is keyed by; the profile only adds the turns recorded under their other identities.
func mergedTurns(doc userContextDoc, prof *UserContextProfile, userID string) []UserContextTurn {
	out := make([]UserContextTurn, 0, len(doc.Entries))
	seen := make(map[string]bool, len(doc.Entries))
	for _, e := range doc.Entries {
		seen[e.ID] = true
		out = append(out, e.turn(userID))
	}
	if prof != nil {
		for _, t := range prof.Turns {
			if t.Identity != userID && !seen[t.ID] {
				seen[t.ID] = true
				out = append(out, t)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

func lastTurns(turns []UserContextTurn, n int) []UserContextTurn {
	return turns[len(turns)-min(max(n, 0), len(turns)):]
}

func idSet(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func searchFilter(ids []string) map[string]any {
	since := time.Now().Add(-userContextSearchWindow).Unix()
	return vectors.And(vectors.Eq(map[string]any{vectorLabelField: UserContextLabel}), vectors.Gte("at", since), vectors.In("user", ids))
}

func keepClose(index *vectors.Index, matches []vectors.Match) []vectors.Match {
	var out []vectors.Match
	best := float32(-1)
	for _, m := range matches {
		d := index.CosineDistance(m.Distance)
		if best < 0 || d < best {
			best = d
		}
	}
	for _, m := range matches {
		d := index.CosineDistance(m.Distance)
		if d <= userContextMaxDistance && d <= best+userContextDistanceSpread {
			out = append(out, m)
		}
	}
	return out
}

func (s *UserContextStore) relevant(ctx context.Context, index *vectors.Index, ids []string, question string, turns []UserContextTurn, n int) ([]UserContextTurn, error) {
	matches, err := index.Query(ctx, question, userContextTopK, searchFilter(ids))
	if err != nil {
		return nil, err
	}
	matches = keepClose(index, matches)
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].Distance < matches[j].Distance })
	byID := make(map[string]UserContextTurn, len(turns))
	for _, t := range turns {
		byID[t.ID] = t
	}
	mine := idSet(ids)
	asked := map[string]bool{}
	picked := make([]UserContextTurn, 0, n)
	take := func(t UserContextTurn) {
		q := strings.ToLower(strings.Join(strings.Fields(t.Question), " "))
		if len(picked) < n && !asked[q] {
			asked[q] = true
			picked = append(picked, t)
		}
	}
	take(turns[len(turns)-1])
	for _, m := range matches {
		parts := strings.Split(m.Key, "/")
		if len(parts) != 3 || parts[0] != UserContextLabel || !mine[parts[1]] {
			continue
		}
		if t, ok := byID[parts[2]]; ok {
			take(t)
		}
	}
	for i := len(turns) - 2; i >= 0 && len(picked) < n; i-- {
		take(turns[i])
	}
	sort.SliceStable(picked, func(i, j int) bool { return picked[i].At.Before(picked[j].At) })
	return picked, nil
}

// UserContextTurn is one remembered turn; Identity is the key it was recorded under.
type UserContextTurn struct {
	ID       string    `json:"id"`
	Identity string    `json:"identity,omitempty"`
	At       time.Time `json:"at"`
	Channel  string    `json:"channel,omitempty"`
	Question string    `json:"question"`
	Answer   string    `json:"answer"`
}

// UserContextCount is one thing a person's turns keep touching and how often; Note says why Label is missing.
type UserContextCount struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	Count int    `json:"count"`
	Note  string `json:"note,omitempty"`
}

// UserContextMetrics is what the turns say about a person by counting; UnnamedChannels is how many of Channels the workspace would not name.
type UserContextMetrics struct {
	Turns           int                `json:"turns"`
	Channels        []UserContextCount `json:"channels,omitempty"`
	Repos           []UserContextCount `json:"repos,omitempty"`
	FirstSeen       time.Time          `json:"first_seen,omitempty"`
	LastSeen        time.Time          `json:"last_seen,omitempty"`
	ActiveDays      int                `json:"active_days"`
	PerWeek         float64            `json:"per_week"`
	BusiestHour     int                `json:"busiest_hour"`
	UnnamedChannels int                `json:"unnamed_channels,omitempty"`
}

// UserContextProfile is one person's turns across the identities they are known by, newest first, with the counts and the written profile made from them.
type UserContextProfile struct {
	Identities []string           `json:"identities"`
	Person     PersonFacts        `json:"person"`
	Metrics    UserContextMetrics `json:"metrics"`
	Turns      []UserContextTurn  `json:"turns"`
	Bytes      int64              `json:"bytes"`
	Updated    time.Time          `json:"updated"`
	// Summary is the written profile; SummaryFor is the Fingerprint it was written from.
	Summary    string    `json:"summary,omitempty"`
	SummaryAt  time.Time `json:"summary_at,omitempty"`
	SummaryFor string    `json:"summary_for,omitempty"`
	// SummaryFailedFor is the Fingerprint whose prose last failed, at SummaryFailedAt.
	SummaryFailedAt  time.Time `json:"summary_failed_at,omitempty"`
	SummaryFailedFor string    `json:"summary_failed_for,omitempty"`
	// Fingerprint covers the identities and the turns, not when the profile was built.
	Fingerprint string `json:"fingerprint,omitempty"`

	// Taken from the store's configuration on every read and never stored.
	Semantic      bool `json:"semantic"`
	RetentionDays int  `json:"retention_days"`
	MaxTurns      int  `json:"max_turns"`
}

func (p *UserContextProfile) trim() { p.Turns = newestTurns(p.Turns) }

// newestTurns cuts turns, newest first, to what one document keeps.
func newestTurns(turns []UserContextTurn) []UserContextTurn {
	if len(turns) > userProfileMaxTurns {
		turns = turns[:userProfileMaxTurns]
	}
	size := 0
	for _, t := range turns {
		size += len(t.Question) + len(t.Answer) + 128
	}
	for len(turns) > 1 && size > userProfileMaxBytes {
		last := turns[len(turns)-1]
		size -= len(last.Question) + len(last.Answer) + 128
		turns = turns[:len(turns)-1]
	}
	return turns
}

// prose points at the summary a document carries and at the record of what it was written from.
type prose struct {
	about                          string
	summary, writtenFor, failedFor *string
	at, failedAt                   *time.Time
	fingerprint                    string
}

// summarized is a document whose prose is written from its turns.
type summarized interface{ prose() prose }

func (p *UserContextProfile) prose() prose {
	return prose{AboutPerson, &p.Summary, &p.SummaryFor, &p.SummaryFailedFor, &p.SummaryAt, &p.SummaryFailedAt, p.Fingerprint}
}

func (p *UserContextProfile) stamp() {
	h := sha256.New()
	for _, id := range p.Identities {
		_, _ = h.Write([]byte(id + "\x00"))
	}
	for _, t := range p.Turns {
		_, _ = h.Write([]byte(t.ID + "\x00"))
	}
	p.Fingerprint = hex.EncodeToString(h.Sum(nil)[:16])
	p.Updated = time.Now().UTC()
}

func (p *UserContextProfile) insert(turn UserContextTurn, ids []string) bool {
	at := len(p.Turns)
	for i, t := range p.Turns {
		if t.ID == turn.ID {
			return false
		}
		if at == len(p.Turns) && turn.At.After(t.At) {
			at = i
		}
	}
	p.Turns = slices.Insert(p.Turns, at, turn)
	p.Bytes += int64(len(turn.Question) + len(turn.Answer) + 96)
	if len(ids) > len(p.Identities) {
		p.Identities = ids
	}
	p.trim()
	// Recounted, not adjusted: trim may have dropped turns. Names already resolved are reused, so nothing is asked of Slack here.
	p.Metrics = countMetrics(p.Turns, knownLabels(p.Metrics))
	p.stamp()
	return true
}

func (s *UserContextStore) describe(p *UserContextProfile) {
	p.Semantic = s.Semantic()
	p.RetentionDays = int(UserContextTTL / (24 * time.Hour))
	p.MaxTurns = userContextMaxEntries
	if p.Semantic {
		p.MaxTurns = userContextMaxEntriesIndexed
	}
	if p.Identities == nil {
		p.Identities = []string{}
	}
	if p.Turns == nil {
		p.Turns = []UserContextTurn{}
	}
}

// identities returns every key of the same person, sorted so that one person always yields the same set.
func (s *UserContextStore) identities(ctx context.Context, ids []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids)+1)
	add := func(raw string) {
		id := UserContextID(raw)
		if id == "" || seen[id] || !safeIDRe.MatchString(id) {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range ids {
		add(id)
	}
	if e := s.enricher(); e != nil {
		for _, id := range slices.Clone(out) {
			for _, alias := range e.Link(ctx, id) {
				add(alias)
			}
		}
	}
	sort.Strings(out)
	return out
}

// Profile returns the person's stored profile, building it from their documents and caching it when none is stored.
func (s *UserContextStore) Profile(ctx context.Context, ids []string) (UserContextProfile, error) {
	var expanded []string
	if s != nil {
		expanded = s.identities(ctx, ids)
	}
	if len(expanded) == 0 {
		var none UserContextProfile
		s.describe(&none)
		return none, nil
	}
	if prof := s.cachedProfile(ctx, expanded); prof != nil {
		s.describe(prof)
		return *prof, nil
	}
	prof, err := s.aggregate(ctx, expanded, nil)
	s.describe(&prof)
	if err != nil || len(prof.Turns) == 0 {
		return prof, err
	}
	safego.Go("user context: cache profile", func() {
		wctx, cancel := context.WithTimeout(context.Background(), userProfileWriteTimeout)
		defer cancel()
		if _, err := s.writeProfile(wctx, prof); err != nil {
			contextLogger.Warn("the profile cache was not written", logs.ErrAttr(err))
		}
	})
	return prof, nil
}

func (s *UserContextStore) cachedProfile(ctx context.Context, ids []string) *UserContextProfile {
	for _, id := range ids {
		if !safeIDRe.MatchString(id) {
			continue
		}
		prof, _, err := store.GetJSON[UserContextProfile](ctx, s.b, profileKey(id))
		if err == nil {
			return prof
		}
		if !errors.Is(err, store.ErrNotFound) {
			contextLogger.Warn("a profile could not be read", identityAttr(id), logs.ErrAttr(err))
		}
	}
	return nil
}

// Only full github.com URLs count as repositories: a bare owner/name in prose is as often a path or a ratio.
var repoRe = regexp.MustCompile(`(?:^|[^\w.-])(?:www\.)?github\.com/([A-Za-z0-9_.\-]{1,64})/([A-Za-z0-9_.\-]{1,64})`)

func countTop(tally map[string]int, labels map[string]string, n int) []UserContextCount {
	out := make([]UserContextCount, 0, len(tally))
	for name, count := range tally {
		out = append(out, UserContextCount{Name: name, Label: labels[name], Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func (s *UserContextStore) measure(ctx context.Context, turns []UserContextTurn, prev UserContextMetrics) UserContextMetrics {
	m := countMetrics(turns, knownLabels(prev))
	if e := s.enricher(); e != nil {
		for i := range m.Channels {
			if m.Channels[i].Label == "" {
				facts, _ := e.Channel(ctx, m.Channels[i].Name)
				m.Channels[i].Label, m.Channels[i].Note = facts.Label, facts.Note
			}
		}
	}
	m.countUnnamed()
	return m
}

func (m *UserContextMetrics) countUnnamed() {
	m.UnnamedChannels = 0
	for _, c := range m.Channels {
		if c.Label == "" {
			m.UnnamedChannels++
		}
	}
}

func knownLabels(m UserContextMetrics) map[string]string {
	out := make(map[string]string, len(m.Channels))
	for _, c := range m.Channels {
		if c.Label != "" {
			out[c.Name] = c.Label
		}
	}
	return out
}

// namedRepos lists the repositories a turn links to, each once.
func namedRepos(t UserContextTurn) []string {
	var out []string
	for _, m := range repoRe.FindAllStringSubmatch(t.Question+"\n"+t.Answer, -1) {
		if repo := m[1] + "/" + strings.TrimSuffix(m[2], ".git"); !slices.Contains(out, repo) {
			out = append(out, repo)
		}
	}
	return out
}

// countMetrics resolves no channel name itself, so it can run inside a conditional write.
func countMetrics(turns []UserContextTurn, names map[string]string) UserContextMetrics {
	m := UserContextMetrics{Turns: len(turns)}
	if len(turns) == 0 {
		return m
	}
	channels, repos, days := map[string]int{}, map[string]int{}, map[string]bool{}
	var hours [24]int
	for _, t := range turns {
		if t.Channel != "" {
			channels[t.Channel]++
		}
		for _, repo := range namedRepos(t) {
			repos[repo]++
		}
		days[t.At.UTC().Format("2006-01-02")] = true
		hours[t.At.UTC().Hour()]++
		if m.FirstSeen.IsZero() || t.At.Before(m.FirstSeen) {
			m.FirstSeen = t.At
		}
		if t.At.After(m.LastSeen) {
			m.LastSeen = t.At
		}
	}
	m.Channels = countTop(channels, names, userProfileTopCounts)
	m.Repos = countTop(repos, nil, userProfileTopCounts)
	m.ActiveDays = len(days)
	for h, n := range hours {
		if n > hours[m.BusiestHour] {
			m.BusiestHour = h
		}
	}
	weeks := m.LastSeen.Sub(m.FirstSeen).Hours() / (24 * 7)
	if weeks < 1 {
		weeks = 1
	}
	m.PerWeek = float64(len(turns)) / weeks
	m.countUnnamed()
	return m
}

// aggregate reads the document of every identity, or only of those has names when the caller already knows which exist.
func (s *UserContextStore) aggregate(ctx context.Context, ids []string, has map[string]bool) (UserContextProfile, error) {
	out := UserContextProfile{Identities: ids, Turns: []UserContextTurn{}}
	for _, id := range ids {
		if has != nil && !has[id] {
			continue
		}
		doc, size, err := s.read(ctx, id)
		if err != nil {
			return out, err
		}
		if len(doc.Entries) == 0 {
			continue
		}
		for _, e := range doc.Entries {
			out.Turns = append(out.Turns, e.turn(id))
		}
		out.Bytes += size
	}
	sort.SliceStable(out.Turns, func(i, j int) bool { return out.Turns[i].At.After(out.Turns[j].At) })
	out.trim()
	out.Metrics = s.measure(ctx, out.Turns, out.Metrics)
	if e := s.enricher(); e != nil {
		out.Person = e.Person(ctx, ids)
	}
	out.stamp()
	return out, nil
}

// sameContent compares everything that is stored except the build time, so a profile whose turns are unchanged is still rewritten when its counts, person or prose are not.
func sameContent(a, b *UserContextProfile) bool {
	x, y := *a, *b
	x.Updated, y.Updated = time.Time{}, time.Time{}
	xb, err := json.Marshal(x)
	if err != nil {
		return false
	}
	yb, err := json.Marshal(y)
	if err != nil {
		return false
	}
	return bytes.Equal(xb, yb)
}

func (s *UserContextStore) writeProfile(ctx context.Context, prof UserContextProfile) (int, error) {
	// Stored, these would differ between the writer that filled them in and the one that did not, and the two would overwrite each other forever.
	prof.Semantic, prof.RetentionDays, prof.MaxTurns = false, 0, 0
	var firstErr error
	written := 0
	for _, id := range prof.Identities {
		if !safeIDRe.MatchString(id) {
			continue
		}
		changed := false
		err := updateDoc(ctx, s.b, profileKey(id), func(d *UserContextProfile) bool {
			next := prof
			// A profile built without its prose must not erase the prose that is stored, nor the record of a failed attempt.
			if next.Summary == "" {
				next.Summary, next.SummaryAt, next.SummaryFor = d.Summary, d.SummaryAt, d.SummaryFor
				if next.SummaryFailedFor == "" {
					next.SummaryFailedAt, next.SummaryFailedFor = d.SummaryFailedAt, d.SummaryFailedFor
				}
			}
			if changed = !sameContent(d, &next); changed {
				*d = next
			}
			return changed
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if changed {
			written++
		}
	}
	return written, firstErr
}

// noteProfileTurn merges inside the conditional write, so two replicas recording turns of one person cannot lose one another's.
func (s *UserContextStore) noteProfileTurn(ctx context.Context, userID string, entry userContextEntry) error {
	ids := s.identities(ctx, []string{userID})
	if len(ids) == 0 {
		return nil
	}
	turn := entry.turn(UserContextID(userID))
	uncached := false
	for _, id := range ids {
		err := updateDoc(ctx, s.b, profileKey(id), func(d *UserContextProfile) bool {
			if len(d.Turns) == 0 && len(d.Identities) == 0 {
				uncached = true
				return false
			}
			return d.insert(turn, ids)
		})
		if err != nil {
			return err
		}
	}
	if !uncached {
		return nil
	}
	prof, err := s.aggregate(ctx, ids, nil)
	if err != nil || len(prof.Turns) == 0 {
		return err
	}
	_, err = s.writeProfile(ctx, prof)
	return err
}

func staleSummary(d summarized, minAge time.Duration) bool {
	p := d.prose()
	if strings.TrimSpace(*p.summary) == "" {
		return true
	}
	return *p.writtenFor != p.fingerprint && time.Since(*p.at) >= minAge
}

func summaryDue(d summarized) bool { return dueAfter(d, userProfileSummaryMinAge) }

func dueAfter(d summarized, minAge time.Duration) bool {
	p := d.prose()
	if *p.failedFor == p.fingerprint && time.Since(*p.failedAt) < userProfileSummaryBackoff {
		return false
	}
	return staleSummary(d, minAge)
}

func summaryTurns(turns []UserContextTurn) []UserContextTurn {
	out := make([]UserContextTurn, 0, min(len(turns), userProfileSummaryTurns))
	for _, t := range turns {
		if len(out) == userProfileSummaryTurns {
			break
		}
		q := text.Truncate(strings.TrimSpace(t.Question), userProfileSummaryQuestion)
		if q == "" {
			continue
		}
		t.Question, t.Answer = q, ""
		out = append(out, t)
	}
	return out
}

func (s *UserContextStore) summarize(ctx context.Context, d summarized, turns []UserContextTurn, facts []SummaryFact) error {
	e := s.enricher()
	if e == nil {
		return ErrNoSummarizer
	}
	ctx, cancel := context.WithTimeout(ctx, userProfileSummaryTimeout)
	defer cancel()
	p := d.prose()
	text, err := e.Summarize(ctx, SummaryInput{About: p.about, Current: *p.summary, Turns: turns, Facts: facts})
	if err != nil {
		return err
	}
	if text = strings.TrimSpace(text); text == "" {
		return errors.New("the summarizer returned no text")
	}
	*p.summary, *p.at, *p.writtenFor = text, time.Now().UTC(), p.fingerprint
	*p.failedAt, *p.failedFor = time.Time{}, ""
	return nil
}

type summaryPass struct {
	budget, written, failed, waiting, failedInARow int
	noSummarizer, busy                             bool
	firstFailure                                   error
}

func (sp *summaryPass) write(ctx context.Context, s *UserContextStore, d summarized, turns []UserContextTurn, facts ...SummaryFact) {
	switch {
	case sp.noSummarizer:
		return
	case sp.busy || sp.budget <= 0 || sp.failedInARow >= userProfileSummaryFailures:
		sp.waiting++
		return
	}
	sp.budget--
	switch err := s.summarize(ctx, d, turns, facts); {
	case err == nil:
		sp.written++
		sp.failedInARow = 0
	case errors.Is(err, ErrNoSummarizer):
		sp.noSummarizer = true
	case errors.Is(err, ErrSummarizerBusy), ctx.Err() != nil:
		sp.busy = true
		sp.waiting++
	default:
		sp.failed++
		sp.failedInARow++
		p := d.prose()
		*p.failedAt, *p.failedFor = time.Now().UTC(), p.fingerprint
		if sp.firstFailure == nil {
			sp.firstFailure = err
		}
	}
}

// groupIdentities folds identities into people by union, because a link resolves one way only: a Slack ID knows its email key, the key cannot be turned back.
func (s *UserContextStore) groupIdentities(ctx context.Context, ids []string) [][]string {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		p, ok := parent[x]
		if !ok {
			parent[x] = x
			return x
		}
		if p != x {
			parent[x] = find(p)
		}
		return parent[x]
	}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[ra] = rb
		}
	}
	for _, id := range ids {
		find(id)
		for _, alias := range s.identities(ctx, []string{id}) {
			union(id, alias)
		}
	}
	keys := make([]string, 0, len(parent))
	for id := range parent {
		keys = append(keys, id)
	}
	byRoot := map[string][]string{}
	for _, id := range keys {
		root := find(id)
		byRoot[root] = append(byRoot[root], id)
	}
	out := make([][]string, 0, len(byRoot))
	for _, group := range byRoot {
		sort.Strings(group)
		out = append(out, group)
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// rebuildProfiles returns everyone whose turns it read; complete is false when some could not be read, so that what is built from them is left as it stands.
func (s *UserContextStore) rebuildProfiles(ctx context.Context) (askers []asker, complete bool) {
	objs, err := s.b.List(ctx, userContextDocs)
	if err != nil {
		contextLogger.Warn("profile rebuild: the profiles could not be listed", logs.ErrAttr(err))
		return nil, false
	}
	complete = true
	has := map[string]bool{}
	sources := make([]string, 0, len(objs))
	for _, o := range objs {
		if userID, ok := docUser(o.Key); ok && !has[userID] {
			has[userID] = true
			sources = append(sources, userID)
		}
	}
	expected := map[string]bool{}
	people, written := 0, 0
	summaries := summaryPass{budget: s.summaryBudget()}
	unnamed := map[string]string{}
	for _, ids := range s.groupIdentities(ctx, sources) {
		if ctx.Err() != nil {
			return nil, false
		}
		prof, err := s.aggregate(ctx, ids, has)
		if err != nil {
			// What could not be read is not gone, so its stored profile is kept out of the sweep below.
			for _, id := range ids {
				expected[profileKey(id)] = true
			}
			complete = false
			contextLogger.Warn("profile rebuild failed for some people", logs.CountAttr(len(ids)), logs.ErrAttr(err))
			continue
		}
		if len(prof.Turns) == 0 {
			continue
		}
		people++
		for _, id := range prof.Identities {
			expected[profileKey(id)] = true
		}
		if cached := s.cachedProfile(ctx, prof.Identities); cached != nil {
			prof.Summary, prof.SummaryAt, prof.SummaryFor = cached.Summary, cached.SummaryAt, cached.SummaryFor
			prof.SummaryFailedAt, prof.SummaryFailedFor = cached.SummaryFailedAt, cached.SummaryFailedFor
		}
		if turns := summaryTurns(prof.Turns); len(turns) > 0 && summaryDue(&prof) {
			summaries.write(ctx, s, &prof, turns)
		}
		for _, c := range prof.Metrics.Channels {
			if c.Label == "" {
				unnamed[c.Name] = c.Note
			}
		}
		n, err := s.writeProfile(ctx, prof)
		if err != nil {
			contextLogger.Warn("a profile was not written", logs.ErrAttr(err))
		}
		written += n
		askers = append(askers, askerOf(&prof))
	}
	if len(unnamed) > 0 {
		ids := make([]string, 0, len(unnamed))
		for id := range unnamed {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		contextLogger.Warn("channels could not be named", logs.CountAttr(len(ids)), channelsAttr(ids), logs.ReasonAttr(unnamed[ids[0]]))
	}
	stale, err := s.b.List(ctx, userProfilePrefix)
	if err != nil {
		contextLogger.Warn("profile sweep: the profiles could not be listed", logs.ErrAttr(err))
		return askers, complete
	}
	removed := 0
	for _, o := range stale {
		if expected[o.Key] || !strings.HasSuffix(o.Key, ".json") {
			continue
		}
		if err := s.b.Delete(ctx, o.Key, ""); err != nil {
			contextLogger.Warn("a stale profile could not be deleted", logs.ObjectAttr(o.Key), logs.ErrAttr(err))
			continue
		}
		removed++
	}
	// One line for every pass, failures included: nothing due, a failing summarizer and a spent budget read differently only when counted apart.
	contextLogger.Info("profile pass done", peopleAttr(people), writtenAttr(written), summarisedAttr(summaries.written), summaryFailuresAttr(summaries.failed), summariesWaitingAttr(summaries.waiting), staleRemovedAttr(removed), summarizerBusyAttr(summaries.busy), logs.ErrAttr(summaries.firstFailure))
	return askers, complete
}

// QueueTopic is the deferred-work topic a finished turn's memory is written through.
const QueueTopic = "user-context"

const queueAppendTimeout = 2 * time.Minute

// appendTask carries the entry ID, so a redelivered task recognises the write it already made.
type appendTask struct {
	User    string    `json:"user"`
	Entry   string    `json:"entry"`
	At      time.Time `json:"at"`
	Channel string    `json:"channel,omitempty"`
	Q       string    `json:"q,omitempty"`
	A       string    `json:"a,omitempty"`
}

// UseQueue defers the write of a finished turn to the durable queue, so it survives the replica that produced it.
func (s *UserContextStore) UseQueue(q *queue.Queue) {
	if s == nil || q == nil {
		return
	}
	s.tasks.Store(q)
	q.Register(QueueTopic, queue.Options{Timeout: queueAppendTimeout, MaxAttempts: 4}, s.runAppendTask)
}

func (s *UserContextStore) runAppendTask(ctx context.Context, payload []byte) error {
	var t appendTask
	if err := json.Unmarshal(payload, &t); err != nil {
		return err
	}
	entry := userContextEntry{ID: t.Entry, At: t.At, Channel: t.Channel, Question: t.Q, Answer: t.A}
	dropped, err := s.appendEntry(ctx, t.User, entry)
	if err != nil {
		return err
	}
	if err := s.indexEntry(ctx, t.User, entry, dropped); err != nil {
		return err
	}
	// The hourly rebuild repairs the profile, so a failure here is logged and not retried with the whole task.
	if err := s.noteProfileTurn(ctx, t.User, entry); err != nil {
		contextLogger.Warn("a profile was not updated", logs.UserAttr(t.User), logs.ErrAttr(err))
	}
	return nil
}

// Append records a finished turn of the person, through the queue when one is attached; a turn without an answer is not memory and is dropped.
func (s *UserContextStore) Append(ctx context.Context, userID, channelID, question, answer string) {
	if s == nil {
		return
	}
	userID = UserContextID(userID)
	if userContextKey(userID) == "" {
		return
	}
	question = text.Truncate(strings.TrimSpace(question), userContextMaxQuestionLen)
	answer = text.Truncate(strings.TrimSpace(answer), userContextMaxAnswerLen)
	if answer == "" {
		return
	}
	id, err := store.NewID()
	if err != nil {
		contextLogger.Error("an id could not be generated", logs.ErrAttr(err))
		return
	}
	entry := userContextEntry{ID: id, At: time.Now().UTC(), Channel: channelID, Question: question, Answer: answer}

	if q := s.tasks.Load(); q != nil {
		task := appendTask{User: userID, Entry: entry.ID, At: entry.At, Channel: channelID, Q: question, A: answer}
		err := q.Enqueue(ctx, QueueTopic, task)
		if err == nil {
			return
		}
		contextLogger.Warn("a turn could not be queued, so it is written here", logs.ErrAttr(err))
	}

	dropped, err := s.appendEntry(ctx, userID, entry)
	if err != nil {
		contextLogger.Error("a turn was not written", logs.UserAttr(userID), logs.ErrAttr(err))
		return
	}
	safego.Go("user context: index", func() {
		ictx, cancel := context.WithTimeout(context.Background(), userContextIndexTimeout)
		defer cancel()
		if err := s.indexEntry(ictx, userID, entry, dropped); err != nil {
			contextLogger.Warn("a turn was not indexed", logs.UserAttr(userID), logs.ErrAttr(err))
		}
		if err := s.noteProfileTurn(ictx, userID, entry); err != nil {
			contextLogger.Warn("a profile was not updated", logs.UserAttr(userID), logs.ErrAttr(err))
		}
	})
}

// appendEntry leaves an entry that is already present alone, so a redelivered task writes nothing; it returns the IDs of the entries it dropped to stay under the caps.
func (s *UserContextStore) appendEntry(ctx context.Context, userID string, entry userContextEntry) ([]string, error) {
	key := userContextKey(userID)
	if key == "" {
		return nil, fmt.Errorf("invalid user %q", userID)
	}
	maxEntries, maxBytes := userContextMaxEntries, userContextMaxDocBytes
	if s.index.Load() != nil {
		maxEntries, maxBytes = userContextMaxEntriesIndexed, userContextMaxDocBytesIndexed
	}
	var dropped []string
	err := updateDoc(ctx, s.b, key, func(d *userContextDoc) bool {
		dropped = dropped[:0]
		for _, e := range d.Entries {
			if e.ID == entry.ID {
				return false
			}
		}
		d.Entries = append(d.Entries, entry)
		for len(d.Entries) > 1 && (len(d.Entries) > maxEntries || d.size() > maxBytes) {
			dropped = append(dropped, d.Entries[0].ID)
			d.Entries = d.Entries[1:]
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return dropped, nil
}

func (s *UserContextStore) indexEntry(ctx context.Context, userID string, entry userContextEntry, dropped []string) error {
	index := s.index.Load()
	if index == nil {
		return nil
	}
	if err := index.Upsert(ctx, []vectors.Item{vectorItem(userID, entry)}); err != nil {
		return err
	}
	if len(dropped) == 0 {
		return nil
	}
	keys := make([]string, 0, len(dropped))
	for _, id := range dropped {
		keys = append(keys, vectorKeyPrefix(userID)+id)
	}
	return index.Delete(ctx, keys)
}

func vectorItem(userID string, e userContextEntry) vectors.Item {
	return vectors.Item{
		Key:      vectorKeyPrefix(userID) + e.ID,
		Text:     "Q: " + e.Question + "\nA: " + e.Answer,
		Metadata: map[string]any{vectorLabelField: UserContextLabel, "user": userID, "at": e.At.Unix()},
	}
}

// updateDoc runs fn again on every retry, so a merge made inside it cannot lose another replica's write.
func updateDoc[T any](ctx context.Context, b *store.Backend, key string, fn func(*T) bool) error {
	for attempt := 0; attempt < 4; attempt++ {
		doc, tag, err := store.GetJSON[T](ctx, b, key)
		cond := store.Condition{IfMatch: tag}
		switch {
		case errors.Is(err, store.ErrNotFound):
			doc = new(T)
			cond = store.Condition{IfNoneMatch: true}
		case err != nil:
			return err
		}
		if !fn(doc) {
			return nil
		}
		if _, err := store.PutJSON(ctx, b, key, doc, cond); err != nil {
			if errors.Is(err, store.ErrConflict) {
				continue
			}
			return err
		}
		return nil
	}
	return store.ErrConflict
}

// StartGC runs the sweep, the index repair, the profile rebuild and the rebuild of the shared context, in that order, at start and then every interval until ctx ends. One replica should run it.
func (s *UserContextStore) StartGC(ctx context.Context, interval time.Duration) {
	if s == nil {
		return
	}
	if interval <= 0 {
		interval = time.Hour
	}
	sweep := func() {
		safego.Run("user context: sweep", func() { s.sweep(ctx) })
		safego.Run("user context: repair", func() { s.repair(ctx) })
		var askers []asker
		complete := false
		safego.Run("user context: profiles", func() { askers, complete = s.rebuildProfiles(ctx) })
		if complete {
			safego.Run("user context: shared", func() { s.rebuildShared(ctx, askers) })
		}
	}
	safego.Go("user context: sweep loop", func() {
		sweep()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				sweep()
			}
		}
	})
}

func (s *UserContextStore) sweep(ctx context.Context) {
	objs, err := s.b.List(ctx, userContextPrefix)
	if err != nil {
		contextLogger.Warn("sweep: the documents could not be listed", logs.ErrAttr(err))
		return
	}
	cutoff := time.Now().Add(-UserContextTTL)
	index := s.index.Load()
	removed := 0
	for _, o := range objs {
		if !strings.HasSuffix(o.Key, ".json") || o.LastModified.After(cutoff) {
			continue
		}
		if index != nil {
			s.unindexAll(ctx, index, o.Key)
		}
		if err := s.b.Delete(ctx, o.Key, ""); err != nil {
			contextLogger.Warn("a stale document could not be deleted", logs.ObjectAttr(o.Key), logs.ErrAttr(err))
			continue
		}
		removed++
	}
	if removed > 0 {
		contextLogger.Info("stale documents removed", logs.CountAttr(removed))
	}
}

func (s *UserContextStore) unindexAll(ctx context.Context, index *vectors.Index, key string) {
	doc, _, err := store.GetJSON[userContextDoc](ctx, s.b, key)
	if err != nil || len(doc.Entries) == 0 {
		return
	}
	prefix := strings.TrimSuffix(strings.TrimPrefix(key, userContextPrefix), ".json") + "/"
	keys := make([]string, 0, len(doc.Entries))
	for _, e := range doc.Entries {
		keys = append(keys, prefix+e.ID)
	}
	if err := index.Delete(ctx, keys); err != nil {
		contextLogger.Warn("a vector could not be removed from the index", logs.ObjectAttr(key), logs.ErrAttr(err))
	}
}

func (s *UserContextStore) repair(ctx context.Context) {
	index := s.index.Load()
	if index == nil {
		return
	}
	objs, err := s.b.List(ctx, userContextDocs)
	if err != nil {
		contextLogger.Warn("repair: the documents could not be listed", logs.ErrAttr(err))
		return
	}
	expected := map[string]vectors.Item{}
	for _, o := range objs {
		userID, ok := docUser(o.Key)
		if !ok {
			continue
		}
		doc, _, err := s.read(ctx, userID)
		if err != nil {
			continue
		}
		for _, e := range doc.Entries {
			item := vectorItem(userID, e)
			expected[item.Key] = item
		}
	}
	keys := make([]string, 0, len(expected))
	for k := range expected {
		keys = append(keys, k)
	}
	present, err := index.Exists(ctx, keys)
	if err != nil {
		contextLogger.Warn("repair: the index could not be checked", logs.ErrAttr(err))
		return
	}
	var missing []vectors.Item
	for _, k := range keys {
		if !present[k] {
			missing = append(missing, expected[k])
		}
	}
	if len(missing) > 0 {
		if err := index.Upsert(ctx, missing); err != nil {
			contextLogger.Warn("repair: missing vectors could not be indexed", logs.ErrAttr(err))
		} else {
			contextLogger.Info("repair: missing vectors indexed", logs.CountAttr(len(missing)))
		}
	}
	grace := time.Now().Add(-userContextOrphanGrace).Unix()
	var orphans []string
	var unfiltered []vectors.Item
	err = index.Each(ctx, func(key string, meta map[string]any) bool {
		if strings.Count(key, "/") != 2 || strings.HasPrefix(key, "registry/") {
			return true
		}
		if item, ok := expected[key]; ok {
			// Recall filters on the label, so a vector stored without it is never found and is written again.
			if meta != nil && meta[vectorLabelField] != UserContextLabel {
				unfiltered = append(unfiltered, item)
			}
			return true
		}
		if at, ok := metaSeconds(meta["at"]); ok && at > grace {
			return true
		}
		orphans = append(orphans, key)
		return true
	})
	if err != nil {
		contextLogger.Warn("repair: the index could not be scanned", logs.ErrAttr(err))
		return
	}
	if len(orphans) > 0 {
		if err := index.Delete(ctx, orphans); err != nil {
			contextLogger.Warn("repair: orphan vectors could not be deleted", logs.ErrAttr(err))
		} else {
			contextLogger.Info("repair: orphan vectors removed", logs.CountAttr(len(orphans)))
		}
	}
	if len(unfiltered) > 0 {
		if err := index.Upsert(ctx, unfiltered); err != nil {
			contextLogger.Warn("repair: vectors stored without the label could not be indexed again", logs.ErrAttr(err))
		} else {
			contextLogger.Info("repair: vectors stored without the label indexed again", logs.CountAttr(len(unfiltered)))
		}
	}
}

func metaSeconds(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case document.Number:
		f, err := n.Float64()
		return int64(f), err == nil
	}
	return 0, false
}
