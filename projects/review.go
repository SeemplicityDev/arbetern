package projects

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/redact"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxListedChecks     = 10
	maxCheckAnnotations = 10
)

type prWatch struct {
	taskID  string
	change  string // the repository of the task's change, as the ledger names it
	owner   string
	repo    string
	number  int
	pr      *github.PRState
	items   []Feedback
	context []Feedback
	ci      ciStatus
	failed  []github.Check
	checks  []github.Check

	content      string
	lineage      []string
	retargetedAt time.Time
	snapshot     string
	reviews      []github.DiscussionItem
	ourAutoMerge bool
}

func (w prWatch) ref() prRef { return prRef{task: w.taskID, repo: w.change} }

type roundWant struct {
	watch   prWatch
	trigger []Trigger
}

func taskRounds(wants []roundWant) [][]roundWant {
	var out [][]roundWant
	at := map[string]int{}
	for _, want := range wants {
		i, seen := at[want.watch.taskID]
		if !seen {
			i = len(out)
			at[want.watch.taskID] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], want)
	}
	return out
}

func ciState(checks []github.Check) (ciStatus, []github.Check) {
	pending := false
	var failed []github.Check
	for _, c := range checks {
		switch {
		case c.Status != github.CheckCompleted:
			pending = true
		case c.Failed():
			failed = append(failed, c)
		}
	}
	switch {
	case pending:
		return ciPending, failed
	case len(failed) > 0:
		return ciFailed, failed
	case len(checks) == 0:
		return ciNone, nil
	}
	return ciPassed, nil
}

func feedbackID(kind string, id int64) string { return kind + ":" + strconv.FormatInt(id, 10) }

func sortFeedback(items []github.DiscussionItem, self string, rv *ReviewState) (act, context []Feedback, last time.Time) {
	var reports []Feedback
	for _, it := range items {
		mine := strings.EqualFold(it.Author, self)
		// A comment with arbetern's marker is its own, whichever GitHub identity posted it.
		if it.Body == "" || mine && (it.Kind != github.DiscussionComment || ownComment(it.Body)) || strings.Contains(it.Body, commentMarker) {
			continue
		}
		f := Feedback{
			ID:     feedbackID(it.Kind, it.ID),
			Author: it.Author,
			Bot:    it.Bot,
			State:  it.State,
			Path:   it.Path,
			Line:   it.Line,
			Body:   it.Body,
			URL:    it.URL,
			At:     stamp(it.CreatedAt),
		}
		if mine {
			// A CI that posts its reports with arbetern's own token: what a failing check found, never a comment to answer.
			f.Bot, f.At = true, stamp(laterOf(it.CreatedAt, it.UpdatedAt))
			reports = append(reports, f)
			continue
		}
		actionable := it.Trusted() && !it.Bot
		switch it.Kind {
		case github.DiscussionInline:
			f.Thread = it.Thread()
			actionable = it.Bot || it.Trusted()
		case github.DiscussionReview:
			actionable = actionable && (it.State == github.ReviewCommented || it.State == github.ReviewChangesRequested)
		}
		switch {
		case actionable && !rv.isHandled(f.ID):
			act = append(act, f)
			if it.CreatedAt.After(last) {
				last = it.CreatedAt
			}
		case !actionable && it.Bot:
			f.At = stamp(laterOf(it.CreatedAt, it.UpdatedAt))
			context = append(context, f)
		}
	}
	slices.SortStableFunc(act, func(a, b Feedback) int { return parseTime(a.At).Compare(parseTime(b.At)) })
	newest := func(a, b Feedback) int { return parseTime(b.At).Compare(parseTime(a.At)) }
	slices.SortStableFunc(reports, newest)
	slices.SortStableFunc(context, newest)
	context = append(reports, context...)
	if len(context) > maxContextComments {
		context = context[:maxContextComments]
	}
	return act, context, last
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func ownComment(body string) bool {
	return strings.Contains(body, commentMarker) || strings.Contains(body, footerPrefix) || strings.HasPrefix(body, "> ")
}

func (r *Registry) observePR(ctx context.Context, p *Project, led *Ledger, open openPull, read prRead, out *tickOutcome) (*Ledger, error) {
	self := r.tokenLogin(ctx)
	if self == "" {
		return led, errors.New("the GitHub token's login is unknown, so the project's own comments cannot be told apart")
	}
	if read.followErr != nil {
		return led, read.followErr
	}
	owner, repo, number, pr, discussion, checks := read.owner, read.repo, read.number, read.state, read.discussion, read.checks
	t, ref := open.task, open.ref()
	rv := open.change.Review
	if rv == nil {
		rv = &ReviewState{}
	}
	items, context, last := sortFeedback(discussion, self, rv)
	ci, failed := ciState(checks)
	names := make([]string, 0, len(failed))
	for _, c := range failed {
		names = append(names, c.Name)
	}
	obs := observation{
		head:         pr.HeadSHA,
		seenHead:     rv.Head,
		ci:           ci,
		failed:       names,
		conflict:     pr.Mergeable != nil && !*pr.Mergeable,
		pending:      len(items),
		lastFeedback: last,
	}
	var err error
	if obs.changes, err = r.readChanges(ctx, owner, repo, pr, rv); err != nil {
		taskLogger(p.ID, t.ID).Warn("the changes of the pull request could not be read", logs.PullRequestAttr(number), logs.ErrAttr(err))
	}
	reviews := slices.DeleteFunc(slices.Clone(discussion), func(it github.DiscussionItem) bool {
		return it.Kind != github.DiscussionReview || strings.EqualFold(it.Author, self)
	})
	now := time.Now().UTC()
	next, _, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.observe(ref, obs, now) })
	if err != nil {
		return led, err
	}
	w := prWatch{
		taskID: t.ID, change: ref.repo, owner: owner, repo: repo, number: number, pr: pr, items: items, context: context, ci: ci, failed: failed, checks: checks, reviews: reviews,
		ourAutoMerge: pr.AutoMerge && strings.EqualFold(pr.AutoMergeBy, self),
	}
	if _, nrv := next.review(ref); nrv != nil && nrv.ContentHead == pr.HeadSHA && nrv.ContentBase == pr.BaseRef {
		w.content, w.lineage, w.retargetedAt = nrv.Content, slices.Clone(nrv.Lineage), parseTime(nrv.RetargetedAt)
	}
	w.snapshot = mergeSnapshot(pr, w.content, checks, discussion, self, p.Review.effective().MergeMethod)
	out.watches = append(out.watches, w)
	return next, nil
}

func needsRound(rv *ReviewState, w prWatch, now time.Time) []Trigger {
	if rv.Phase == PhaseExhausted {
		return nil
	}
	settled := w.ci != ciPending || now.Sub(parseTime(rv.HeadAt)) > ciWaitLimit
	var need []Trigger
	if len(w.items) > 0 && settled {
		need = append(need, triggerFeedback)
	}
	if len(w.failed) > 0 && settled && rv.ChecksHandled != w.pr.HeadSHA && !blockedOn(rv.Blocker, w) {
		need = append(need, triggerChecks)
	}
	if rv.Conflict && rv.ConflictHandled != w.pr.HeadSHA {
		need = append(need, triggerConflict)
	}
	return need
}

// blockedOn reports whether every check failing now is one the blocker left failing, on its changes with at most the base merged in since.
func blockedOn(b *Blocker, w prWatch) bool {
	if b == nil || len(b.Checks) == 0 || b.Head != w.pr.HeadSHA && !slices.Contains(w.lineage, b.Head) {
		return false
	}
	return !slices.ContainsFunc(w.failed, func(c github.Check) bool { return !slices.Contains(b.Checks, c.Name) })
}

func takeOutOfDraft(rv *ReviewState, w prWatch) bool {
	// A person who turns the pull request back into a draft keeps it that way.
	return w.pr.Draft && rv.Draft && rv.ReadyAt == ""
}

func readyFor(rv *ReviewState, w prWatch, review Review, now time.Time) bool {
	switch {
	case rv.Phase == PhaseExhausted || rv.Waiting != "" || rv.Conflict || len(w.items) > 0:
		return false
	case w.ci == ciPending || w.ci == ciFailed:
		return false
	case w.ci == ciNone && now.Sub(parseTime(rv.HeadAt)) < ciNoChecksGrace:
		return false
	case rv.DoneHead == w.pr.HeadSHA && !takeOutOfDraft(rv, w):
		return false
	}
	return now.Sub(rv.quietSince()) >= time.Duration(review.SettleMinutes)*time.Minute
}

func (r *Registry) advanceReviews(ctx context.Context, p *Project, led *Ledger, out *tickOutcome) *Ledger {
	review := p.Review.effective()
	now := time.Now().UTC()
	for _, w := range out.watches {
		_, rv := led.review(w.ref())
		// The watch was read before rounds that reported during this tick: skip a moved head, drop comments since answered.
		if rv == nil || rv.active() != nil || rv.Head != w.pr.HeadSHA {
			continue
		}
		w.items = slices.DeleteFunc(slices.Clone(w.items), func(f Feedback) bool { return rv.isHandled(f.ID) })
		need := needsRound(rv, w, now)
		var ok bool
		if led, ok = r.followAutoMerge(ctx, p, led, w, review, need, now); !ok {
			continue
		}
		if _, rv = led.review(w.ref()); rv == nil {
			continue
		}
		switch {
		case len(need) > 0 && rv.used() >= review.MaxRounds:
			led = r.stopFollowing(ctx, p, led, w, rv, need)
		case len(need) > 0:
			if !parseTime(rv.NextRoundAfter).After(now) {
				out.rounds = append(out.rounds, roundWant{watch: w, trigger: need})
			}
		case rv.Blocker != nil:
			led = r.alignBlocked(ctx, p, led, w, now)
		case readyFor(rv, w, review, now):
			led = r.finishReview(ctx, p, led, w, now)
		case review.AutoMerge && w.content != "" && mergeReady(rv, w):
			led = r.autoMerge(ctx, p, led, w, review, now)
		}
	}
	return led
}

func (r *Registry) finishReview(ctx context.Context, p *Project, led *Ledger, w prWatch, now time.Time) *Ledger {
	k := p.ID
	_, rv := led.review(w.ref())
	if takeOutOfDraft(rv, w) {
		if err := r.gh.MarkReadyForReview(ctx, w.pr.NodeID); err != nil {
			taskLogger(k, w.taskID).Error("the pull request could not be marked ready for review", logs.PullRequestAttr(w.number), logs.ErrAttr(err))
			return led
		}
		r.gh.RequestCopilotReview(ctx, w.owner, w.repo, w.number)
		next, _, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.markReady(w.ref(), now) })
		if err != nil {
			taskLogger(k, w.taskID).Error("that the pull request is ready was not recorded", logs.PullRequestAttr(w.number), logs.ErrAttr(err))
			return led
		}
		taskLogger(k, w.taskID).Info("pull request marked ready for review", logs.PullRequestAttr(w.number))
		return next
	}
	if w.content == "" && rv.DoneContent != "" {
		return led
	}
	// The earlier ready note still holds while GitHub merges this head by itself, or when only the base branch was merged in.
	known := w.content != "" && rv.DoneContent != ""
	repeat := rv.DoneAt != "" && (known && rv.DoneContent == w.content || !known && w.pr.AutoMerge)
	if !repeat {
		if err := r.comment(ctx, p, w.taskID, w.owner, w.repo, w.number, doneComment(p, rv, w.pr.HeadSHA)); err != nil {
			taskLogger(k, w.taskID).Warn("the ready note was not posted", logs.PullRequestAttr(w.number), logs.ErrAttr(err))
			return led
		}
	}
	// The note is posted, so its record is written even when the tick is ending; without it the next tick posts the note again.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	next, _, err := r.mergeLedger(pctx, p.ID, led, func(l *Ledger) bool { return l.markDone(w.ref(), w.pr.HeadSHA, w.content, now) })
	if err != nil {
		taskLogger(k, w.taskID).Error("that the pull request is done was not recorded", logs.PullRequestAttr(w.number), logs.ErrAttr(err))
		return led
	}
	taskLogger(k, w.taskID).Info("pull request done", logs.PullRequestAttr(w.number), headAttr(shortSHA(w.pr.HeadSHA)))
	if t, c := next.pull(w.ref()); c != nil && !repeat {
		r.notify(p, t, noteReady(t, c))
	}
	return next
}

func (r *Registry) stopFollowing(ctx context.Context, p *Project, led *Ledger, w prWatch, rv *ReviewState, need []Trigger) *Ledger {
	k := p.ID
	if err := r.comment(ctx, p, w.taskID, w.owner, w.repo, w.number, exhaustedComment(rv, w, need)); err != nil {
		taskLogger(k, w.taskID).Warn("the stop note was not posted", logs.PullRequestAttr(w.number), logs.ErrAttr(err))
		return led
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	next, _, err := r.mergeLedger(pctx, p.ID, led, func(l *Ledger) bool { return l.exhaust(w.ref()) })
	if err != nil {
		taskLogger(k, w.taskID).Error("that the pull request ran out of rounds was not recorded", logs.PullRequestAttr(w.number), logs.ErrAttr(err))
		return led
	}
	taskLogger(k, w.taskID).Info("the pull request used its follow-up rounds", logs.PullRequestAttr(w.number), roundsAttr(rv.used()))
	if t, c := next.pull(w.ref()); c != nil {
		r.notify(p, t, noteExhausted(t, c, rv.used()))
	}
	return next
}

func (r *Registry) checkFailures(ctx context.Context, w prWatch) []CheckFailure {
	out := make([]CheckFailure, 0, min(len(w.failed), maxListedChecks))
	for i, c := range w.failed {
		if i == maxListedChecks {
			break
		}
		cf := CheckFailure{
			Name:       oneLine(c.Name, 200),
			Conclusion: c.Conclusion,
			URL:        c.URL,
			Title:      oneLine(redact.Text(c.Title), 300),
			Summary:    text.Truncate(redact.Text(c.Summary), 1000),
		}
		if c.ID != 0 && i < maxFailedChecks {
			if anns, err := r.gh.CheckAnnotations(ctx, w.owner, w.repo, c.ID); err == nil {
				for _, a := range anns[:min(len(anns), maxCheckAnnotations)] {
					cf.Annotations = append(cf.Annotations, oneLine(redact.Text(annotationLine(a)), 400))
				}
			}
			if c.App == "github-actions" {
				if logText, err := r.gh.JobLog(ctx, w.owner, w.repo, c.ID); err == nil {
					cf.Log = failureExcerpt(redact.Text(logText), checkLogChars)
				}
			}
		}
		out = append(out, cf)
	}
	return out
}

func failureExcerpt(log string, max int) string {
	if i := strings.Index(log, "##[error]"); i >= 0 {
		if end := strings.IndexByte(log[i:], '\n'); end >= 0 {
			log = log[:i+end]
		}
	}
	return text.TruncateStart(log, max)
}

func annotationLine(a github.Annotation) string {
	where := a.Path
	if a.Line > 0 {
		where += ":" + strconv.Itoa(a.Line)
	}
	head := strings.TrimSpace(strings.Join([]string{where, a.Level, a.Title}, " "))
	if head == "" {
		return a.Message
	}
	return head + " — " + a.Message
}

func (r *Registry) buildRound(ctx context.Context, want roundWant, most int) Round {
	w := want.watch
	rd := Round{Trigger: want.trigger, HeadBefore: w.pr.HeadSHA, Context: w.context}
	if slices.Contains(want.trigger, triggerFeedback) {
		rd.Items = w.items[:min(len(w.items), most)]
	}
	if slices.Contains(want.trigger, triggerChecks) {
		rd.Checks = r.checkFailures(ctx, w)
	}
	return rd
}

func (r *Registry) buildRounds(ctx context.Context, wants []roundWant) map[string]Round {
	// One work order and one report carry every pull request's comments, so together they bring what one alone may.
	asked := 0
	for _, want := range wants {
		if slices.Contains(want.trigger, triggerFeedback) {
			asked++
		}
	}
	most := maxRoundItems / max(asked, 1)
	built := make([]Round, len(wants))
	safego.Each("projects: build a round", len(wants), prReadsAtOnce, func(i int) { built[i] = r.buildRound(ctx, wants[i], most) })
	out := make(map[string]Round, len(wants))
	for i, want := range wants {
		out[strings.ToLower(want.watch.change)] = built[i]
	}
	return out
}

func (r *Registry) dispatchRounds(ctx context.Context, p *Project, limits Limits, out *tickOutcome) {
	led := out.ledger
	maxRounds := p.Review.effective().MaxRounds
	for _, wants := range taskRounds(out.rounds) {
		if !led.roundCapacity(limits) {
			break
		}
		taskID := wants[0].watch.taskID
		now := time.Now().UTC()
		rounds := r.buildRounds(ctx, wants)
		next, added, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.addRound(taskID, rounds, maxRounds, now) })
		if err != nil {
			out.fail("recording a follow-up round: %v", err)
			break
		}
		led = next
		t := led.task(taskID)
		if !added || t == nil || t.activeRound() == nil {
			continue
		}
		for _, want := range wants {
			if _, rv := led.review(want.watch.ref()); rv != nil && rv.active().triggered() {
				r.alignBranch(ctx, p, want.watch)
			}
		}
		var fired bool
		led, fired = r.fireRound(ctx, p, led, taskID, t.activeRound().N, out)
		if !fired {
			break
		}
	}
	out.ledger = led
}

// behindBase counts the base commits the branch lacks, or returns 0 when GitHub cannot merge them in itself.
func (r *Registry) behindBase(ctx context.Context, p *Project, w prWatch) int {
	if p.Review.effective().MergeMethod == github.MergeRebase || (w.pr.Mergeable != nil && !*w.pr.Mergeable) {
		return 0
	}
	behind, err := r.gh.CommitsBehind(ctx, w.owner, w.repo, w.pr.BaseRef, w.pr.HeadSHA)
	if err != nil {
		taskLogger(p.ID, w.taskID).Warn("the pull request could not be compared with its base", logs.PullRequestAttr(w.number), logs.BranchAttr(w.pr.BaseRef), logs.ErrAttr(err))
		return 0
	}
	return behind
}

// GitHub's own merge keeps approvals, which a session's merge commit would not; a conflicting branch is left to the round.
func (r *Registry) alignBranch(ctx context.Context, p *Project, w prWatch) {
	behind := r.behindBase(ctx, p, w)
	if behind == 0 {
		return
	}
	if err := r.gh.UpdatePullRequestBranch(ctx, w.owner, w.repo, w.number, w.pr.HeadSHA); err != nil {
		taskLogger(p.ID, w.taskID).Warn("the pull request could not be brought up to date before its round", logs.PullRequestAttr(w.number), logs.BranchAttr(w.pr.BaseRef), logs.ErrAttr(err))
		return
	}
	taskLogger(p.ID, w.taskID).Info("asked GitHub to merge the base into the pull request before its round", logs.PullRequestAttr(w.number), logs.BranchAttr(w.pr.BaseRef), behindAttr(behind))
}

// alignBlocked merges the base into a blocked branch as the base moves, so a fix that lands there reaches its checks.
func (r *Registry) alignBlocked(ctx context.Context, p *Project, led *Ledger, w prWatch, now time.Time) *Ledger {
	_, rv := led.review(w.ref())
	if w.ci != ciFailed || !rv.Blocker.alignDue(now) {
		return led
	}
	behind := r.behindBase(ctx, p, w)
	if behind == 0 {
		return led
	}
	next, claimed, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.claimAlign(w.ref(), w.pr.HeadSHA, now) })
	if err != nil || !claimed {
		if err != nil {
			taskLogger(p.ID, w.taskID).Error("the update of a blocked pull request could not be claimed", logs.PullRequestAttr(w.number), logs.ErrAttr(err))
		}
		return next
	}
	if err := r.gh.UpdatePullRequestBranch(ctx, w.owner, w.repo, w.number, w.pr.HeadSHA); err != nil {
		taskLogger(p.ID, w.taskID).Warn("a blocked pull request could not be brought up to date", logs.PullRequestAttr(w.number), logs.BranchAttr(w.pr.BaseRef), logs.ErrAttr(err))
		return next
	}
	taskLogger(p.ID, w.taskID).Info("asked GitHub to merge the base into a blocked pull request so its checks run again", logs.PullRequestAttr(w.number), logs.BranchAttr(w.pr.BaseRef), behindAttr(behind))
	return next
}

// fireRound reports whether dispatching may continue.
func (r *Registry) fireRound(ctx context.Context, p *Project, led *Ledger, taskID string, n int, out *tickOutcome) (*Ledger, bool) {
	var st *started
	err := errors.New("the task is no longer in the ledger")
	if t := led.task(taskID); t != nil {
		st, err = r.launch(ctx, p, t, n)
	}
	// The session may have opened either way; its result is recorded even when the tick is being cancelled.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	now := time.Now().UTC()
	if err != nil {
		reason := text.Truncate(err.Error(), maxErrorChars)
		transition := func(l *Ledger) bool { return l.failRound(taskID, n, []Status{StatusDispatching}, reason, now) }
		if errors.Is(err, sessions.ErrCapacity) {
			transition = func(l *Ledger) bool { return l.postponeRound(taskID, n, []Status{StatusDispatching}, reason, now) }
		}
		if next, _, merr := r.mergeLedger(pctx, p.ID, led, transition); merr != nil {
			taskLogger(p.ID, taskID).Error("the failure of a follow-up round was not recorded", roundAttr(n), logs.ErrAttr(merr))
		} else {
			led = next
		}
		if ctx.Err() == nil {
			out.noteFailedDispatch(err, reason)
		}
		return led, false
	}
	out.dispatched++
	next, applied, err := r.mergeLedger(pctx, p.ID, led, func(l *Ledger) bool { return l.roundRunning(taskID, n, st, now) })
	if err == nil && !applied {
		// The pod checked in first and its first call recorded the session.
		if t := next.task(taskID); t != nil {
			if rd := t.roundRecord(n); rd != nil && rd.SessionID == st.SessionID {
				applied = true
			}
		}
	}
	if err != nil || !applied {
		r.closeSession(pctx, st.SessionID)
		if err != nil {
			out.fail("recording the session of task %s round %d: %v", taskID, n, err)
			return led, false
		}
		return next, true
	}
	taskLogger(p.ID, taskID).Info("follow-up round dispatched", roundAttr(n), logs.SessionAttr(st.SessionID))
	return next, true
}

func shortSHA(sha string) string { return sha[:min(len(sha), 7)] }

const (
	commentMarker = "<!-- arbetern project comment -->"
	// footerPrefix starts the last line of comments written before every write shared one line.
	footerPrefix = "_Posted by the arbetern project "
)

func doneComment(p *Project, rv *ReviewState, head string) string {
	rounds := 0
	answered := 0
	for _, rd := range rv.Rounds {
		if rd.Status == RoundDone && rd.triggered() {
			rounds++
			answered += rd.Replies
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**Ready for review.** Every check passes on `%s`", shortSHA(head))
	if rounds > 0 {
		fmt.Fprintf(&b, " and every review comment has an answer (%s across %s)", plural(answered, "reply"), plural(rounds, "follow-up round"))
	} else {
		b.WriteString(" and there are no review comments to answer")
	}
	if review := p.Review.effective(); review.AutoMerge && (rv.AutoMerge == nil || !rv.AutoMerge.Held) {
		fmt.Fprintf(&b, ". If nothing changes for %s, arbetern turns on auto-merge (%s), and it merges once a person approves it.", plural(review.AutoMergeDelayMinutes, "minute"), review.MergeMethod)
	} else {
		b.WriteString(". This change still needs a person's review before it merges.")
	}
	return b.String()
}

func exhaustedComment(rv *ReviewState, w prWatch, need []Trigger) string {
	var left []string
	if slices.Contains(need, triggerFeedback) {
		left = append(left, plural(len(w.items), "unanswered review comment"))
	}
	if slices.Contains(need, triggerChecks) {
		names := make([]string, 0, len(w.failed))
		for _, c := range w.failed {
			names = append(names, "`"+strings.ReplaceAll(oneLine(c.Name, 100), "`", "'")+"`")
		}
		left = append(left, "failing checks "+strings.Join(names, ", "))
	}
	if slices.Contains(need, triggerConflict) {
		left = append(left, "a conflict with the base branch")
	}
	return fmt.Sprintf("**Stopping here.** The %s are used up and %s remain. Over to a person.",
		plural(rv.used(), "follow-up round"), strings.Join(left, " and "))
}

func plural(n int, noun string) string {
	switch {
	case n == 1:
		return "1 " + noun
	case len(noun) > 1 && noun[len(noun)-1] == 'y' && !strings.ContainsRune("aeiou", rune(noun[len(noun)-2])):
		return strconv.Itoa(n) + " " + strings.TrimSuffix(noun, "y") + "ies"
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func (r *Registry) settleRounds(ctx context.Context, led *Ledger, bound map[string][]int, now time.Time) map[string][]int {
	unbound := map[string][]int{}
	for id, ns := range bound {
		t := led.task(id)
		if t == nil {
			continue
		}
		for _, n := range ns {
			rd := t.roundRecord(n)
			if rd == nil {
				continue
			}
			if _, running := sessionFinished(t, n); running {
				continue
			}
			if r.settled(ctx, t, n, rd.SessionID, rd.Status == StatusFailed || isTerminal(t.Status), now) {
				unbound[id] = append(unbound[id], n)
			}
		}
	}
	return unbound
}
