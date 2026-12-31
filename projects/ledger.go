package projects

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/stats"
	"github.com/justmike1/arbetern/sessions"
)

const (
	reasonShare     = "share"
	reasonThreshold = "threshold"
	reasonFill      = "fill"

	recurrenceResolved = "resolved"
	recurrenceRecurred = "recurred"

	prStateOpen   = "open"
	prStateMerged = "merged"
	prStateClosed = "closed"

	noteAdmin   = "admin"
	noteSession = "session"
	noteReview  = "review"

	maxTaskPosts = 10
)

// Sample is one redacted log event of an error group or of a metric series' evidence.
type Sample struct {
	At      string `json:"at"`
	Message string `json:"message"`
	Stack   string `json:"stack,omitempty"`
	Fields  string `json:"fields,omitempty"` // evidence: the selected log attributes as JSON
}

// Cause is one value of the evidence group-by facet and how many log lines carried it.
type Cause struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// Dependency is a vulnerable package in one repository, with its open Dependabot alerts.
type Dependency struct {
	Repo       string     `json:"repo"`
	Ecosystem  string     `json:"ecosystem"`
	Package    string     `json:"package"`
	Severity   string     `json:"severity"`             // the highest of its alerts
	Advisories []Advisory `json:"advisories,omitempty"` // most severe first; dropped once its task is finished
	Manifests  []Manifest `json:"manifests,omitempty"`  // dropped once its task is finished
}

// Advisory is a security advisory that some of a dependency's alerts report.
type Advisory struct {
	ID         string `json:"id"` // GHSA id
	CVE        string `json:"cve,omitempty"`
	Severity   string `json:"severity"`
	Summary    string `json:"summary,omitempty"` // kept for the most severe advisories only
	Vulnerable string `json:"vulnerable"`        // vulnerable version range
	Patched    string `json:"patched,omitempty"` // first patched version; empty while none is published
}

// Manifest is a file that resolves a dependency to a vulnerable version, with the open alerts that name it.
type Manifest struct {
	Path         string `json:"path"`
	Relationship string `json:"relationship,omitempty"` // direct | transitive | inconclusive | unknown
	Scope        string `json:"scope,omitempty"`        // runtime | development
	Alerts       []int  `json:"alerts"`                 // most severe first
	Count        int    `json:"count"`                  // open alerts on this manifest
}

// Issue is a Jira issue a project's query found; its description and comments are read at dispatch.
type Issue struct {
	Key         string         `json:"key"`
	URL         string         `json:"url,omitempty"`
	Type        string         `json:"type,omitempty"`
	Status      string         `json:"status,omitempty"`
	Priority    string         `json:"priority,omitempty"`
	Summary     string         `json:"summary"`
	Labels      []string       `json:"labels,omitempty"`
	Reporter    string         `json:"reporter,omitempty"`
	Assignee    string         `json:"assignee,omitempty"`
	Created     string         `json:"created,omitempty"`
	Updated     string         `json:"updated,omitempty"`
	Description string         `json:"description,omitempty"` // dropped once its task is finished
	Comments    []IssueComment `json:"comments,omitempty"`    // newest first; dropped once its task is finished
}

// IssueComment is one comment of a Jira issue, as text.
type IssueComment struct {
	Author  string `json:"author,omitempty"`
	Created string `json:"created,omitempty"`
	Body    string `json:"body"`
}

// Group is an error group, a metric series, a vulnerable dependency, or a Jira issue, as the project has seen it so far.
type Group struct {
	Fingerprint   string   `json:"fingerprint"`
	Service       string   `json:"service"`
	Kind          string   `json:"kind"`
	Pattern       string   `json:"pattern"`
	Frame         string   `json:"frame,omitempty"`
	Count         int      `json:"count"` // occurrences seen by this project so far; for a series, its sum rounded
	FirstSeen     string   `json:"first_seen"`
	LastSeen      string   `json:"last_seen"`
	Samples       []Sample `json:"samples,omitempty"` // redacted and truncated (message 1000, stack tail 4096)
	Site          string   `json:"site,omitempty"`    // Datadog site of a log group or a series; empty when seen on both
	Tags          []string `json:"tags,omitempty"`    // metric series from here on
	Value         float64  `json:"value,omitempty"`   // sum over the window
	Kept          float64  `json:"kept,omitempty"`
	Share         float64  `json:"share,omitempty"`  // value / (value + kept)
	Reason        string   `json:"reason,omitempty"` // share | threshold | fill
	Cause         string   `json:"cause,omitempty"`
	Causes        []Cause  `json:"causes,omitempty"`
	EvidenceQuery string   `json:"evidence_query,omitempty"`

	Dependency *Dependency `json:"dependency,omitempty"`
	Issue      *Issue      `json:"issue,omitempty"`
}

// kind tells what a group is from its shape: a task keeps its group after the project's signal type changes.
func (g Group) kind() SignalType {
	switch {
	case g.Dependency != nil:
		return SignalDependabot
	case g.Issue != nil:
		return SignalJira
	case len(g.Tags) > 0:
		return SignalDatadogMetrics
	}
	return SignalDatadog
}

func (g Group) repo() string {
	if g.Dependency == nil {
		return ""
	}
	return g.Dependency.Repo
}

func (g *Group) refresh(seen Group) {
	g.Value, g.Kept, g.Share, g.Count = seen.Value, seen.Kept, seen.Share, seen.Count
	g.LastSeen = latest(g.LastSeen, seen.LastSeen)
	if seen.Dependency != nil {
		g.Dependency = seen.Dependency
	}
}

// Replaces the dependency rather than editing it: other groups may point to the same one.
func (g *Group) trim() {
	g.Samples = nil
	if d := g.Dependency; d != nil {
		g.Dependency = &Dependency{Repo: d.Repo, Ecosystem: d.Ecosystem, Package: d.Package, Severity: d.Severity}
	}
	if is := g.Issue; is != nil {
		kept := *is
		kept.Description, kept.Comments = "", nil
		g.Issue = &kept
	}
}

// PR is a pull request a task opened.
type PR struct {
	Number          int    `json:"number"`
	URL             string `json:"url"`
	Title           string `json:"title"`
	State           string `json:"state"` // open | merged | closed
	CreatedAt       string `json:"created_at"`
	MergedAt        string `json:"merged_at,omitempty"`
	ClosedAt        string `json:"closed_at,omitempty"`
	Additions       int    `json:"additions,omitempty"`
	Deletions       int    `json:"deletions,omitempty"`
	UnreadableSince string `json:"unreadable_since,omitempty"` // first 404 from GitHub
	BodySHA         string `json:"body_sha,omitempty"`         // of the description arbetern last wrote
}

// Outcome is what a session reported through report_outcome.
type Outcome struct {
	Status     OutcomeStatus `json:"status"`
	Summary    string        `json:"summary"`           // ≤4000
	Testing    string        `json:"testing,omitempty"` // ≤2000
	Title      string        `json:"title,omitempty"`   // ≤120
	Branch     string        `json:"branch,omitempty"`
	Question   string        `json:"question,omitempty"` // ≤1000, a decision reviewers are asked to make
	Headline   string        `json:"headline,omitempty"` // one line for the project's channel
	ReportedAt string        `json:"reported_at"`

	QuestionResolved bool `json:"question_resolved,omitempty"`
	Withheld         bool `json:"withheld,omitempty"` // its text is not kept: the session had read a sensitive integration
}

// Change is a task's work in one repository: its branch and, once one is open, its pull request.
type Change struct {
	Repo       string       `json:"repo,omitempty"`        // organization scope: the repository the branch and pull request live in
	BaseBranch string       `json:"base_branch,omitempty"` // that repository's base branch
	Branch     string       `json:"branch,omitempty"`
	PR         *PR          `json:"pr,omitempty"`
	Review     *ReviewState `json:"review,omitempty"` // follow-through of the pull request
}

// Task is one dispatched attempt at one group.
type Task struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Group       Group  `json:"group"`
	Status      Status `json:"status"`
	Attempt     int    `json:"attempt"`
	SessionID   string `json:"session_id,omitempty"`
	// Posts are the Slack threads the task's notices started.
	Posts []sessions.Post `json:"posts,omitempty"`
	// Asked identifies what the project's channel was told the task needs from a person, until that is settled.
	Asked []string `json:"asked,omitempty"`
	// The first repository is stored on the task itself, as it was before a fix could span several.
	Change
	More         []Change `json:"more,omitempty"`   // the further repositories of a fix that spans several
	Ticket       string   `json:"ticket,omitempty"` // issue key filed with the pull requests, or the Jira issue the task works on
	TicketURL    string   `json:"ticket_url,omitempty"`
	TicketDone   string   `json:"ticket_done,omitempty"` // when the issue was found or moved to Done after the merge
	Outcome      *Outcome `json:"outcome,omitempty"`
	ExitReason   string   `json:"exit_reason,omitempty"` // how the session process ended
	Recurrence   string   `json:"recurrence,omitempty"`  // "" | resolved | recurred (merged tasks only)
	Learnings    int      `json:"learnings,omitempty"`
	OpenAttempts int      `json:"open_attempts,omitempty"`
	Opening      string   `json:"opening,omitempty"` // guard while the pull requests are being opened; stale after 2m
	Bound        bool     `json:"bound,omitempty"`   // the session may still be open
	Turns        int      `json:"turns,omitempty"`   // prompts the session ran
	Error        string   `json:"error,omitempty"`
	CreatedAt    string   `json:"created_at"`
	DispatchedAt string   `json:"dispatched_at,omitempty"`
	UpdatedAt    string   `json:"updated_at"`
	FinishedAt   string   `json:"finished_at,omitempty"`
}

type prRef struct {
	task string
	repo string // as the ledger names it: empty in a single-repository project
}

func (pr *PR) open() bool {
	return pr != nil && pr.State != prStateMerged && pr.State != prStateClosed
}

func (t *Task) changes() []*Change {
	out := make([]*Change, 0, 1+len(t.More))
	out = append(out, &t.Change)
	for i := range t.More {
		out = append(out, &t.More[i])
	}
	return out
}

func (t *Task) change(repo string) *Change {
	for _, c := range t.changes() {
		if strings.EqualFold(c.Repo, repo) {
			return c
		}
	}
	return nil
}

// By name, not by address: c may come from another reading of the ledger than t.
func (t *Task) first(c *Change) bool { return strings.EqualFold(c.Repo, t.Repo) }

func (t *Task) setChanges(list []Change) {
	t.Change, t.More = Change{}, nil
	if len(list) > 0 {
		t.Change, t.More = list[0], slices.Clone(list[1:])
	}
}

func (t *Task) pulls() []*Change {
	var out []*Change
	for _, c := range t.changes() {
		if c.PR != nil {
			out = append(out, c)
		}
	}
	return out
}

func (t *Task) openPulls() []*Change {
	var out []*Change
	for _, c := range t.changes() {
		if c.PR.open() {
			out = append(out, c)
		}
	}
	return out
}

func (t *Task) opened() bool { return len(t.pulls()) > 0 }

func (t *Task) mergedAt() time.Time {
	var at time.Time
	for _, c := range t.pulls() {
		if m := parseTime(c.PR.MergedAt); m.After(at) {
			at = m
		}
	}
	return at
}

func (t *Task) decidedAt() time.Time {
	at := t.mergedAt()
	for _, c := range t.pulls() {
		if closed := parseTime(c.PR.ClosedAt); closed.After(at) {
			at = closed
		}
	}
	return at
}

// Candidate is a group waiting for a session.
type Candidate struct {
	Group Group `json:"group"`
	Rank  int   `json:"rank,omitempty"` // metric series: admission order
}

// Track is the per-fingerprint history that outlives task truncation.
type Track struct {
	Attempts      int    `json:"attempts"`
	LastTask      string `json:"last_task,omitempty"`
	LastStatus    Status `json:"last_status,omitempty"`
	CooldownUntil string `json:"cooldown_until,omitempty"`
	MergedAt      string `json:"merged_at,omitempty"`
	Recurrence    string `json:"recurrence,omitempty"`
	LastSeen      string `json:"last_seen,omitempty"`
}

// Totals are the lifetime counters of a project.
type Totals struct {
	Sessions       int       `json:"sessions"`
	Rounds         int       `json:"rounds,omitempty"` // follow-up sessions, also counted in Sessions
	FailedSessions int       `json:"failed_sessions"`
	NoFix          int       `json:"no_fix"`
	PRsOpened      int       `json:"prs_opened"`
	PRsMerged      int       `json:"prs_merged"`
	PRsClosed      int       `json:"prs_closed"`
	LinesChanged   int       `json:"lines_changed"`
	Resolved       int       `json:"resolved"`
	Recurred       int       `json:"recurred"`
	MergeHours     []float64 `json:"merge_hours,omitempty"`     // ring of last 50
	SessionMinutes []float64 `json:"session_minutes,omitempty"` // ring of last 50
}

// Ledger is the durable work record of one project.
type Ledger struct {
	Cursor      string            `json:"cursor,omitempty"`       // RFC3339Nano; next scan starts here
	SiteCursors map[string]string `json:"site_cursors,omitempty"` // a log signal on several sites: where each site's next scan starts; Cursor is the earliest
	Signal      string            `json:"signal,omitempty"`       // Signal.key the candidates were scanned with
	Tasks       []Task            `json:"tasks"`                  // newest first
	Candidates  []Candidate       `json:"candidates,omitempty"`
	Tracks      map[string]*Track `json:"tracks,omitempty"`
	Totals      Totals            `json:"totals"`
	Daily       map[string]*Day   `json:"daily,omitempty"`
}

// Note is one entry of project memory.
type Note struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Source string `json:"source"` // admin | session | review
	Task   string `json:"task,omitempty"`
	By     string `json:"by,omitempty"` // console email for admin notes
	At     string `json:"at"`
}

// Memory holds the notes that go into every work order.
type Memory struct {
	Notes []Note `json:"notes"` // newest first
}

func ledgerKey(id string) string { return StatePrefix + id + "/ledger.json" }

func memoryKey(id string) string { return StatePrefix + id + "/memory.json" }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func earliest(a, b string) string {
	ta, tb := parseTime(a), parseTime(b)
	if ta.IsZero() || (!tb.IsZero() && tb.Before(ta)) {
		return b
	}
	return a
}

func latest(a, b string) string {
	ta, tb := parseTime(a), parseTime(b)
	if ta.IsZero() || tb.After(ta) {
		return b
	}
	return a
}

func isTerminal(status Status) bool {
	switch status {
	case StatusMerged, StatusClosed, StatusNoFix, StatusFailed:
		return true
	}
	return false
}

func isActive(status Status) bool { return status == StatusDispatching || status == StatusRunning }

func pushRing(ring []float64, v float64) []float64 {
	ring = append(ring, stats.Round(v, 2))
	if len(ring) > ringSize {
		ring = slices.Clone(ring[len(ring)-ringSize:])
	}
	return ring
}

func (l *Ledger) clone() *Ledger {
	out := &Ledger{}
	if body, err := json.Marshal(l); err == nil {
		_ = json.Unmarshal(body, out)
	}
	return out
}

func (l *Ledger) task(id string) *Task {
	for i := range l.Tasks {
		if l.Tasks[i].ID == id {
			return &l.Tasks[i]
		}
	}
	return nil
}

func (l *Ledger) posted(taskID string, post sessions.Post, need string) bool {
	t := l.task(taskID)
	if t == nil || slices.ContainsFunc(t.Posts, func(p sessions.Post) bool { return p.Channel == post.Channel && p.ThreadTS == post.ThreadTS }) {
		return false
	}
	t.Posts = append(t.Posts, post)
	t.Posts = t.Posts[max(0, len(t.Posts)-maxTaskPosts):]
	if need != "" && !slices.Contains(t.Asked, need) {
		t.Asked = append(t.Asked, need)
		t.Asked = t.Asked[max(0, len(t.Asked)-maxTaskPosts):]
	}
	return true
}

func (t *Task) settleAsked(parts []roundPart, o Outcome) {
	answered := o.QuestionResolved || slices.ContainsFunc(parts, func(part roundPart) bool { return personSpoke(part.rd) })
	if answered && o.need() == "" {
		t.Asked = nil
	}
}

func (l *Ledger) openTask(fp string) *Task {
	for i := range l.Tasks {
		if l.Tasks[i].Fingerprint == fp && !isTerminal(l.Tasks[i].Status) {
			return &l.Tasks[i]
		}
	}
	return nil
}

func (l *Ledger) track(fp string) *Track {
	if l.Tracks == nil {
		l.Tracks = map[string]*Track{}
	}
	tr := l.Tracks[fp]
	if tr == nil {
		tr = &Track{}
		l.Tracks[fp] = tr
	}
	return tr
}

func (l *Ledger) day(now time.Time) *Day {
	date := now.UTC().Format(time.DateOnly)
	if l.Daily == nil {
		l.Daily = map[string]*Day{}
	}
	d := l.Daily[date]
	if d == nil {
		d = &Day{Date: date}
		l.Daily[date] = d
	}
	return d
}

func (l *Ledger) candidate(fp string) int {
	return slices.IndexFunc(l.Candidates, func(c Candidate) bool { return c.Group.Fingerprint == fp })
}

func (l *Ledger) counts() (open, active, rounds int) {
	for i := range l.Tasks {
		t := &l.Tasks[i]
		switch {
		case t.Status == StatusPROpen:
			open += max(len(t.openPulls()), 1)
			if t.activeRound() != nil {
				rounds++
			}
		case isActive(t.Status):
			active++
		}
	}
	return open, active, rounds
}

func (l *Ledger) sessionsToday(now time.Time) int {
	if d := l.Daily[now.UTC().Format(time.DateOnly)]; d != nil {
		return d.Sessions
	}
	return 0
}

func (l *Ledger) roundCapacity(limits Limits) bool {
	_, active, rounds := l.counts()
	// The daily cap does not hold rounds back: new work spends it before review feedback arrives, and max_rounds bounds them.
	return active+rounds < limits.MaxActiveSessions
}

func (l *Ledger) workCapacity(limits Limits, now time.Time) bool {
	return l.roundCapacity(limits) && l.sessionsToday(now) < limits.MaxSessionsPerDay
}

func (l *Ledger) hasCapacity(limits Limits, now time.Time) bool {
	open, active, _ := l.counts()
	return open+active < limits.MaxOpenPRs && l.workCapacity(limits, now)
}

func (l *Ledger) fillCapacity(limits Limits, now time.Time) bool {
	open, active, _ := l.counts()
	// The last free slot stays for a series that breaches.
	return open+active+1 < limits.MaxOpenPRs && l.workCapacity(limits, now)
}

func (l *Ledger) eligible(fp string, limits Limits, now time.Time) bool {
	if l.openTask(fp) != nil {
		return false
	}
	tr := l.Tracks[fp]
	if tr == nil {
		return true
	}
	if tr.Attempts >= limits.MaxAttempts || tr.MergedAt != "" {
		return false
	}
	return !parseTime(tr.CooldownUntil).After(now)
}

func (l *Ledger) pick(signal string, limits Limits, now time.Time) (Candidate, bool) {
	if b := l.backlog(signal, limits, now, 1); len(b) > 0 {
		return b[0], true
	}
	return Candidate{}, false
}

// backlog stays empty while the candidates come from an earlier signal, until the next scan drops them.
func (l *Ledger) backlog(signal string, limits Limits, now time.Time, n int) []Candidate {
	out := []Candidate{}
	if l.Signal != signal {
		return out
	}
	for _, c := range l.Candidates {
		if n > 0 && len(out) == n {
			break
		}
		if l.eligible(c.Group.Fingerprint, limits, now) {
			out = append(out, c)
		}
	}
	return out
}

func (l *Ledger) recentOutcomes(exclude string, n int) []Task {
	var out []Task
	for _, t := range l.Tasks {
		if len(out) == n {
			break
		}
		if t.ID != exclude && isTerminal(t.Status) {
			out = append(out, t)
		}
	}
	return out
}

type openPull struct {
	task   Task
	change Change
}

func (o openPull) ref() prRef { return prRef{task: o.task.ID, repo: o.change.Repo} }

// A task's pull requests stay together, so the list may run past n by one task's.
func (l *Ledger) openPulls(n int) []openPull {
	var out []openPull
	for i := len(l.Tasks) - 1; i >= 0 && len(out) < n; i-- {
		t := l.Tasks[i]
		if t.Status != StatusPROpen {
			continue
		}
		for _, c := range t.openPulls() {
			out = append(out, openPull{task: t, change: *c})
		}
	}
	return out
}

func openingFresh(t *Task, now time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, t.Opening)
	return err == nil && now.Sub(at) < openingStaleAfter
}

func (l *Ledger) finish(t *Task, status Status, now time.Time) {
	t.Status = status
	t.FinishedAt = stamp(now)
	t.UpdatedAt = t.FinishedAt
	t.Opening = ""
	t.Group.trim()
	for _, c := range t.changes() {
		rv := c.Review
		if rv == nil {
			continue
		}
		ended := "the task ended"
		if c.PR != nil && !c.PR.open() {
			ended = "the pull request is " + c.PR.State
		}
		for i := range rv.Rounds {
			rd := &rv.Rounds[i]
			if isActive(rd.Status) {
				rd.Status, rd.Error, rd.FinishedAt = StatusFailed, ended, t.FinishedAt
			}
			dropRoundBodies(rd)
		}
		if m := rv.AutoMerge; m != nil {
			m.Note, m.NoteHead = "", ""
		}
	}
	l.track(t.Fingerprint).LastStatus = status
}

func (l *Ledger) recordSessionTime(t *Task, now time.Time) {
	if at := parseTime(t.DispatchedAt); !at.IsZero() && !now.Before(at) {
		l.Totals.SessionMinutes = pushRing(l.Totals.SessionMinutes, now.Sub(at).Minutes())
	}
}

func (l *Ledger) addTask(t Task, limits Limits, now time.Time) bool {
	if l.task(t.ID) != nil || !l.hasCapacity(limits, now) || !l.eligible(t.Fingerprint, limits, now) {
		return false
	}
	i := l.candidate(t.Fingerprint)
	if i < 0 {
		return false
	}
	if t.Group.Fingerprint != t.Fingerprint {
		t.Group = l.Candidates[i].Group
	}
	t.Attempt = 1
	if tr := l.Tracks[t.Fingerprint]; tr != nil {
		t.Attempt = tr.Attempts + 1
	}
	t.Status = StatusDispatching
	t.CreatedAt = stamp(now)
	t.UpdatedAt = t.CreatedAt
	l.Candidates = slices.Delete(l.Candidates, i, i+1)
	l.Tasks = append([]Task{t}, l.Tasks...)
	l.compact(limits, now)
	return true
}

func (l *Ledger) markRunning(id string, st *started, now time.Time) bool {
	t := l.task(id)
	if t == nil || t.Status != StatusDispatching {
		return false
	}
	t.Status = StatusRunning
	t.SessionID = st.SessionID
	if t.Branch == "" {
		t.Branch = st.Branch
	}
	t.DispatchedAt = stamp(now)
	t.UpdatedAt = t.DispatchedAt
	t.Bound = true
	l.Totals.Sessions++
	l.day(now).Sessions++
	tr := l.track(t.Fingerprint)
	tr.Attempts++
	tr.LastTask = t.ID
	return true
}

func (l *Ledger) failTask(id string, from []Status, reason string, now time.Time) bool {
	t := l.task(id)
	if t == nil || !slices.Contains(from, t.Status) {
		return false
	}
	t.Error = reason
	l.finish(t, StatusFailed, now)
	l.Totals.FailedSessions++
	l.track(t.Fingerprint).CooldownUntil = stamp(now.Add(failedCooldown))
	return true
}

func (l *Ledger) reportNoFix(id string, o Outcome, limits Limits, now time.Time) bool {
	t := l.task(id)
	if t == nil || t.Status != StatusRunning || t.Outcome != nil || openingFresh(t, now) {
		return false
	}
	t.Outcome = &o
	l.recordSessionTime(t, now)
	l.finish(t, StatusNoFix, now)
	l.Totals.NoFix++
	l.track(t.Fingerprint).CooldownUntil = stamp(now.Add(time.Duration(limits.CooldownHours) * time.Hour))
	return true
}

func (l *Ledger) beginOpening(id, guard string, now time.Time) bool {
	t := l.task(id)
	if t == nil || t.Status != StatusRunning || t.opened() || t.Outcome != nil || openingFresh(t, now) || t.OpenAttempts >= maxOpenAttempts {
		return false
	}
	t.Opening = guard
	t.OpenAttempts++
	return true
}

func (l *Ledger) setTicket(id, key, url string) bool {
	t := l.task(id)
	if t == nil || t.Ticket != "" {
		return false
	}
	t.Ticket, t.TicketURL = key, url
	return true
}

func (l *Ledger) renewOpening(id, guard, fresh string) bool {
	t := l.task(id)
	if t == nil || t.Status != StatusRunning || t.opened() || t.Opening == "" || t.Opening != guard {
		return false
	}
	t.Opening = fresh
	return true
}

func (l *Ledger) clearOpening(id, guard string) bool {
	t := l.task(id)
	if t == nil || t.Opening == "" || t.Opening != guard {
		return false
	}
	t.Opening = ""
	return true
}

func (l *Ledger) mergedTickets(now time.Time, n int) []Task {
	var out []Task
	for _, t := range l.Tasks {
		if len(out) == n {
			break
		}
		if decided := t.decidedAt(); t.Status == StatusMerged && t.Ticket != "" && t.TicketDone == "" && !decided.IsZero() && now.Sub(decided) < ticketDoneWindow {
			out = append(out, t)
		}
	}
	return out
}

func (l *Ledger) setTicketDone(id string, now time.Time) bool {
	t := l.task(id)
	if t == nil || t.TicketDone != "" {
		return false
	}
	t.TicketDone = stamp(now)
	return true
}

func (l *Ledger) bindRepo(id string, repo Repo, limit int) bool {
	t := l.task(id)
	if t == nil || repo.Name == "" || isTerminal(t.Status) || t.opened() || t.change(repo.Name) != nil {
		return false
	}
	switch {
	case t.Repo == "":
		t.Repo, t.BaseBranch = repo.Name, repo.BaseBranch
	case 1+len(t.More) < limit:
		t.More = append(t.More, Change{Repo: repo.Name, BaseBranch: repo.BaseBranch, Branch: t.Branch})
	default:
		return false
	}
	return true
}

func (l *Ledger) pinRepo(old Repo) bool {
	changed := false
	for i := range l.Tasks {
		if t := &l.Tasks[i]; t.Repo == "" && !isTerminal(t.Status) {
			t.Repo, t.BaseBranch = old.Name, old.BaseBranch
			changed = true
		}
	}
	return changed
}

func (l *Ledger) freeRepos(id string, repos []string) bool {
	t := l.task(id)
	if t == nil || t.opened() || isTerminal(t.Status) || t.Group.repo() != "" {
		return false
	}
	branch := t.Branch
	var kept []Change
	for _, c := range t.changes() {
		if c.Repo != "" && !slices.ContainsFunc(repos, func(r string) bool { return strings.EqualFold(r, c.Repo) }) {
			kept = append(kept, *c)
		}
	}
	if len(kept) == len(t.changes()) || kept == nil && t.Repo == "" {
		return false
	}
	t.setChanges(kept)
	if t.Branch == "" {
		t.Branch = branch
	}
	return true
}

// A change that names no repository keeps the task's; a repository the session bound and did not report leaves the task.
func (l *Ledger) openPR(id string, o Outcome, opened []Change, follow, draft bool, now time.Time) bool {
	t := l.task(id)
	if t == nil || t.Status != StatusRunning || t.opened() || t.Outcome != nil || len(opened) == 0 {
		return false
	}
	changes := slices.Clone(opened)
	if changes[0].Repo == "" {
		changes[0].Repo, changes[0].BaseBranch = t.Repo, t.BaseBranch
	}
	for i := range changes {
		c := &changes[i]
		if c.PR == nil || i > 0 && c.Repo == "" || slices.ContainsFunc(changes[:i], func(other Change) bool { return strings.EqualFold(other.Repo, c.Repo) }) {
			return false
		}
		pr := *c.PR
		c.PR, c.Review = &pr, nil
		if follow {
			c.Review = &ReviewState{Waiting: o.Question, Draft: draft}
			c.Review.settle()
		}
	}
	t.setChanges(changes)
	t.Outcome = &o
	t.Opening = ""
	t.Status = StatusPROpen
	t.UpdatedAt = stamp(now)
	l.recordSessionTime(t, now)
	l.Totals.PRsOpened += len(changes)
	l.day(now).Opened += len(changes)
	return true
}

type prSnapshot struct {
	CreatedAt time.Time
	MergedAt  time.Time
	ClosedAt  time.Time
	Additions int
	Deletions int
}

func (l *Ledger) pull(ref prRef) (*Task, *Change) {
	t := l.task(ref.task)
	if t == nil {
		return nil, nil
	}
	return t, t.change(ref.repo)
}

func (l *Ledger) openPull(ref prRef) (*Task, *Change) {
	t, c := l.pull(ref)
	if c == nil || t.Status != StatusPROpen || !c.PR.open() {
		return nil, nil
	}
	return t, c
}

// A task ends with its last open pull request: merged when one of them merged, closed otherwise.
func (l *Ledger) conclude(t *Task, limits Limits, now time.Time) {
	if len(t.openPulls()) > 0 {
		return
	}
	merged := t.mergedAt()
	if merged.IsZero() {
		l.finish(t, StatusClosed, now)
		l.track(t.Fingerprint).CooldownUntil = stamp(now.Add(time.Duration(limits.CooldownHours) * time.Hour))
		return
	}
	t.Recurrence = ""
	l.finish(t, StatusMerged, now)
	tr := l.track(t.Fingerprint)
	tr.MergedAt = stamp(merged)
	tr.Recurrence = ""
	tr.LastTask = t.ID
}

func (l *Ledger) mergePR(ref prRef, st prSnapshot, limits Limits, now time.Time) bool {
	t, c := l.openPull(ref)
	if c == nil {
		return false
	}
	mergedAt := st.MergedAt
	if mergedAt.IsZero() {
		mergedAt = now
	}
	created := st.CreatedAt
	if created.IsZero() {
		created = parseTime(c.PR.CreatedAt)
	}
	c.PR.State = prStateMerged
	c.PR.MergedAt = stamp(mergedAt)
	c.PR.Additions, c.PR.Deletions = st.Additions, st.Deletions
	t.UpdatedAt = stamp(now)
	l.Totals.PRsMerged++
	l.Totals.LinesChanged += st.Additions + st.Deletions
	if !created.IsZero() && !mergedAt.Before(created) {
		l.Totals.MergeHours = pushRing(l.Totals.MergeHours, mergedAt.Sub(created).Hours())
	}
	l.day(now).Merged++
	l.conclude(t, limits, now)
	return true
}

func (l *Ledger) closePR(ref prRef, st prSnapshot, limits Limits, now time.Time) bool {
	t, c := l.openPull(ref)
	if c == nil {
		return false
	}
	closedAt := st.ClosedAt
	if closedAt.IsZero() {
		closedAt = now
	}
	c.PR.State = prStateClosed
	c.PR.ClosedAt = stamp(closedAt)
	c.PR.Additions, c.PR.Deletions = st.Additions, st.Deletions
	t.UpdatedAt = stamp(now)
	l.Totals.PRsClosed++
	l.day(now).Closed++
	l.conclude(t, limits, now)
	return true
}

func (l *Ledger) markUnreadable(ref prRef, now time.Time) bool {
	_, c := l.openPull(ref)
	if c == nil || c.PR.UnreadableSince != "" {
		return false
	}
	c.PR.UnreadableSince = stamp(now)
	return true
}

func (l *Ledger) clearUnreadable(ref prRef) bool {
	_, c := l.pull(ref)
	if c == nil || c.PR == nil || c.PR.UnreadableSince == "" {
		return false
	}
	c.PR.UnreadableSince = ""
	return true
}

func (l *Ledger) giveUpPull(ref prRef, reason string, limits Limits, now time.Time) bool {
	t, c := l.openPull(ref)
	if c == nil {
		return false
	}
	if len(t.pulls()) == 1 {
		return l.failTask(t.ID, []Status{StatusPROpen}, reason, now)
	}
	c.PR.State, c.PR.ClosedAt = prStateClosed, stamp(now)
	t.UpdatedAt = c.PR.ClosedAt
	l.conclude(t, limits, now)
	return true
}

func (l *Ledger) recur(fp string) bool {
	tr := l.Tracks[fp]
	if tr == nil || tr.MergedAt == "" || tr.Recurrence != "" {
		return false
	}
	tr.Recurrence = recurrenceRecurred
	tr.Attempts = 0
	tr.MergedAt = ""
	l.Totals.Recurred++
	if t := l.task(tr.LastTask); t != nil && t.Status == StatusMerged && t.Recurrence == "" {
		t.Recurrence = recurrenceRecurred
	}
	return true
}

func (l *Ledger) resolve(tr *Track) {
	tr.Recurrence = recurrenceResolved
	l.Totals.Resolved++
	if t := l.task(tr.LastTask); t != nil && t.Status == StatusMerged && t.Recurrence == "" {
		t.Recurrence = recurrenceResolved
	}
}

// resolveDue waits for the cursor rather than the clock, so logs from the window that are not scanned yet still count.
func (l *Ledger) resolveDue(limits Limits) bool {
	window := time.Duration(limits.RecurrenceWindowHours) * time.Hour
	scanned := parseTime(l.Cursor)
	changed := false
	for _, tr := range l.Tracks {
		merged := parseTime(tr.MergedAt)
		if merged.IsZero() || tr.Recurrence != "" || !scanned.After(merged.Add(window)) {
			continue
		}
		l.resolve(tr)
		if parseTime(tr.LastSeen).After(merged.Add(window)) {
			// A sighting after the window that sight() deferred while a site lagged is new work, as in sight().
			tr.Attempts, tr.MergedAt, tr.Recurrence = 0, "", ""
		}
		changed = true
	}
	return changed
}

func (l *Ledger) reconcile(limits Limits, now time.Time) bool {
	timeout := time.Duration(limits.SessionTimeoutMinutes)*time.Minute + runningGrace
	var lost, ended, expired []string
	for _, t := range l.Tasks {
		switch {
		case t.Status == StatusDispatching && t.SessionID == "" && now.Sub(parseTime(t.CreatedAt)) > dispatchLostAfter:
			lost = append(lost, t.ID)
		case t.Status == StatusRunning && t.Outcome == nil && t.ExitReason != "" && !openingFresh(&t, now):
			ended = append(ended, t.ID)
		case t.Status == StatusRunning && t.Outcome == nil && now.Sub(parseTime(cmp.Or(t.DispatchedAt, t.CreatedAt))) > timeout:
			expired = append(expired, t.ID)
		}
	}
	for _, id := range lost {
		l.failTask(id, []Status{StatusDispatching}, lostDispatch, now)
	}
	for _, id := range ended {
		l.failTask(id, []Status{StatusRunning}, "session ended without a report (exit: "+l.task(id).ExitReason+")", now)
	}
	for _, id := range expired {
		l.failTask(id, []Status{StatusRunning}, "session timed out", now)
	}
	rounds := l.reconcileRounds(timeout, now)
	return len(lost)+len(ended)+len(expired) > 0 || rounds
}

func (l *Ledger) unbind(ids []string) bool {
	changed := false
	for _, id := range ids {
		if t := l.task(id); t != nil && t.Bound {
			t.Bound = false
			changed = true
		}
	}
	return changed
}

// sessionFinished tells whether the session of a task (round 0) or of one of its follow-up rounds still works its work order, else when the work order ended.
func sessionFinished(t *Task, round int) (finishedAt string, running bool) {
	ended := cmp.Or(t.FinishedAt, t.UpdatedAt)
	if round > 0 {
		rd := t.roundRecord(round)
		switch {
		case rd == nil || isTerminal(t.Status):
			return ended, false
		case isActive(rd.Status):
			return "", true
		}
		return cmp.Or(rd.FinishedAt, ended), false
	}
	switch {
	case t.Status == StatusDispatching || t.Status == StatusRunning:
		return "", true
	case t.Outcome != nil && t.Outcome.ReportedAt != "":
		return t.Outcome.ReportedAt, false
	}
	return ended, false
}

func (l *Ledger) sessionEnded(id, reason string, turns int, now time.Time) bool {
	t := l.task(id)
	if t == nil {
		return false
	}
	changed := false
	if t.ExitReason == "" && reason != "" {
		t.ExitReason = reason
		changed = true
	}
	if turns > 0 && t.Turns != turns {
		t.Turns = turns
		changed = true
	}
	if t.Status == StatusRunning && t.Outcome == nil && !openingFresh(t, now) {
		l.failTask(id, []Status{StatusRunning}, "session ended without a report (exit: "+cmp.Or(reason, "unknown")+")", now)
		changed = true
	}
	return changed
}

func (l *Ledger) setLearnings(id string, round, n int) bool {
	t := l.task(id)
	if t == nil {
		return false
	}
	if round == 0 {
		if t.Learnings >= n {
			return false
		}
		t.Learnings = n
		return true
	}
	parts := t.round(round)
	if len(parts) == 0 || parts[0].rd.Learnings >= n {
		return false
	}
	for _, part := range parts {
		part.rd.Learnings = n
	}
	return true
}

func (l *Ledger) taskInterrupted(id, reason, detail string, unstarted bool, now time.Time) bool {
	t := l.task(id)
	if t == nil {
		return false
	}
	changed := false
	if t.ExitReason == "" && reason != "" {
		t.ExitReason = reason
		changed = true
	}
	if t.Status != StatusRunning || t.Outcome != nil || openingFresh(t, now) {
		return changed
	}
	l.requeue(t, interruptedError(reason, detail), now)
	tr := l.track(t.Fingerprint)
	tr.Attempts = max(tr.Attempts-1, 0)
	// A pod that never started spent nothing, so it does not count against the day either.
	if d := l.Daily[parseTime(t.DispatchedAt).UTC().Format(time.DateOnly)]; unstarted && d != nil && d.Sessions > 0 {
		d.Sessions--
	}
	return true
}

func (l *Ledger) requeue(t *Task, reason string, now time.Time) {
	group := t.Group
	t.Error = reason
	l.finish(t, StatusFailed, now)
	l.track(t.Fingerprint).CooldownUntil = stamp(now.Add(interruptedRetry))
	// A log signal lists a group again only when it recurs, so the group goes back by hand.
	if group.Fingerprint == t.Fingerprint && l.candidate(t.Fingerprint) < 0 {
		l.Candidates = append(l.Candidates, Candidate{Group: group})
	}
}

func (l *Ledger) postponeTask(id, reason string, now time.Time) bool {
	t := l.task(id)
	if t == nil || t.Status != StatusDispatching {
		return false
	}
	l.requeue(t, reason, now)
	return true
}

func interruptedError(reason, detail string) string {
	if _, cause, ok := strings.Cut(reason, ":"); ok {
		reason = cause
	}
	msg := "session interrupted (" + cmp.Or(reason, "unknown") + ")"
	if detail != "" {
		msg += ": " + oneLine(detail, 200)
	}
	return msg + "; the attempt is not counted"
}

func (l *Ledger) inFlight(exclude string) []Task {
	var out []Task
	for _, t := range l.Tasks {
		if t.ID != exclude && t.Status == StatusPROpen {
			out = append(out, t)
		}
	}
	return out
}

func (l *Ledger) siteCursor(site string) string {
	return cmp.Or(l.SiteCursors[site], l.Cursor)
}

func (l *Ledger) scanFrom() string {
	parts := []string{l.Cursor}
	for _, site := range slices.Sorted(maps.Keys(l.SiteCursors)) {
		parts = append(parts, site+"="+l.SiteCursors[site])
	}
	return strings.Join(parts, " ")
}

// applyScan is a no-op unless the stored cursors are still from, those the scan started at.
func (l *Ledger) applyScan(from, signal string, groups, sightings []Group, next map[string]time.Time, limits Limits, now time.Time) bool {
	if l.scanFrom() != from || len(next) == 0 {
		return false
	}
	var cursor time.Time
	l.SiteCursors = nil
	for site, at := range next {
		if cursor.IsZero() || at.Before(cursor) {
			cursor = at
		}
		if len(next) > 1 {
			if l.SiteCursors == nil {
				l.SiteCursors = map[string]string{}
			}
			l.SiteCursors[site] = at.UTC().Format(time.RFC3339Nano)
		}
	}
	l.Cursor = cursor.UTC().Format(time.RFC3339Nano)
	if l.Signal != signal {
		l.Candidates, l.Signal = nil, signal
	}
	grace := time.Duration(limits.RecurrenceGraceHours) * time.Hour
	single := len(next) == 1
	// Verdicts read each site's own sightings: merged across sites, one site's late events would date the other's.
	if sightings == nil {
		sightings = groups
	}
	for _, g := range sightings {
		l.sight(g, grace, limits)
	}
	for _, g := range groups {
		if t := l.openTask(g.Fingerprint); t != nil {
			t.Group.Count += g.Count
			t.Group.FirstSeen = earliest(t.Group.FirstSeen, g.FirstSeen)
			t.Group.LastSeen = latest(t.Group.LastSeen, g.LastSeen)
			t.Group.Service = joinServices(t.Group.Service, g.Service)
			t.Group.Site = mergedSite(t.Group.Site, g.Site, single)
			continue
		}
		l.mergeCandidate(g, single)
	}
	l.compact(limits, now)
	return true
}

func (l *Ledger) snapshotDue(signal string, force bool, now time.Time) bool {
	return force || l.Signal != signal || now.Sub(parseTime(l.Cursor)) >= snapshotRescan
}

func (l *Ledger) applySnapshot(signal string, groups []Group, grace time.Duration, limits Limits, now time.Time) bool {
	l.Cursor, l.SiteCursors = now.UTC().Format(time.RFC3339Nano), nil
	if l.Signal != signal {
		l.Candidates, l.Signal = nil, signal
	}
	firstSeen := map[string]string{}
	for _, c := range l.Candidates {
		firstSeen[c.Group.Fingerprint] = c.Group.FirstSeen
	}
	cands := make([]Candidate, 0, len(groups))
	for i, g := range groups {
		// A fill series breaches nothing, so it says nothing about whether a merged fix held.
		if g.Reason != reasonFill {
			l.sight(g, grace, limits)
		}
		if t := l.openTask(g.Fingerprint); t != nil {
			t.Group.refresh(g)
			continue
		}
		g.FirstSeen = earliest(g.FirstSeen, firstSeen[g.Fingerprint])
		cands = append(cands, Candidate{Group: g, Rank: i + 1})
	}
	l.Candidates = cands
	l.compact(limits, now)
	return true
}

func (l *Ledger) sight(g Group, grace time.Duration, limits Limits) {
	window := time.Duration(limits.RecurrenceWindowHours) * time.Hour
	first, last := parseTime(g.FirstSeen), parseTime(g.LastSeen)
	tr := l.track(g.Fingerprint)
	tr.LastSeen = latest(tr.LastSeen, g.LastSeen)
	merged := parseTime(tr.MergedAt)
	if end := merged.Add(window); tr.MergedAt != "" && tr.Recurrence == "" && first.After(end) {
		if !parseTime(l.Cursor).After(end) {
			// Another site is still being read inside the window; resolveDue or its own sighting decides.
			return
		}
		// Seen only after the window, which the scans so far covered without a recurrence.
		l.resolve(tr)
	}
	switch {
	case tr.MergedAt != "" && tr.Recurrence == "" && last.After(merged.Add(grace)):
		l.recur(g.Fingerprint)
	case tr.MergedAt != "" && tr.Recurrence == recurrenceResolved && last.After(merged.Add(window)):
		// The fix held through its window; an error seen after that is new work with a fresh attempt budget.
		tr.Attempts, tr.MergedAt, tr.Recurrence = 0, "", ""
	}
}

func (l *Ledger) mergeCandidate(g Group, single bool) {
	g.Samples = slices.Clone(g.Samples)
	i := l.candidate(g.Fingerprint)
	if i < 0 {
		l.Candidates = append(l.Candidates, Candidate{Group: g})
		return
	}
	c := &l.Candidates[i].Group
	c.Count += g.Count
	c.FirstSeen = earliest(c.FirstSeen, g.FirstSeen)
	c.LastSeen = latest(c.LastSeen, g.LastSeen)
	c.Service, c.Kind, c.Pattern, c.Frame = joinServices(c.Service, g.Service), g.Kind, g.Pattern, g.Frame
	c.Site = mergedSite(c.Site, g.Site, single)
	if len(g.Samples) > 0 {
		c.Samples = g.Samples
	}
}

func mergedSite(had, seen string, single bool) string {
	if single || had == seen {
		return seen
	}
	return ""
}

func sortCandidates(cs []Candidate) {
	slices.SortStableFunc(cs, func(a, b Candidate) int {
		return cmp.Or(
			cmp.Compare(a.Rank, b.Rank),
			cmp.Compare(b.Group.Count, a.Group.Count),
			parseTime(b.Group.LastSeen).Compare(parseTime(a.Group.LastSeen)),
			strings.Compare(a.Group.Fingerprint, b.Group.Fingerprint),
		)
	})
}

// exhausted groups are kept out of the candidates, whose cap they would otherwise hold for good.
func (l *Ledger) exhausted(fp string, limits Limits) bool {
	tr := l.Tracks[fp]
	return tr != nil && tr.MergedAt == "" && tr.Attempts >= limits.MaxAttempts
}

// expireTasks drops finished tasks older than keep once nothing waits on them: an open session, a ticket still to close, or a merged fix's verdict.
func (l *Ledger) expireTasks(keep time.Duration, now time.Time) int {
	n := len(l.Tasks)
	l.Tasks = slices.DeleteFunc(l.Tasks, func(t Task) bool { return l.expired(&t, keep, now) })
	return n - len(l.Tasks)
}

func (l *Ledger) expired(t *Task, keep time.Duration, now time.Time) bool {
	finished := parseTime(cmp.Or(t.FinishedAt, t.UpdatedAt))
	if !isTerminal(t.Status) || t.Bound || finished.IsZero() || now.Sub(finished) < keep {
		return false
	}
	if slices.ContainsFunc(t.changes(), func(c *Change) bool {
		return c.Review != nil && slices.ContainsFunc(c.Review.Rounds, func(rd Round) bool { return rd.Bound })
	}) {
		return false
	}
	if t.Status != StatusMerged {
		return true
	}
	if t.Ticket != "" && t.TicketDone == "" && now.Sub(finished) < ticketDoneWindow {
		return false
	}
	tr := l.Tracks[t.Fingerprint]
	return tr == nil || tr.LastTask != t.ID || tr.MergedAt == "" || tr.Recurrence != ""
}

func (l *Ledger) compact(limits Limits, now time.Time) {
	if l.Tasks == nil {
		l.Tasks = []Task{}
	}
	for i := range l.Tasks {
		if isTerminal(l.Tasks[i].Status) {
			l.Tasks[i].Group.trim()
		}
	}
	for i := len(l.Tasks) - 1; i >= 0 && len(l.Tasks) > maxTasks; i-- {
		if isTerminal(l.Tasks[i].Status) {
			l.Tasks = slices.Delete(l.Tasks, i, i+1)
		}
	}
	cutoff := now.Add(-candidateMaxAge)
	l.Candidates = slices.DeleteFunc(l.Candidates, func(c Candidate) bool {
		return !parseTime(c.Group.LastSeen).After(cutoff) || l.exhausted(c.Group.Fingerprint, limits)
	})
	sortCandidates(l.Candidates)
	if len(l.Candidates) > maxCandidates {
		l.Candidates = l.Candidates[:maxCandidates]
	}
	l.trimTracks()
	oldest := now.UTC().AddDate(0, 0, -dailyKeepDays).Format(time.DateOnly)
	for date := range l.Daily {
		if date < oldest {
			delete(l.Daily, date)
		}
	}
}

// trimTracks never evicts a track that still steers an open task, a candidate or a merged fix awaiting its verdict.
func (l *Ledger) trimTracks() {
	if len(l.Tracks) <= maxTracks {
		return
	}
	busy := map[string]bool{}
	for _, t := range l.Tasks {
		if !isTerminal(t.Status) {
			busy[t.Fingerprint] = true
		}
	}
	for _, c := range l.Candidates {
		busy[c.Group.Fingerprint] = true
	}
	type entry struct {
		fp   string
		seen time.Time
		keep bool
	}
	entries := make([]entry, 0, len(l.Tracks))
	for fp, tr := range l.Tracks {
		entries = append(entries, entry{fp: fp, seen: parseTime(tr.LastSeen), keep: busy[fp] || tr.MergedAt != ""})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if a.keep != b.keep {
			if a.keep {
				return 1
			}
			return -1
		}
		return cmp.Or(a.seen.Compare(b.seen), strings.Compare(a.fp, b.fp))
	})
	for _, e := range entries[:len(entries)-maxTracks] {
		delete(l.Tracks, e.fp)
	}
}

func (m *Memory) has(id string) bool {
	return slices.ContainsFunc(m.Notes, func(n Note) bool { return n.ID == id })
}

func (m *Memory) add(n Note) bool {
	if m.has(n.ID) {
		return false
	}
	m.Notes = append([]Note{n}, m.Notes...)
	for len(m.Notes) > maxNotes {
		victim := len(m.Notes) - 1
		for i := len(m.Notes) - 1; i >= 0; i-- {
			if m.Notes[i].Source != noteAdmin {
				victim = i
				break
			}
		}
		m.Notes = slices.Delete(m.Notes, victim, victim+1)
	}
	return m.has(n.ID)
}

func (m *Memory) remove(id string) bool {
	n := len(m.Notes)
	m.Notes = slices.DeleteFunc(m.Notes, func(x Note) bool { return x.ID == id })
	return len(m.Notes) != n
}

func (m *Memory) count(source, task string) int {
	n := 0
	for _, x := range m.Notes {
		if x.Source == source && (task == "" || x.Task == task) {
			n++
		}
	}
	return n
}
