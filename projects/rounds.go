package projects

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// Trigger is a reason a follow-up round starts.
type Trigger string

const (
	triggerChecks   Trigger = "checks"
	triggerFeedback Trigger = "feedback"
	triggerConflict Trigger = "conflict"
)

type ciStatus string

const (
	ciPending ciStatus = "pending"
	ciPassed  ciStatus = "passed"
	ciFailed  ciStatus = "failed"
	ciNone    ciStatus = "none"
)

// ReviewState follows one open pull request until its checks pass and every review comment has an answer.
type ReviewState struct {
	Phase           Phase    `json:"phase"`
	Head            string   `json:"head,omitempty"`
	HeadAt          string   `json:"head_at,omitempty"` // when this head was first seen
	CI              ciStatus `json:"ci,omitempty"`
	FailedChecks    []string `json:"failed_checks,omitempty"`
	Conflict        bool     `json:"conflict,omitempty"`
	Pending         int      `json:"pending,omitempty"` // review comments waiting for an answer
	LastFeedbackAt  string   `json:"last_feedback_at,omitempty"`
	Waiting         string   `json:"waiting,omitempty"`          // the question or blocker a person has to answer
	Blocker         *Blocker `json:"blocker,omitempty"`          // set when what waits is failing checks, not a person
	ChecksHandled   string   `json:"checks_handled,omitempty"`   // head whose failing checks a round already took on
	ConflictHandled string   `json:"conflict_handled,omitempty"` // head whose conflict a round already took on
	RerunHead       string   `json:"rerun_head,omitempty"`       // head whose failed jobs were re-run
	Handled         []string `json:"handled,omitempty"`          // answered feedback ids, oldest first
	Rounds          []Round  `json:"rounds,omitempty"`
	NextRoundAfter  string   `json:"next_round_after,omitempty"`
	Draft           bool     `json:"draft,omitempty"`    // arbetern opened the pull request as a draft
	ReadyAt         string   `json:"ready_at,omitempty"` // when arbetern took the pull request out of draft
	DoneHead        string   `json:"done_head,omitempty"`
	DoneAt          string   `json:"done_at,omitempty"`

	Content      string      `json:"content,omitempty"`       // the head where the pull request's current changes first appeared
	ContentHead  string      `json:"content_head,omitempty"`  // the last head confirmed to carry those changes
	ContentBase  string      `json:"content_base,omitempty"`  // the base branch they were read against
	Diff         string      `json:"diff,omitempty"`          // fingerprint of the changed lines at ContentHead
	Lineage      []string    `json:"lineage,omitempty"`       // heads seen carrying those changes, oldest first
	RetargetedAt string      `json:"retargeted_at,omitempty"` // when a new base branch changed them; earlier approvals no longer count
	DoneContent  string      `json:"done_content,omitempty"`  // the changes the last ready note announced
	AutoMerge    *MergeState `json:"auto_merge,omitempty"`
}

// Blocker is failing checks a round reported it could not fix.
type Blocker struct {
	Head      string   `json:"head"`
	Checks    []string `json:"checks,omitempty"`
	At        string   `json:"at"`
	AlignedAt string   `json:"aligned_at,omitempty"` // when arbetern last merged the base in
	Aligns    int      `json:"aligns,omitempty"`
}

// Round is one follow-up session as a pull request records it; a task with several open ones records the same session on each.
type Round struct {
	N            int            `json:"n"`
	Trigger      []Trigger      `json:"trigger"` // empty when the round ran for another pull request of the task
	Status       Status         `json:"status"`  // dispatching | running | done | failed
	SessionID    string         `json:"session_id,omitempty"`
	Turns        int            `json:"turns,omitempty"`
	HeadBefore   string         `json:"head_before,omitempty"`
	HeadAfter    string         `json:"head_after,omitempty"`
	Items        []Feedback     `json:"items,omitempty"` // the comments to answer; bodies are dropped when the round ends
	Context      []Feedback     `json:"context,omitempty"`
	Checks       []CheckFailure `json:"checks,omitempty"`
	Outcome      *Outcome       `json:"outcome,omitempty"`
	Replies      int            `json:"replies,omitempty"`
	Learnings    int            `json:"learnings,omitempty"`
	Reporting    string         `json:"reporting,omitempty"` // guard while the report is posted; stale after 2m
	Bound        bool           `json:"bound,omitempty"`
	Interrupted  bool           `json:"interrupted,omitempty"` // the session was lost to infrastructure, so the round does not count
	ExitReason   string         `json:"exit_reason,omitempty"`
	Error        string         `json:"error,omitempty"`
	CreatedAt    string         `json:"created_at"`
	DispatchedAt string         `json:"dispatched_at,omitempty"`
	FinishedAt   string         `json:"finished_at,omitempty"`
}

// Feedback is one review comment a round answers or reads for context.
type Feedback struct {
	ID     string `json:"id"` // review:<id> | inline:<id> | comment:<id>
	Author string `json:"author"`
	Bot    bool   `json:"bot,omitempty"`
	State  string `json:"state,omitempty"`
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Thread int64  `json:"thread,omitempty"` // first comment of an inline thread
	Body   string `json:"body,omitempty"`
	URL    string `json:"url,omitempty"`
	At     string `json:"at"`
}

// CheckFailure is a failing check a round has to fix or explain.
type CheckFailure struct {
	Name        string   `json:"name"`
	Conclusion  string   `json:"conclusion"`
	URL         string   `json:"url,omitempty"`
	Title       string   `json:"title,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Annotations []string `json:"annotations,omitempty"`
	Log         string   `json:"log,omitempty"`
}

type observation struct {
	head         string
	seenHead     string // the head the ledger held when the pull request was read
	ci           ciStatus
	failed       []string
	conflict     bool
	pending      int
	lastFeedback time.Time
	changes      *changeRead // nil when the head kept its confirmed changes or they could not be read
}

type changeRead struct {
	epoch    string   // the head the changes first appeared at
	diff     string   // fingerprint of the head's changed lines
	base     string   // the base branch they were read against
	walked   []string // heads below this one with the same changes, newest first
	fresh    bool     // the changes are new; the epoch can still be the old one's when only the base changed
	retarget bool
}

type roundResult struct {
	head      string
	replies   int
	rerun     bool
	described *Outcome
	bodySHA   string
	title     string // the pull request's new title, when the round renamed it
}

type roundReport struct {
	outcome Outcome
	pulls   map[string]roundResult // by the lower-cased repository of each change
}

func (r roundReport) of(c *Change) roundResult { return r.pulls[strings.ToLower(c.Repo)] }

type roundPart struct {
	c  *Change
	rd *Round
}

func (t *Task) round(n int) []roundPart {
	var out []roundPart
	for _, c := range t.changes() {
		if c.Review == nil {
			continue
		}
		if rd := c.Review.round(n); rd != nil {
			out = append(out, roundPart{c: c, rd: rd})
		}
	}
	return out
}

// Every pull request of a round records its session alike, so the first record speaks for the round.
func (t *Task) roundRecord(n int) *Round {
	if parts := t.round(n); len(parts) > 0 {
		return parts[0].rd
	}
	return nil
}

func (t *Task) activeRound() *Round {
	for _, c := range t.changes() {
		if c.Review == nil {
			continue
		}
		if rd := c.Review.active(); rd != nil {
			return rd
		}
	}
	return nil
}

func (t *Task) roundNumbers() []int {
	var out []int
	for _, c := range t.changes() {
		if c.Review == nil {
			continue
		}
		for _, rd := range c.Review.Rounds {
			if !slices.Contains(out, rd.N) {
				out = append(out, rd.N)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (t *Task) waiting() string {
	for _, c := range t.openPulls() {
		if c.Review != nil && c.Review.Waiting != "" {
			return c.Review.Waiting
		}
	}
	return ""
}

func (r *Round) triggered() bool { return r != nil && len(r.Trigger) > 0 }

// A pull request the round pushed nothing to was not fixed by it. It has a question settled only when it waits for one, and none asked while it stays blocked on its own checks.
func (part roundPart) outcome(o Outcome, moved bool) Outcome {
	if moved {
		return o
	}
	rv := part.c.Review
	if o.Status == OutcomeFixed {
		o.Status = OutcomeAnswered
	}
	if rv.Waiting == "" {
		o.QuestionResolved = false
	}
	if !part.rd.triggered() && rv.Blocker != nil {
		o.Question = ""
	}
	return o
}

// personSpoke reports whether a person, not a bot, commented in the round: only a person can answer an open question.
func personSpoke(rd *Round) bool {
	return slices.ContainsFunc(rd.Items, func(f Feedback) bool { return !f.Bot })
}

// blocksOnChecks reports whether a cannot_fix report from this round leaves failing checks behind rather than something for a person: a person's comment, or a conflict, which a cannot_fix round never pushes past.
func blocksOnChecks(rd *Round) bool {
	return slices.Contains(rd.Trigger, triggerChecks) && !slices.Contains(rd.Trigger, triggerConflict) && !personSpoke(rd)
}

func roundBlocks(rd *Round, o Outcome) bool {
	return o.Question == "" && (o.Status == OutcomeCannotFix || o.Status == OutcomeAnswered && !o.QuestionResolved) && blocksOnChecks(rd)
}

func newBlocker(rd *Round, now time.Time) *Blocker {
	if !blocksOnChecks(rd) {
		return nil
	}
	b := &Blocker{Head: rd.HeadAfter, At: stamp(now)}
	for _, c := range rd.Checks {
		b.Checks = append(b.Checks, c.Name)
	}
	return b
}

// alignDue spaces arbetern's merges of the base into a blocked branch: an hour after the blocker, then twice as long each time, up to a day.
func (b *Blocker) alignDue(now time.Time) bool {
	wait := min(blockedAlignAfter<<min(b.Aligns, 5), blockedAlignMax)
	return !now.Before(parseTime(latest(b.At, b.AlignedAt)).Add(wait))
}

func (r *ReviewState) round(n int) *Round {
	for i := range r.Rounds {
		if r.Rounds[i].N == n {
			return &r.Rounds[i]
		}
	}
	return nil
}

func (r *ReviewState) active() *Round {
	for i := range r.Rounds {
		if isActive(r.Rounds[i].Status) {
			return &r.Rounds[i]
		}
	}
	return nil
}

// A round that ran only for another pull request of the task takes none of this one's budget.
func (r *ReviewState) used() int {
	n := 0
	for _, rd := range r.Rounds {
		if rd.SessionID != "" && !rd.Interrupted && rd.triggered() {
			n++
		}
	}
	return n
}

func (r *ReviewState) isHandled(id string) bool { return slices.Contains(r.Handled, id) }

func (r *ReviewState) markHandled(ids []string) {
	for _, id := range ids {
		if !r.isHandled(id) {
			r.Handled = append(r.Handled, id)
		}
	}
	if over := len(r.Handled) - maxHandled; over > 0 {
		r.Handled = slices.Clone(r.Handled[over:])
	}
}

func (r *ReviewState) quietSince() time.Time {
	at := parseTime(latest(latest(r.HeadAt, r.LastFeedbackAt), r.ReadyAt))
	for _, rd := range r.Rounds {
		if t := parseTime(rd.FinishedAt); t.After(at) {
			at = t
		}
	}
	return at
}

func (r *ReviewState) settle() {
	switch {
	case r.Phase == PhaseExhausted:
	case r.active() != nil:
		r.Phase = PhaseFixing
	case r.Waiting != "" && r.Blocker != nil:
		r.Phase = PhaseBlocked
	case r.Waiting != "":
		r.Phase = PhaseWaiting
	case r.DoneHead != "" && r.DoneHead == r.Head && r.Pending == 0 && r.CI != ciFailed:
		r.Phase = PhaseDone
	default:
		r.Phase = PhaseChecking
	}
}

func dropRoundBodies(rd *Round) {
	for i := range rd.Items {
		rd.Items[i].Body = ""
	}
	rd.Context, rd.Checks = nil, nil
}

func (l *Ledger) review(ref prRef) (*Task, *ReviewState) {
	t, c := l.openPull(ref)
	if c == nil || c.Review == nil {
		return nil, nil
	}
	return t, c.Review
}

func (l *Ledger) observe(ref prRef, o observation, now time.Time) bool {
	_, c := l.openPull(ref)
	if c == nil {
		return false
	}
	started := c.Review == nil
	if started {
		c.Review = &ReviewState{}
	}
	rv := c.Review
	before := *rv
	// A round that reported after the read may have moved the head on; an older read must not move it back.
	if o.head != "" && o.head != rv.Head && (o.seenHead == "" || rv.Head == o.seenHead) {
		if rv.AutoMerge != nil {
			rv.AutoMerge.headMoved(o.head)
		}
		rv.Head, rv.HeadAt = o.head, stamp(now)
	}
	seen := false
	if c := o.changes; c != nil && rv.Head == o.head && (rv.ContentHead != o.head || rv.ContentBase != c.base) {
		if c.fresh {
			if rv.AutoMerge != nil {
				rv.AutoMerge.changesChanged()
			}
			rv.Lineage, rv.RetargetedAt = nil, ""
			if c.retarget {
				rv.RetargetedAt = stamp(now)
			}
		}
		rv.Content, rv.Diff, rv.ContentHead, rv.ContentBase = c.epoch, c.diff, o.head, c.base
		rv.Lineage = appendLineage(rv.Lineage, c.walked, o.head)
		seen = true
	}
	if rv.ContentHead != "" && rv.ContentHead == rv.Head && rv.DoneContent == "" && slices.Contains(rv.Lineage, rv.DoneHead) {
		rv.DoneContent, seen = rv.Content, true
	}
	rv.CI, rv.Conflict, rv.Pending = o.ci, o.conflict, o.pending
	rv.FailedChecks = slices.Clone(o.failed)
	if !o.lastFeedback.IsZero() {
		rv.LastFeedbackAt = latest(rv.LastFeedbackAt, stamp(o.lastFeedback))
	}
	if rv.Blocker != nil && rv.Head == o.head && rv.CI == ciPassed {
		rv.Waiting, rv.Blocker = "", nil
	}
	rv.settle()
	return started || seen || rv.Head != before.Head || rv.CI != before.CI || rv.Conflict != before.Conflict || rv.Pending != before.Pending ||
		!slices.Equal(rv.FailedChecks, before.FailedChecks) || rv.LastFeedbackAt != before.LastFeedbackAt || rv.Phase != before.Phase
}

// Every followed open pull request records the round, also one the tick wants nothing for: the round's session may change it.
func (l *Ledger) addRound(id string, wants map[string]Round, maxRounds int, now time.Time) bool {
	t := l.task(id)
	if t == nil || t.Status != StatusPROpen || t.activeRound() != nil {
		return false
	}
	var parts []roundPart
	wanted := false
	for _, c := range t.openPulls() {
		rv := c.Review
		if rv == nil {
			continue
		}
		rd := wants[strings.ToLower(c.Repo)]
		if rv.used() >= maxRounds || rv.Phase == PhaseExhausted || parseTime(rv.NextRoundAfter).After(now) {
			rd = Round{}
		}
		if slices.Contains(rd.Trigger, triggerFeedback) {
			rd.Items = slices.DeleteFunc(slices.Clone(rd.Items), func(f Feedback) bool { return rv.isHandled(f.ID) })
			if len(rd.Items) == 0 {
				rd.Trigger = slices.DeleteFunc(slices.Clone(rd.Trigger), func(t Trigger) bool { return t == triggerFeedback })
			}
		}
		if !rd.triggered() {
			rd = Round{}
		}
		rd.HeadBefore = cmp.Or(rd.HeadBefore, rv.Head)
		wanted = wanted || rd.triggered()
		parts = append(parts, roundPart{c: c, rd: &rd})
	}
	if !wanted {
		return false
	}
	for _, part := range parts {
		rv := part.c.Review
		rv.Rounds = slices.DeleteFunc(rv.Rounds, func(r Round) bool { return r.Status == StatusFailed && r.SessionID == "" })
	}
	n := 1
	if seen := t.roundNumbers(); len(seen) > 0 {
		n = seen[len(seen)-1] + 1
	}
	for _, part := range parts {
		rd, rv := *part.rd, part.c.Review
		rd.N = n
		rd.Status = StatusDispatching
		rd.CreatedAt = stamp(now)
		rv.Rounds = append(rv.Rounds, rd)
		rv.AutoMerge.disarm()
		rv.settle()
	}
	return true
}

func (l *Ledger) claimAlign(ref prRef, head string, now time.Time) bool {
	_, rv := l.review(ref)
	if rv == nil || rv.Blocker == nil || rv.active() != nil || rv.Head != head || !rv.Blocker.alignDue(now) {
		return false
	}
	rv.Blocker.AlignedAt = stamp(now)
	rv.Blocker.Aligns++
	return true
}

func (l *Ledger) openRound(id string, n int) (*Task, []roundPart) {
	t := l.task(id)
	if t == nil || t.Status != StatusPROpen {
		return nil, nil
	}
	return t, t.round(n)
}

func (l *Ledger) roundRunning(id string, n int, st *started, now time.Time) bool {
	t, parts := l.openRound(id, n)
	if len(parts) == 0 || parts[0].rd.Status != StatusDispatching {
		return false
	}
	at := stamp(now)
	for _, part := range parts {
		rd := part.rd
		rd.Status = StatusRunning
		rd.SessionID = st.SessionID
		rd.DispatchedAt = at
		rd.Bound = true
	}
	t.UpdatedAt = at
	l.Totals.Sessions++
	l.Totals.Rounds++
	l.day(now).Sessions++
	return true
}

func (l *Ledger) failRound(id string, n int, from []Status, reason string, now time.Time) bool {
	t, parts := l.openRound(id, n)
	if len(parts) == 0 || !slices.Contains(from, parts[0].rd.Status) {
		return false
	}
	at := stamp(now)
	for _, part := range parts {
		rd, rv := part.rd, part.c.Review
		rd.Status = StatusFailed
		rd.Error = reason
		rd.Reporting = ""
		rd.FinishedAt = at
		dropRoundBodies(rd)
		rv.NextRoundAfter = stamp(now.Add(roundFailedCooldown))
		rv.settle()
	}
	t.UpdatedAt = at
	l.Totals.FailedSessions++
	return true
}

func roundReportFresh(rd *Round, now time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, rd.Reporting)
	return err == nil && now.Sub(at) < openingStaleAfter
}

func (l *Ledger) beginRoundReport(id string, n int, guard string, now time.Time) bool {
	_, parts := l.openRound(id, n)
	if len(parts) == 0 {
		return false
	}
	if rd := parts[0].rd; rd.Status != StatusRunning || rd.Outcome != nil || roundReportFresh(rd, now) {
		return false
	}
	for _, part := range parts {
		part.rd.Reporting = guard
	}
	return true
}

func (l *Ledger) clearRoundReport(id string, n int, guard string) bool {
	_, parts := l.openRound(id, n)
	if len(parts) == 0 || parts[0].rd.Reporting == "" || parts[0].rd.Reporting != guard {
		return false
	}
	for _, part := range parts {
		part.rd.Reporting = ""
	}
	return true
}

func (l *Ledger) finishRound(id string, n int, report roundReport, now time.Time) bool {
	t, parts := l.openRound(id, n)
	if len(parts) == 0 {
		return false
	}
	if rd := parts[0].rd; rd.Status != StatusRunning || rd.Outcome != nil {
		return false
	}
	dispatched := parseTime(parts[0].rd.DispatchedAt)
	t.settleAsked(parts, report.outcome)
	settled := settledWaits(parts, report.outcome)
	for _, part := range parts {
		rd := part.rd
		rd.Status = RoundDone
		rd.Reporting = ""
		rd.FinishedAt = stamp(now)
		o := recordRoundResult(t, part, report, settled, now)
		rd.Outcome = &o
	}
	if !dispatched.IsZero() && !now.Before(dispatched) {
		l.Totals.SessionMinutes = pushRing(l.Totals.SessionMinutes, now.Sub(dispatched).Minutes())
	}
	return true
}

func (l *Ledger) roundEnded(id string, n int, reason string, turns int, now time.Time) bool {
	_, parts := l.openRound(id, n)
	if len(parts) == 0 {
		return false
	}
	changed := false
	for _, part := range parts {
		rd := part.rd
		if rd.ExitReason == "" && reason != "" {
			rd.ExitReason = reason
			changed = true
		}
		if turns > 0 && rd.Turns != turns {
			rd.Turns = turns
			changed = true
		}
	}
	if rd := parts[0].rd; rd.Status == StatusRunning && rd.Outcome == nil && !roundReportFresh(rd, now) {
		l.failRound(id, n, []Status{StatusRunning}, "session ended without a report (exit: "+cmp.Or(reason, "unknown")+")", now)
		changed = true
	}
	return changed
}

func (l *Ledger) roundInterrupted(id string, n int, reason, detail string, now time.Time) bool {
	_, parts := l.openRound(id, n)
	if len(parts) == 0 {
		return false
	}
	changed := false
	for _, part := range parts {
		if part.rd.ExitReason == "" && reason != "" {
			part.rd.ExitReason = reason
			changed = true
		}
	}
	if rd := parts[0].rd; rd.Status != StatusRunning || rd.Outcome != nil || roundReportFresh(rd, now) {
		return changed
	}
	return l.postponeRound(id, n, []Status{StatusRunning}, interruptedError(reason, detail), now)
}

func (l *Ledger) postponeRound(id string, n int, from []Status, reason string, now time.Time) bool {
	if !l.failRound(id, n, from, reason, now) {
		return false
	}
	_, parts := l.openRound(id, n)
	for _, part := range parts {
		part.rd.Interrupted = true
		part.c.Review.NextRoundAfter = stamp(now.Add(interruptedRetry))
	}
	// failRound counted a failure, and this is none.
	l.Totals.FailedSessions--
	return true
}

func (l *Ledger) markReady(ref prRef, now time.Time) bool {
	_, rv := l.review(ref)
	if rv == nil || rv.ReadyAt != "" {
		return false
	}
	rv.ReadyAt = stamp(now)
	return true
}

func (l *Ledger) markDone(ref prRef, head, content string, now time.Time) bool {
	_, rv := l.review(ref)
	if rv == nil || head == "" || rv.Head != head || rv.DoneHead == head {
		return false
	}
	rv.DoneHead, rv.DoneAt, rv.DoneContent = head, stamp(now), content
	rv.settle()
	return true
}

func (l *Ledger) exhaust(ref prRef) bool {
	_, rv := l.review(ref)
	if rv == nil || rv.Phase == PhaseExhausted || rv.active() != nil {
		return false
	}
	rv.Phase = PhaseExhausted
	return true
}

func (l *Ledger) reconcileRounds(timeout time.Duration, now time.Time) bool {
	type ref struct {
		task   string
		n      int
		reason string
		from   Status
	}
	var stale []ref
	for i := range l.Tasks {
		t := &l.Tasks[i]
		if t.Status != StatusPROpen {
			continue
		}
		rd := t.activeRound()
		if rd == nil {
			continue
		}
		switch {
		case rd.Status == StatusDispatching && rd.SessionID == "" && now.Sub(parseTime(rd.CreatedAt)) > dispatchLostAfter:
			stale = append(stale, ref{t.ID, rd.N, lostDispatch, StatusDispatching})
		case rd.Status == StatusRunning && rd.Outcome == nil && rd.ExitReason != "" && !roundReportFresh(rd, now):
			stale = append(stale, ref{t.ID, rd.N, "session ended without a report (exit: " + rd.ExitReason + ")", StatusRunning})
		case rd.Status == StatusRunning && rd.Outcome == nil && !roundReportFresh(rd, now) && now.Sub(parseTime(cmp.Or(rd.DispatchedAt, rd.CreatedAt))) > timeout:
			stale = append(stale, ref{t.ID, rd.N, "session timed out", StatusRunning})
		}
	}
	for _, r := range stale {
		l.failRound(r.task, r.n, []Status{r.from}, r.reason, now)
	}
	return len(stale) > 0
}

func (l *Ledger) boundRoundSessions() map[string][]int {
	out := map[string][]int{}
	for i := range l.Tasks {
		t := &l.Tasks[i]
		for _, n := range t.roundNumbers() {
			if rd := t.roundRecord(n); rd != nil && rd.Bound {
				out[t.ID] = append(out[t.ID], n)
			}
		}
	}
	return out
}

// An answer on one pull request settles the same question on the task's others, unless the round ends needing a person.
func settledWaits(parts []roundPart, o Outcome) []string {
	if o.Status == OutcomeCannotFix {
		return nil
	}
	var out []string
	for _, part := range parts {
		if w := part.c.Review.Waiting; w != "" && personSpoke(part.rd) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// recordRoundResult applies what a round posted: the comments answered, the head it left, and the marks that keep the same checks or conflict from starting another round.
func recordRoundResult(t *Task, part roundPart, report roundReport, settled []string, now time.Time) Outcome {
	c, rd, rv := part.c, part.rd, part.c.Review
	res := report.of(c)
	rd.Replies = res.replies
	rd.HeadAfter = cmp.Or(res.head, rd.HeadBefore)
	o := part.outcome(report.outcome, rd.HeadAfter != rd.HeadBefore)
	ids := make([]string, 0, len(rd.Items))
	for _, it := range rd.Items {
		ids = append(ids, it.ID)
	}
	rv.markHandled(ids)
	if rd.HeadAfter == rd.HeadBefore {
		if slices.Contains(rd.Trigger, triggerChecks) {
			rv.ChecksHandled = rd.HeadBefore
		}
		if slices.Contains(rd.Trigger, triggerConflict) {
			rv.ConflictHandled = rd.HeadBefore
		}
	}
	if res.rerun {
		rv.RerunHead = rd.HeadAfter
	}
	if d := res.described; d != nil && c.PR != nil {
		c.PR.BodySHA = res.bodySHA
		if t.first(c) && t.Outcome != nil {
			t.Outcome.Summary, t.Outcome.Question, t.Outcome.Withheld = d.Summary, d.Question, d.Withheld
		}
	}
	if res.title != "" && c.PR != nil {
		c.PR.Title = res.title
	}
	// The round ran for this pull request when it had a reason of its own; any other hears only the round's question, or its answer.
	ranFor := rd.triggered()
	switch {
	case o.Question != "":
		rv.Waiting, rv.Blocker = o.Question, nil
	case ranFor && (o.Status == OutcomeCannotFix || roundBlocks(rd, o)):
		rv.Waiting, rv.Blocker = oneLine(o.Summary, maxQuestionChars), newBlocker(rd, now)
	case personSpoke(rd) || rv.Blocker != nil && o.Status == OutcomeFixed || o.QuestionResolved && (ranFor || rv.Blocker == nil):
		rv.Waiting, rv.Blocker = "", nil
	case rv.Blocker == nil && rv.Waiting != "" && slices.Contains(settled, rv.Waiting):
		rv.Waiting = ""
	}
	if rd.HeadAfter != rv.Head {
		rv.Head, rv.HeadAt = rd.HeadAfter, stamp(now)
	}
	dropRoundBodies(rd)
	rv.settle()
	t.UpdatedAt = stamp(now)
	return o
}

// recordRoundReplies keeps what a round posted when arbetern had ended it before its report landed, so the next round does not answer the same comments again.
func (l *Ledger) recordRoundReplies(id string, n int, report roundReport, now time.Time) bool {
	t, parts := l.openRound(id, n)
	if len(parts) == 0 || parts[0].rd.Outcome != nil {
		return false
	}
	t.settleAsked(parts, report.outcome)
	settled := settledWaits(parts, report.outcome)
	for _, part := range parts {
		recordRoundResult(t, part, report, settled, now)
	}
	return true
}

func (l *Ledger) unbindRounds(done map[string][]int) bool {
	changed := false
	for id, ns := range done {
		t := l.task(id)
		if t == nil {
			continue
		}
		for _, n := range ns {
			for _, part := range t.round(n) {
				if part.rd.Bound {
					part.rd.Bound = false
					changed = true
				}
			}
		}
	}
	return changed
}
