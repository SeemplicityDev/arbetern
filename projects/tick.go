package projects

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/redact"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

var errPRUnread = errors.New("the pull request could not be read")

type tickOutcome struct {
	errs           []string
	ledger         *Ledger
	scanned        int
	groups         int
	dispatched     int
	dispatchFailed bool
	postponed      bool
	interrupted    bool
	watches        []prWatch
	rounds         []roundWant
}

func (o *tickOutcome) fail(format string, args ...any) {
	o.errs = append(o.errs, fmt.Sprintf(format, args...))
}

func (o *tickOutcome) lastError() string {
	return oneLine(redact.Text(strings.Join(o.errs, "; ")), maxErrorChars)
}

func (r *Registry) tick(ctx context.Context, id, trigger string) {
	k := id
	p, err := r.fetchProject(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		logger.Info("tick skipped: the project no longer exists", logs.ProjectAttr(k), logs.TriggerAttr(trigger))
		r.stopRunner(id)
		return
	case err != nil:
		logger.Warn("tick skipped: the project could not be read", logs.ProjectAttr(k), logs.TriggerAttr(trigger), logs.ErrAttr(err))
		return
	case !p.Enabled:
		logger.Info("tick skipped: the project is paused", logs.ProjectAttr(k), logs.TriggerAttr(trigger))
		return
	}
	if !r.tryBusy(k) {
		logger.Info("tick skipped: one is already running here", logs.ProjectAttr(k), logs.TriggerAttr(trigger))
		return
	}
	defer r.releaseBusy(k)
	lease := store.NewLease(r.b, "locks/projects/"+k, store.InstanceID(), leaseTTL)
	held, release, acquired, err := lease.Acquire(ctx)
	switch {
	case err != nil:
		logger.Warn("no lease for a tick, continuing without it", logs.ProjectAttr(k), logs.ErrAttr(err))
	case !acquired:
		logger.Info("tick skipped: one is running on another replica", logs.ProjectAttr(k), logs.TriggerAttr(trigger))
		return
	default:
		defer release()
		ctx = held
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, tickTimeout)
	defer cancel()

	start := time.Now()
	out := r.runTick(ctx, p, trigger)
	// A shutdown or a lost lease cut the tick short; that says nothing about the project.
	out.interrupted = parent.Err() != nil
	r.recordTick(p, out)
	logger.Info("tick done", logs.ProjectAttr(k), logs.TriggerAttr(trigger), eventsAttr(out.scanned), groupsAttr(out.groups), dispatchedAttr(out.dispatched), logs.DurationAttr(time.Since(start)), logs.DetailAttr(out.lastError()))
}

func (r *Registry) runTick(ctx context.Context, p *Project, trigger string) *tickOutcome {
	out := &tickOutcome{}
	limits := p.Limits.effective()
	led, err := r.readLedger(ctx, p.ID)
	if err != nil {
		out.fail("reading the ledger: %v", err)
		return out
	}
	healthy := true
	if led, err = r.reconcileTasks(ctx, p, led, limits); err != nil {
		out.fail("reconciling tasks: %v", err)
		healthy = false
	}
	if led, err = r.syncPRs(ctx, p, led, limits, out); err != nil {
		out.fail("syncing pull requests: %v", err)
		healthy = false
	}
	led = r.closeMergedTickets(ctx, p, led)
	if kind := kindOf(p.Signal.Type); kind.needsDatadog && r.deps.Datadog == nil {
		err = errors.New("nothing can be scanned: this deployment has no Datadog credentials")
	} else {
		led, err = kind.scan(r, ctx, p, led, limits, out, trigger == tickManual)
	}
	if err != nil {
		out.fail("%v", err)
		healthy = false
	}
	if led, _, err = r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.resolveDue(limits) }); err != nil {
		out.fail("resolving merged fixes: %v", err)
		healthy = false
	}
	led = r.expireTasks(ctx, p, led, limits)
	if p.Review.FollowUp && len(out.watches) > 0 {
		led = r.advanceReviews(ctx, p, led, out)
	}
	out.ledger = led
	r.dispatch(ctx, p, limits, out, healthy)
	return out
}

func (r *Registry) reconcileTasks(ctx context.Context, p *Project, led *Ledger, limits Limits) (*Ledger, error) {
	now := time.Now().UTC()
	led, _, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.reconcile(limits, now) })
	if err != nil {
		return led, err
	}
	if led, err = r.reconcileSessions(ctx, p, led, now); err != nil {
		return led, err
	}
	var unbound []string
	for i := range led.Tasks {
		t := &led.Tasks[i]
		for _, n := range lostDispatches(t, now) {
			r.closeDispatch(ctx, p.ID, t, n)
		}
		if !t.Bound {
			continue
		}
		if _, running := sessionFinished(t, 0); running {
			continue
		}
		if r.settled(ctx, t, 0, t.SessionID, t.Status == StatusFailed, now) {
			unbound = append(unbound, t.ID)
		}
	}
	if len(unbound) > 0 {
		if led, _, err = r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.unbind(unbound) }); err != nil {
			return led, err
		}
	}
	rounds := r.settleRounds(ctx, led, led.boundRoundSessions(), now)
	if len(rounds) == 0 {
		return led, nil
	}
	led, _, err = r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.unbindRounds(rounds) })
	return led, err
}

func (r *Registry) reconcileSessions(ctx context.Context, p *Project, led *Ledger, now time.Time) (*Ledger, error) {
	if r.deps.Sessions == nil {
		return led, nil
	}
	type ref struct {
		task, session string
		n             int
	}
	var running []ref
	for i := range led.Tasks {
		t := &led.Tasks[i]
		if t.Status == StatusRunning && t.Outcome == nil && t.ExitReason == "" && t.SessionID != "" && !openingFresh(t, now) {
			running = append(running, ref{t.ID, t.SessionID, 0})
		}
		if t.Status != StatusPROpen {
			continue
		}
		if rd := t.activeRound(); rd != nil && rd.Status == StatusRunning && rd.Outcome == nil && rd.ExitReason == "" && rd.SessionID != "" && !roundReportFresh(rd, now) {
			running = append(running, ref{t.ID, rd.SessionID, rd.N})
		}
	}
	for _, ref := range running {
		s, open, known := r.sessionOpen(ctx, ref.session)
		t := led.task(ref.task)
		if !known || open || t == nil {
			continue
		}
		end := sessionEnd{reason: exitGone}
		if s != nil {
			end = r.endOf(ctx, s)
		}
		wo := &workOrder{id: ref.session, project: p, ledger: led, task: t, roundN: ref.n}
		if _, err := r.recordEnd(ctx, wo, end); err != nil {
			return led, err
		}
		led = wo.ledger
	}
	return led, nil
}

func (r *Registry) settled(ctx context.Context, t *Task, round int, sessionID string, failed bool, now time.Time) bool {
	if r.deps.Sessions == nil {
		return true
	}
	_, open, known := r.sessionOpen(ctx, sessionID)
	if !known || !open {
		return known
	}
	if finished, _ := sessionFinished(t, round); failed || now.Sub(parseTime(finished)) > sessionWrapUp {
		r.closeSession(ctx, sessionID)
	}
	return false
}

func lostDispatches(t *Task, now time.Time) []int {
	recent := func(status Status, sessionID, finishedAt string) bool {
		return status == StatusFailed && sessionID == "" && now.Sub(parseTime(finishedAt)) < sessionWrapUp
	}
	var lost []int
	if recent(t.Status, t.SessionID, t.FinishedAt) {
		lost = append(lost, 0)
	}
	for _, n := range t.roundNumbers() {
		if rd := t.roundRecord(n); recent(rd.Status, rd.SessionID, rd.FinishedAt) {
			lost = append(lost, n)
		}
	}
	return lost
}

func prCoordinates(p *Project, c *Change) (owner, repo string, number int) {
	if o, n, num, err := github.ParsePRURL(c.PR.URL); err == nil {
		return o, n, num
	}
	r := p.repoFor(c)
	return r.Owner, r.Name, c.PR.Number
}

// prRead has a discussion and checks only while the project follows the pull request.
type prRead struct {
	owner, repo string
	number      int
	state       *github.PRState
	err         error
	discussion  []github.DiscussionItem
	checks      []github.Check
	followErr   error
}

func (r *Registry) readPRs(ctx context.Context, p *Project, open []openPull) []prRead {
	reads := make([]prRead, len(open))
	safego.Each("projects: read a pull request", len(open), prReadsAtOnce, func(i int) {
		reads[i].err = errPRUnread
		reads[i] = r.readPR(ctx, p, &open[i].change)
	})
	return reads
}

func (r *Registry) readPR(ctx context.Context, p *Project, c *Change) prRead {
	var read prRead
	read.owner, read.repo, read.number = prCoordinates(p, c)
	if read.repo == "" {
		return read
	}
	read.state, read.err = r.gh.PullRequestState(ctx, read.owner, read.repo, read.number)
	if read.err != nil || read.state.State == github.PRStateClosed || !p.Review.FollowUp {
		return read
	}
	read.discussion, read.followErr = r.gh.PullRequestDiscussion(ctx, read.owner, read.repo, read.number)
	if read.followErr == nil {
		read.checks, read.followErr = r.gh.ChecksForRef(ctx, read.owner, read.repo, read.state.HeadSHA)
	}
	return read
}

func (r *Registry) syncPRs(ctx context.Context, p *Project, led *Ledger, limits Limits, out *tickOutcome) (*Ledger, error) {
	open := led.openPulls(maxPRSync)
	if len(open) == 0 {
		return led, nil
	}
	if r.gh == nil {
		return led, errors.New("GitHub is not configured")
	}
	var errs []error
	reads := r.readPRs(ctx, p, open)
	for i, pull := range open {
		read := reads[i]
		t, ref := pull.task, pull.ref()
		owner, repo, number := read.owner, read.repo, read.number
		if repo == "" {
			continue
		}
		st, err := read.state, read.err
		if github.IsNotFound(err) {
			led = r.unreadablePR(ctx, p, led, pull, limits, number)
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if pull.change.PR.UnreadableSince != "" {
			if next, _, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.clearUnreadable(ref) }); err == nil {
				led = next
			}
		}
		if st.State != github.PRStateClosed {
			if p.Review.FollowUp {
				next, err := r.observePR(ctx, p, led, pull, read, out)
				if err != nil {
					errs = append(errs, fmt.Errorf("following pull request #%d: %w", number, err))
				}
				led = next
			}
			continue
		}
		snap := prSnapshot{CreatedAt: st.CreatedAt, MergedAt: st.MergedAt, ClosedAt: st.ClosedAt, Additions: st.Additions, Deletions: st.Deletions}
		now := time.Now().UTC()
		transition := func(l *Ledger) bool { return l.closePR(ref, snap, limits, now) }
		if st.Merged {
			transition = func(l *Ledger) bool { return l.mergePR(ref, snap, limits, now) }
		}
		next, changed, err := r.mergeLedger(ctx, p.ID, led, transition)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		led = next
		switch {
		case !changed:
		case st.Merged:
			taskLogger(p.ID, t.ID).Info("pull request merged", logs.PullRequestAttr(number))
			r.notify(p, &t, noteClosed(&t, &pull.change, true))
		default:
			taskLogger(p.ID, t.ID).Info("pull request closed without merging", logs.PullRequestAttr(number))
			r.noteReviewFeedback(ctx, p, pull, owner, repo, number)
			r.notify(p, &t, noteClosed(&t, &pull.change, false))
		}
	}
	return led, errors.Join(errs...)
}

func (r *Registry) expireTasks(ctx context.Context, p *Project, led *Ledger, limits Limits) *Ledger {
	keep := time.Duration(limits.TaskRetentionDays) * 24 * time.Hour
	now := time.Now().UTC()
	dropped := 0
	next, _, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool {
		dropped = l.expireTasks(keep, now)
		return dropped > 0
	})
	if err != nil {
		logger.Warn("finished tasks could not be dropped", logs.ProjectAttr(p.ID), logs.ErrAttr(err))
		return led
	}
	if dropped > 0 {
		logger.Info("finished tasks dropped", logs.ProjectAttr(p.ID), logs.CountAttr(dropped), retentionDaysAttr(limits.TaskRetentionDays))
	}
	return next
}

func (r *Registry) closeMergedTickets(ctx context.Context, p *Project, led *Ledger) *Ledger {
	if !p.doneOnMerge() || r.deps.Tickets == nil {
		return led
	}
	now := time.Now().UTC()
	for _, t := range led.mergedTickets(now, maxTicketCloses) {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := r.deps.Tickets.ResolveTicket(cctx, t.Ticket)
		cancel()
		if err != nil {
			taskLogger(p.ID, t.ID).Warn("the ticket could not be moved to Done", logs.TicketAttr(t.Ticket), logs.ErrAttr(err))
			continue
		}
		next, changed, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.setTicketDone(t.ID, now) })
		if err != nil {
			taskLogger(p.ID, t.ID).Error("that the ticket is done was not recorded", logs.TicketAttr(t.Ticket), logs.ErrAttr(err))
			continue
		}
		led = next
		if changed {
			taskLogger(p.ID, t.ID).Info("ticket done", logs.TicketAttr(t.Ticket))
		}
	}
	return led
}

// A lapsed token authorization also answers 404, so a pull request is given up only after unreadablePRGrace.
func (r *Registry) unreadablePR(ctx context.Context, p *Project, led *Ledger, pull openPull, limits Limits, number int) *Ledger {
	now := time.Now().UTC()
	t, ref := pull.task, pull.ref()
	since := parseTime(pull.change.PR.UnreadableSince)
	transition := func(l *Ledger) bool { return l.markUnreadable(ref, now) }
	if !since.IsZero() && now.Sub(since) > unreadablePRGrace {
		reason := fmt.Sprintf("pull request #%d has not been readable on GitHub since %s", number, pull.change.PR.UnreadableSince)
		transition = func(l *Ledger) bool { return l.giveUpPull(ref, reason, limits, now) }
	}
	next, changed, err := r.mergeLedger(ctx, p.ID, led, transition)
	if err != nil {
		taskLogger(p.ID, t.ID).Error("an unreadable pull request was not recorded", logs.PullRequestAttr(number), logs.ErrAttr(err))
		return led
	}
	if changed {
		taskLogger(p.ID, t.ID).Warn("the pull request is not readable on GitHub", logs.PullRequestAttr(number))
	}
	return next
}

// Notes are kept once per id, so a pull request in a further repository of the task gets its own.
func reviewNoteID(t *Task, c *Change) string {
	id := "review-" + t.ID
	if t.first(c) {
		return id
	}
	id += "-" + store.Slugify(c.Repo, "repo")
	return strings.TrimRight(id[:min(len(id), 64)], "-")
}

func (r *Registry) noteReviewFeedback(ctx context.Context, p *Project, pull openPull, owner, repo string, number int) {
	fb, err := r.gh.PullRequestFeedback(ctx, owner, repo, number, r.tokenLogin(ctx))
	if err != nil {
		logger.Warn("the feedback on a pull request could not be read", logs.ProjectAttr(p.ID), logs.PullRequestAttr(number), logs.ErrAttr(err))
		return
	}
	body := feedbackNote(number, fb)
	if body == "" {
		return
	}
	n := Note{ID: reviewNoteID(&pull.task, &pull.change), Text: body, Source: noteReview, Task: pull.task.ID, At: stamp(time.Now())}
	if _, _, err := r.mergeMemory(ctx, p.ID, func(m *Memory) bool { return m.add(n) }); err != nil {
		logger.Error("review feedback was not saved", logs.ProjectAttr(p.ID), logs.ErrAttr(err))
	}
}

func isBotLogin(login string) bool {
	return strings.HasSuffix(strings.ToLower(login), "[bot]") || strings.EqualFold(login, "copilot")
}

func feedbackNote(number int, fb *github.PRFeedback) string {
	if fb == nil {
		return ""
	}
	var parts []string
	add := func(c github.PRComment, label string) {
		body := oneLine(c.Body, 300)
		if body == "" || isBotLogin(c.Author) || strings.Contains(c.Body, commentMarker) {
			return
		}
		who := cmp.Or(c.Author, "someone")
		if label != "" {
			who += " (" + label + ")"
		}
		parts = append(parts, who+": "+body)
	}
	for _, rv := range fb.Reviews {
		add(rv, strings.ToLower(strings.ReplaceAll(rv.State, "_", " ")))
	}
	for _, c := range fb.Comments {
		label := ""
		if c.Path != "" {
			label = "on " + c.Path
		}
		add(c, label)
	}
	if len(parts) == 0 {
		return ""
	}
	note := fmt.Sprintf("PR #%d was closed without merging. Feedback: %s", number, strings.Join(parts, " | "))
	return text.Truncate(redact.Text(note), maxNoteChars)
}

func (r *Registry) scan(ctx context.Context, p *Project, led *Ledger, limits Limits, out *tickOutcome, _ bool) (*Ledger, error) {
	now := time.Now().UTC()
	var groupBy *regexp.Regexp
	if p.Signal.GroupPattern != "" {
		re, err := regexp.Compile(p.Signal.GroupPattern)
		if err != nil {
			return led, fmt.Errorf("signal.group_pattern: %w", err)
		}
		groupBy = re
	}
	var groups, sightings []Group
	seen := map[string]int{}
	next := map[string]time.Time{}
	var failed []error
	read := false
	// Each site keeps its own cursor, so a site that fails stays where it was while the others move on.
	for _, site := range p.Signal.sites() {
		since, until := scanWindow(led.siteCursor(site), p.Signal.lookback(), now)
		next[site] = since
		if !since.Before(until) {
			continue
		}
		client := r.datadogFor(site)
		if client == nil {
			failed = append(failed, fmt.Errorf("this deployment has no Datadog credentials for site %s", site))
			continue
		}
		res, err := client.ErrorGroupsBy(ctx, p.Signal.Query, since, until, scanMaxEvents, scanMaxSamples, groupBy)
		if err != nil {
			failed = append(failed, fmt.Errorf("scanning Datadog %s: %w", strings.ToUpper(site), err))
			continue
		}
		kept, err := filterGroups(res.Groups, p.Signal.Pattern)
		if err != nil {
			return led, fmt.Errorf("signal.pattern: %w", err)
		}
		read = true
		for _, g := range kept {
			ng := groupFromDatadog(g)
			ng.Site = site
			sightings = append(sightings, ng)
			if i, ok := seen[ng.Fingerprint]; ok {
				groups[i] = mergeSiteGroups(groups[i], ng)
				continue
			}
			seen[ng.Fingerprint] = len(groups)
			groups = append(groups, ng)
		}
		if res.Partial {
			logger.Warn("Datadog reported a partial result", logs.ProjectAttr(p.ID), logs.SiteAttr(site), logs.FromAttr(since.Format(time.RFC3339)), logs.UntilAttr(until.Format(time.RFC3339)))
		}
		out.scanned += res.Scanned
		siteNext := res.Next
		if siteNext.IsZero() || siteNext.After(until) {
			siteNext = until
		}
		if res.Truncated && !catchesUp(since, siteNext, until, p.interval()) {
			logger.Warn("the scan stopped at its limit of events, so the logs after it are skipped", logs.ProjectAttr(p.ID), logs.SiteAttr(site), eventsAttr(res.Scanned), logs.FromAttr(siteNext.Format(time.RFC3339)), logs.UntilAttr(until.Format(time.RFC3339)))
			siteNext = until
		}
		next[site] = siteNext
	}
	if !read {
		return led, errors.Join(failed...)
	}
	out.groups = len(groups)
	from, signal := led.scanFrom(), p.signalKey()
	updated, _, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.applyScan(from, signal, groups, sightings, next, limits, now) })
	if err != nil {
		return led, fmt.Errorf("recording the scan: %w", err)
	}
	return updated, errors.Join(failed...)
}

func (r *Registry) dispatch(ctx context.Context, p *Project, limits Limits, out *tickOutcome, newWork bool) {
	if !newWork && len(out.rounds) == 0 {
		return
	}
	if r.gh == nil {
		out.fail("GitHub is not configured, so no sessions are dispatched")
		return
	}
	// An open pull request is closer to done than new work, so its rounds go first.
	if len(out.rounds) > 0 {
		r.dispatchRounds(ctx, p, limits, out)
	}
	if !newWork || out.dispatchFailed || out.postponed {
		return
	}
	if p.Repo.org() {
		if repos, err := r.scopeRepos(ctx, p.Repo); err != nil || len(repos) == 0 {
			out.fail("no session is dispatched: %v", cmp.Or(err, errors.New("repo.include matches none of the repositories arbetern can see")))
			return
		}
	}
	led, signal := out.ledger, p.signalKey()
	for {
		now := time.Now().UTC()
		if !led.hasCapacity(limits, now) {
			break
		}
		cand, ok := led.pick(signal, limits, now)
		if !ok || (cand.Group.Reason == reasonFill && !led.fillCapacity(limits, now)) {
			break
		}
		group := cand.Group
		var err error
		if read := kindOf(group.kind()).evidence; read != nil {
			group, err = read(r, ctx, p, group, now)
		}
		if err != nil {
			out.fail("fetching the evidence for %s: %v", groupLabel(cand.Group), err)
			break
		}
		repo, err := r.taskRepo(ctx, p, group)
		if err != nil {
			out.fail("finding the repository of %s: %v", groupLabel(group), err)
			break
		}
		taskID, err := store.NewID()
		if err != nil {
			out.fail("creating a task id: %v", err)
			break
		}
		draft := Task{ID: taskID, Fingerprint: cand.Group.Fingerprint, Group: group, Change: Change{Repo: repo.Name, BaseBranch: repo.BaseBranch}}
		if is := group.Issue; is != nil {
			draft.Ticket, draft.TicketURL = is.Key, is.URL
		}
		next, _, err := r.mergeLedger(ctx, p.ID, led, func(l *Ledger) bool { return l.addTask(draft, limits, now) })
		if err != nil {
			out.fail("recording a task: %v", err)
			break
		}
		led = next
		if t := led.task(taskID); t == nil || t.Status != StatusDispatching {
			break
		}
		var fired bool
		led, fired = r.fireTask(ctx, p, led, taskID, out)
		if !fired {
			break
		}
	}
	out.ledger = led
}

// fireTask reports whether dispatching may continue.
func (r *Registry) fireTask(ctx context.Context, p *Project, led *Ledger, taskID string, out *tickOutcome) (*Ledger, bool) {
	var st *started
	err := errors.New("the task is no longer in the ledger")
	if t := led.task(taskID); t != nil {
		st, err = r.launch(ctx, p, t, 0)
	}
	// The session may have opened either way; its result is recorded even when the tick is being cancelled.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	now := time.Now().UTC()
	if err != nil {
		reason := text.Truncate(err.Error(), maxErrorChars)
		transition := func(l *Ledger) bool { return l.failTask(taskID, []Status{StatusDispatching}, reason, now) }
		if errors.Is(err, sessions.ErrCapacity) {
			transition = func(l *Ledger) bool { return l.postponeTask(taskID, reason, now) }
		}
		if next, _, merr := r.mergeLedger(pctx, p.ID, led, transition); merr != nil {
			taskLogger(p.ID, taskID).Error("the failure of a task was not recorded", logs.ErrAttr(merr))
		} else {
			led = next
		}
		if ctx.Err() == nil {
			out.noteFailedDispatch(err, reason)
		}
		return led, false
	}
	out.dispatched++
	next, applied, err := r.mergeLedger(pctx, p.ID, led, func(l *Ledger) bool { return l.markRunning(taskID, st, now) })
	if err == nil && !applied {
		// The pod checked in first and its first call recorded the session.
		if t := next.task(taskID); t != nil && t.SessionID == st.SessionID {
			applied = true
		}
	}
	if err != nil || !applied {
		r.closeSession(pctx, st.SessionID)
		if err != nil {
			out.fail("recording the session of task %s: %v", taskID, err)
			return led, false
		}
		taskLogger(p.ID, taskID).Warn("the task was no longer dispatching when its session started")
		return next, true
	}
	taskLogger(p.ID, taskID).Info("task dispatched", logs.SessionAttr(st.SessionID))
	return next, true
}

func (o *tickOutcome) noteFailedDispatch(err error, reason string) {
	// Waiting for session capacity must not count towards the automatic pause.
	if errors.Is(err, sessions.ErrCapacity) {
		o.postponed = true
	} else {
		o.dispatchFailed = true
	}
	o.fail("%s", reason)
}

func (r *Registry) recordTick(p *Project, out *tickOutcome) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	now := time.Now().UTC()
	lastErr := out.lastError()
	var stats *Stats
	if out.ledger != nil {
		s := computeStats(out.ledger, p, now)
		stats = &s
	}
	autoDisabled, reason := false, ""
	_, err := r.updateDescriptor(ctx, p.ID, func(d *Project) error {
		d.LastTick = stamp(now)
		if !out.interrupted {
			d.LastError = lastErr
		}
		if stats != nil {
			d.Stats = *stats
		}
		switch {
		case out.dispatchFailed:
			d.ConsecutiveFailures++
		case out.dispatched > 0:
			d.ConsecutiveFailures = 0
		}
		autoDisabled = d.Enabled && d.ConsecutiveFailures >= MaxConsecutiveFailures
		if autoDisabled {
			d.Enabled = false
			d.DisabledReason = fmt.Sprintf("auto-disabled after %d consecutive failed dispatches. Last error: %s", d.ConsecutiveFailures, d.LastError)
			reason = d.DisabledReason
		}
		return nil
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		// Deleted while this tick ran; its ledger writes may have recreated state nobody owns.
		r.deleteState(ctx, p.ID)
	case err != nil:
		logger.Error("the tick was not persisted", logs.ProjectAttr(p.ID), logs.ErrAttr(err))
	case autoDisabled:
		logger.Warn("project paused after consecutive failed dispatches", logs.ProjectAttr(p.ID), logs.FailuresAttr(MaxConsecutiveFailures), logs.DetailAttr(lastErr))
		r.stopRunner(p.ID)
		r.notify(p, nil, notePaused(p, reason))
	}
	r.states.Invalidate(p.ID)
}
