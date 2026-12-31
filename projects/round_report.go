package projects

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
)

type plannedReply struct {
	item Feedback
	body string
}

func (a reportArgs) roundOutcome(rd *Round, base, waiting string, byBranch bool, now time.Time) (Outcome, []plannedReply, string) {
	o, problem := a.common(now, 4000)
	if problem != "" {
		return o, nil, problem
	}
	if !slices.Contains(roundOutcomes, o.Status) {
		return o, nil, "status must be " + orList(roundOutcomes) + " in a follow-up round."
	}
	if len(a.More) > 0 {
		return o, nil, "more belongs to first sessions: a follow-up round works on the pull requests its task already has."
	}
	if a.QuestionResolved {
		switch {
		case waiting == "":
			return o, nil, "question_resolved needs an open question, and this pull request has none."
		case o.Question != "":
			return o, nil, "Pass question_resolved or question, not both: settle the open question, or ask one."
		case o.Status == OutcomeCannotFix:
			return o, nil, "question_resolved goes with fixed or answered: what is left after cannot_fix needs a person."
		}
		o.QuestionResolved = true
	}
	if o.Status == OutcomeFixed && byBranch {
		if o.Branch, problem = checkPushBranch(a.Branch, base); problem != "" {
			return o, nil, problem
		}
	}
	if a.RerunChecks && len(rd.Checks) == 0 {
		return o, nil, "rerun_checks needs failing checks in this round."
	}
	replies, problem := planReplies(rd.Items, a.Replies, o.Status != OutcomeCannotFix)
	return o, replies, problem
}

func planReplies(items []Feedback, args []replyArg, requireAll bool) ([]plannedReply, string) {
	if len(args) > maxReplies {
		return nil, fmt.Sprintf("replies holds at most %d entries.", maxReplies)
	}
	byID := make(map[string]Feedback, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	seen := map[string]bool{}
	out := make([]plannedReply, 0, len(args))
	for _, a := range args {
		id := strings.TrimSpace(a.ID)
		it, ok := byID[id]
		switch {
		case !ok:
			return nil, fmt.Sprintf("replies: %q is not one of this round's review comments.", oneLine(id, 64))
		case seen[id]:
			return nil, fmt.Sprintf("replies: %s is answered twice.", id)
		}
		body := strings.TrimSpace(stripControl(a.Body))
		if err := checkText("the reply to "+id, body, 1, maxReplyChars); err != nil {
			return nil, err.Error() + "."
		}
		seen[id] = true
		out = append(out, plannedReply{item: it, body: body})
	}
	if !requireAll {
		return out, ""
	}
	var missing []string
	for _, it := range items {
		if !seen[it.ID] {
			missing = append(missing, it.ID)
		}
	}
	if len(missing) > 0 {
		return nil, "Answer every review comment in replies; missing: " + strings.Join(missing, ", ") + "."
	}
	return out, ""
}

type pullAt struct {
	c      *Change
	owner  string
	repo   string
	number int
}

func (at pullAt) name() string { return at.owner + "/" + at.repo }

type pullReport struct {
	pullAt
	rd          *Round
	replies     []plannedReply
	branch      string // a branch the session pushed beside the pull request's own; "" is its own
	description string
	title       string
	settles     bool // the round settles the question its description shows

	landing landing
	said    Outcome // the round's outcome as this pull request records it
	plan    descriptionPlan
	problem string
	facts   []string // what arbetern did beside the replies, for the summary
	result  roundResult
}

func (pl *pullReport) head() string { return cmp.Or(pl.landing.head, pl.rd.HeadBefore) }

func (pl *pullReport) redescribes(p *Project) bool {
	return p.Review.DescriptionCheck != "" && pl.plan.next != nil && pl.head() == pl.rd.HeadBefore
}

func (s *workOrder) roundPulls() []*pullReport {
	var out []*pullReport
	for _, part := range s.task.round(s.roundN) {
		if !part.c.PR.open() || part.c.Review == nil {
			continue
		}
		owner, repo, number := prCoordinates(s.project, part.c)
		out = append(out, &pullReport{pullAt: pullAt{c: part.c, owner: owner, repo: repo, number: number}, rd: part.rd})
	}
	return out
}

func roundTarget(pulls []*pullReport, named string, needed bool) (*pullReport, string) {
	named = strings.TrimSpace(named)
	matches := func(pl *pullReport) bool {
		return strings.EqualFold(named, pl.repo) || strings.EqualFold(named, pl.name())
	}
	if len(pulls) == 1 {
		if named != "" && !matches(pulls[0]) {
			return nil, "In a follow-up round the repository is the pull request's, " + pulls[0].name() + "; leave repository out."
		}
		return pulls[0], ""
	}
	names := make([]string, len(pulls))
	for i, pl := range pulls {
		names[i] = pl.name()
	}
	if named == "" {
		if needed {
			return nil, "This task has pull requests in " + andList(names) + ": say in repository which one title or description is for."
		}
		return nil, ""
	}
	if i := slices.IndexFunc(pulls, matches); i >= 0 {
		return pulls[i], ""
	}
	return nil, "repository " + strconvQuote(named) + " holds none of this task's open pull requests, which are in " + andList(names) + "."
}

func everyItem(pulls []*pullReport) *Round {
	all := &Round{}
	for _, pl := range pulls {
		all.Items = append(all.Items, pl.rd.Items...)
		all.Checks = append(all.Checks, pl.rd.Checks...)
	}
	return all
}

func (r *Registry) reportRound(ctx context.Context, s *workOrder, a reportArgs) (string, bool, error) {
	rd := s.round()
	if rd == nil {
		return "This follow-up round is no longer in the ledger.", true, nil
	}
	if rd.Outcome != nil {
		return "An outcome (" + string(rd.Outcome.Status) + ") was already recorded for this round. You can stop now.", false, nil
	}
	now := time.Now().UTC()
	pulls := s.roundPulls()
	if len(pulls) == 0 {
		return "None of this round's pull requests is open any more, so nothing can be posted. You can stop now.", true, nil
	}
	// A round that started for several pull requests stays one of several when all but one of them are decided since.
	several := len(s.task.round(s.roundN)) > 1
	// With one pull request left, its work order may have asked for the branch, as a round for one does.
	named := strings.TrimSpace(a.Branch)
	byBranch := !several || len(pulls) == 1 && named != ""
	description := strings.TrimSpace(stripControl(a.Description))
	target, problem := roundTarget(pulls, a.Repository, description != "" || strings.TrimSpace(a.Title) != "")
	if problem != "" {
		return problem, true, nil
	}
	base := ""
	if target != nil {
		base = s.project.repoFor(target.c).BaseBranch
	}
	o, replies, problem := a.roundOutcome(everyItem(pulls), base, s.task.waiting(), byBranch, now)
	if problem == "" && description != "" {
		if problem = checkRoundDescription(s.project, description); problem == "" {
			problem = r.placeholderProblem(ctx, s.project, s.project.repoFor(target.c), "description", description)
		}
	}
	if problem == "" && o.Title != "" {
		problem = titleProblem(s.project, o.Title)
	}
	if problem == "" && o.Status == OutcomeFixed && o.Branch != "" {
		if err := s.branchAllowed(target.c, o.Branch); err != nil {
			problem = "Report the pull request's branch or a name derived from it: " + err.Error() + "."
		}
	}
	if problem == "" && !byBranch && named != "" && !slices.ContainsFunc(pulls, func(pl *pullReport) bool { return pl.c.Branch == named }) {
		problem = "In a round over several pull requests, push to each pull request's own branch: " + strconvQuote(named) + " is none of them."
	}
	switch {
	case problem != "":
		return problem, true, nil
	case rd.Status != StatusRunning:
		return "This follow-up round is not running (" + string(rd.Status) + ").", true, nil
	case r.gh == nil:
		return "GitHub is not configured in this deployment, so nothing can be posted.", true, nil
	}
	taskID, n := s.task.ID, s.roundN
	guard := now.Format(time.RFC3339Nano)
	if _, err := r.apply(ctx, s, func(l *Ledger) bool { return l.beginRoundReport(taskID, n, guard, now) }); err != nil {
		return "", false, err
	}
	if rd = s.round(); rd == nil || rd.Reporting != guard {
		if rd != nil && rd.Outcome != nil {
			return "An outcome (" + string(rd.Outcome.Status) + ") was already recorded for this round. You can stop now.", false, nil
		}
		return "This round's report is already being recorded; call report_outcome again in a minute if it does not finish.", true, nil
	}
	// The guard read the ledger again, so the round is taken from that reading from here on.
	pulls, target = s.pullReports(target, description, o, replies)
	if problem := r.landPulls(ctx, s, pulls, o, several); problem != "" {
		r.releaseRoundReport(s, guard)
		return problem, true, nil
	}
	pulls = slices.DeleteFunc(pulls, func(pl *pullReport) bool { return pl.landing.gone })
	safego.Each("projects: answer a round", len(pulls), prReadsAtOnce, func(i int) { r.postAnswers(ctx, s, pulls[i], a.RerunChecks) })
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	safego.Each("projects: sum up a round", len(pulls), prReadsAtOnce, func(i int) { r.postSummary(ctx, pctx, s, pulls[i], a.RerunChecks, several) })
	report := roundReport{outcome: s.kept(o), pulls: make(map[string]roundResult, len(pulls))}
	posted := 0
	for _, pl := range pulls {
		report.pulls[strings.ToLower(pl.c.Repo)] = pl.result
		posted += pl.result.replies
	}
	changed, err := r.apply(pctx, s, func(l *Ledger) bool { return l.finishRound(taskID, n, report, now) })
	if err != nil {
		taskLogger(s.project.ID, taskID).Error("the report of a round was not recorded", roundAttr(n), logs.ErrAttr(err))
		return "Your replies and summary are posted, but arbetern could not record the round. Do not report again; you can stop now.", false, nil
	}
	if !changed {
		status := "ended"
		if rd = s.round(); rd != nil {
			status = string(rd.Status)
		}
		taskLogger(s.project.ID, taskID).Info("the round ended before its report landed, and its replies stay posted", roundAttr(n), logs.StateAttr(string(status)))
		if _, err := r.apply(pctx, s, func(l *Ledger) bool { return l.recordRoundReplies(taskID, n, report, now) }); err != nil {
			taskLogger(s.project.ID, taskID).Error("the replies of a round were not recorded", roundAttr(n), logs.ErrAttr(err))
		}
		return "Your replies and summary are posted, but arbetern had already ended this round (" + status + "). Do not report again; you can stop now.", false, nil
	}
	taskLogger(s.project.ID, taskID).Info("round reported", roundAttr(n), logs.OutcomeAttr(string(o.Status)), repliesAttr(posted), logs.CountAttr(len(replies)))
	r.refreshStats(s.project.ID, s.ledger)
	r.notifyNeed(s.project, s.task, o, noteRound(s.task, o))
	if description != "" && (target == nil || target.result.described == nil) {
		return "Recorded, but the pull request description could not be updated; the round summary says why. You can stop now.", false, nil
	}
	return "Recorded. You can stop now.", false, nil
}

func (s *workOrder) pullReports(about *pullReport, description string, o Outcome, replies []plannedReply) (pulls []*pullReport, target *pullReport) {
	pulls = s.roundPulls()
	settled := settledWaits(s.task.round(s.roundN), o)
	for _, pl := range pulls {
		rv := pl.c.Review
		// An answered question leaves every description, also one whose pull request got blocked since; only another question of its own stays.
		another := rv.Blocker == nil && rv.Waiting != "" && !slices.Contains(settled, rv.Waiting)
		pl.settles = personSpoke(pl.rd) || o.QuestionResolved || len(settled) > 0 && !another
		for _, reply := range replies {
			if slices.ContainsFunc(pl.rd.Items, func(f Feedback) bool { return f.ID == reply.item.ID }) {
				pl.replies = append(pl.replies, reply)
			}
		}
		if about != nil && strings.EqualFold(pl.c.Repo, about.c.Repo) {
			target = pl
			pl.description, pl.title, pl.branch = description, o.Title, o.Branch
		}
	}
	return pulls, target
}

// Everything that can still refuse the report happens here, before anything is posted.
func (r *Registry) landPulls(ctx context.Context, s *workOrder, pulls []*pullReport, o Outcome, several bool) string {
	const interrupted = "arbetern failed while it read the pull request; call report_outcome again in a minute."
	safego.Each("projects: land a round", len(pulls), prReadsAtOnce, func(i int) {
		pl := pulls[i]
		pl.problem = interrupted
		var land landing
		problem := ""
		if o.Status == OutcomeFixed {
			land, problem = r.landRound(ctx, pl.rd, pl.pullAt, pl.branch, several)
		}
		pl.said = roundPart{c: pl.c, rd: pl.rd}.outcome(o, land.moved)
		if problem == "" && !land.gone {
			pl.plan = r.planDescription(ctx, s, pl.pullAt, pl.description, pl.said, pl.settles)
			if pl.description != "" && pl.plan.edited {
				problem = "The pull request description was edited on GitHub since arbetern wrote it, so arbetern will not replace it: call report_outcome again without description, and say in your reply what the description should change."
			}
		}
		pl.landing, pl.problem = land, problem
		pl.result.head = pl.head()
	})
	for _, pl := range pulls {
		if pl.problem != "" {
			if len(pulls) > 1 {
				return pl.name() + ": " + pl.problem
			}
			return pl.problem
		}
	}
	if o.Status != OutcomeFixed {
		return ""
	}
	open := slices.DeleteFunc(slices.Clone(pulls), func(pl *pullReport) bool { return pl.landing.gone })
	switch {
	case len(open) == 0:
		return "The pull request is no longer open, so nothing can be added to it."
	case slices.ContainsFunc(open, func(pl *pullReport) bool { return pl.landing.moved }):
		return ""
	case len(open) > 1:
		return "Nothing new is on any of the pull request branches yet: commit in each repository you changed, push it to its pull request's branch, then call report_outcome again."
	}
	branch := cmp.Or(open[0].branch, open[0].c.Branch)
	return "Nothing new is on " + branch + " yet: commit, push with `git push origin HEAD:" + branch + "`, then call report_outcome again."
}

func (r *Registry) postAnswers(ctx context.Context, s *workOrder, pl *pullReport, rerunAsked bool) {
	p, rd := s.project, pl.rd
	if pl.landing.rewritten {
		taskLogger(p.ID, s.task.ID).Warn("the pull request branch no longer contains the commit the round started from", roundAttr(s.roundN), headAttr(shortSHA(rd.HeadBefore)))
		pl.facts = append(pl.facts, "The pull request branch no longer contains `"+shortSHA(rd.HeadBefore)+"`, the head this round started from: its history was rewritten while the round ran.")
	}
	var botThreads []int64
	pl.result.replies, botThreads = r.postReplies(ctx, p, s.task.ID, pl.owner, pl.repo, pl.number, pl.replies)
	if pl.said.Status != OutcomeCannotFix && len(botThreads) > 0 {
		resolved, err := r.gh.ResolveReviewThreads(ctx, pl.owner, pl.repo, pl.number, botThreads)
		if err != nil {
			taskLogger(p.ID, s.task.ID).Warn("the review threads a round answered were not resolved", roundAttr(s.roundN), logs.ErrAttr(err))
		}
		if resolved > 0 {
			pl.facts = append(pl.facts, "Resolved "+plural(resolved, "review thread")+" an automated reviewer started, each answered in its thread.")
		}
	}
	pl.result.rerun = rerunAsked && pl.result.head == rd.HeadBefore && !pl.redescribes(p) && r.rerunChecks(ctx, pl.pullAt, rd)
}

func (r *Registry) postSummary(ctx, pctx context.Context, s *workOrder, pl *pullReport, rerunAsked, several bool) {
	p, rd, head := s.project, pl.rd, pl.result.head
	var fact string
	if pl.result.described, pl.result.bodySHA, fact = r.applyDescription(pctx, s, pl.pullAt, pl.plan); fact != "" {
		pl.facts = append(pl.facts, fact)
	}
	if pl.redescribes(p) {
		// A workflow reads the description only when it runs, and re-running its failed jobs alone keeps their earlier result.
		if check := p.Review.DescriptionCheck; pl.result.described != nil && r.recheck(pctx, pl.owner, pl.repo, head, check) {
			pl.facts = append(pl.facts, "Re-ran the workflow of `"+check+"` on `"+shortSHA(head)+"` so it reads the new description.")
		} else if rerunAsked {
			pl.result.rerun = r.rerunChecks(pctx, pl.pullAt, rd)
		}
	}
	if pl.result.title, fact = r.retitle(pctx, s, pl.pullAt, pl.title); fact != "" {
		pl.facts = append(pl.facts, fact)
	}
	// A pull request the round had nothing to answer on and left as it was hears nothing, unless the round asks it its question.
	if several && !rd.triggered() && !pl.landing.moved && pl.result.described == nil && pl.result.title == "" && pl.said.Question == "" {
		return
	}
	summary := roundComment(p, rd, pl.said, pl.owner, pl.repo, head, pl.result.replies, pl.result.rerun, pl.facts)
	if err := r.comment(ctx, p, s.task.ID, pl.owner, pl.repo, pl.number, summary); err != nil {
		taskLogger(p.ID, s.task.ID).Warn("the round summary was not posted", roundAttr(s.roundN), logs.ErrAttr(err))
	}
}

func checkRoundDescription(p *Project, description string) string {
	if p.Conventions.Description != descriptionSession {
		return "description is not used in this project: arbetern writes the pull request description from the first report."
	}
	if err := checkText("description", description, 1, maxSessionSummary); err != nil {
		return err.Error() + "."
	}
	return ""
}

type descriptionPlan struct {
	next   *Outcome // nil when the description stays
	body   string
	edited bool // the live description is not the one arbetern last wrote
	reason string
}

// planDescription works out whether the round changes what the description shows: the session's new description, or the decision callout.
func (r *Registry) planDescription(ctx context.Context, s *workOrder, at pullAt, description string, o Outcome, settles bool) descriptionPlan {
	t, c := s.task, at.c
	if t.Outcome == nil || c.PR == nil {
		return descriptionPlan{reason: "the task has no recorded description"}
	}
	// The ledger keeps the report behind the task's first pull request only; of the others it knows the description's hash.
	own := t.first(c)
	next := Outcome{Status: OutcomeFixed}
	if own {
		next = *t.Outcome
	}
	next.Summary = cmp.Or(description, next.Summary)
	asks := o.Question != "" || settles
	switch {
	case o.Question != "":
		next.Question = o.Question
	case settles:
		next.Question = ""
	}
	if own && next.Summary == t.Outcome.Summary && next.Question == t.Outcome.Question || !own && description == "" && !asks {
		return descriptionPlan{}
	}
	pr, err := r.gh.PullRequestState(ctx, at.owner, at.repo, at.number)
	if err != nil {
		taskLogger(s.project.ID, t.ID).Warn("the pull request description could not be read", roundAttr(s.roundN), logs.ErrAttr(err))
		return descriptionPlan{reason: "GitHub could not be read"}
	}
	// The ledger may hold none of the text, so what the round leaves alone comes from the live description.
	callout, rest := splitCallout(pr.Body)
	if description != "" {
		_, rest = splitCallout(prBody(s.project, t, next, r.repoMark(ctx, s.project, t.ID, at.owner, at.repo)))
	}
	if own && next.Question != t.Outcome.Question || !own && asks {
		callout = questionCallout(next.Question)
	}
	body := callout + rest
	if !own && description == "" && bodySHA(body) == bodySHA(pr.Body) {
		return descriptionPlan{}
	}
	if !arbeternWrote(c, pr.Body) {
		return descriptionPlan{edited: true, reason: "someone edited it on GitHub since arbetern wrote it"}
	}
	if description == "" && bodySHA(body) == c.PR.BodySHA {
		return descriptionPlan{}
	}
	next = s.kept(next)
	return descriptionPlan{next: &next, body: body}
}

func (r *Registry) retitle(ctx context.Context, s *workOrder, at pullAt, title string) (applied, fact string) {
	t, c := s.task, at.c
	if title == "" || c.PR == nil {
		return "", ""
	}
	next := prTitle(s.project, t, title)
	if next == c.PR.Title {
		return "", ""
	}
	pr, err := r.gh.PullRequestState(ctx, at.owner, at.repo, at.number)
	switch {
	case err != nil:
		taskLogger(s.project.ID, t.ID).Warn("the pull request title could not be read", roundAttr(s.roundN), logs.ErrAttr(err))
		return "", "The pull request title was left as is: GitHub could not be read."
	case pr.Title != c.PR.Title:
		return "", "The pull request title was left as is: someone renamed it on GitHub since arbetern set it."
	}
	if err := r.gh.EditPullRequest(ctx, at.owner, at.repo, at.number, next, ""); err != nil {
		taskLogger(s.project.ID, t.ID).Warn("the pull request could not be renamed", roundAttr(s.roundN), logs.ErrAttr(err))
		return "", "The pull request title could not be updated: GitHub refused the edit."
	}
	return next, "Renamed the pull request to " + codeSpan(next) + "."
}

func arbeternWrote(c *Change, body string) bool {
	return c.PR.BodySHA != "" && bodySHA(body) == c.PR.BodySHA
}

func (r *Registry) applyDescription(ctx context.Context, s *workOrder, at pullAt, plan descriptionPlan) (described *Outcome, sha, fact string) {
	switch {
	case plan.next == nil && plan.reason != "":
		return nil, "", "The pull request description was left as is: " + plan.reason + "."
	case plan.next == nil:
		return nil, "", ""
	}
	if err := r.gh.EditPullRequest(ctx, at.owner, at.repo, at.number, "", plan.body); err != nil {
		// GitHub may have applied the edit and failed only to answer.
		if pr, rerr := r.gh.PullRequestState(ctx, at.owner, at.repo, at.number); rerr != nil || bodySHA(pr.Body) != bodySHA(plan.body) {
			taskLogger(s.project.ID, s.task.ID).Warn("the pull request description could not be updated", roundAttr(s.roundN), logs.ErrAttr(err))
			return nil, "", "The pull request description could not be updated: GitHub refused the edit."
		}
	}
	return plan.next, bodySHA(plan.body), "Updated the pull request description."
}

func bodySHA(body string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))))
	return hex.EncodeToString(sum[:])
}

func (r *Registry) releaseRoundReport(s *workOrder, guard string) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	taskID, n := s.task.ID, s.roundN
	if _, err := r.apply(ctx, s, func(l *Ledger) bool { return l.clearRoundReport(taskID, n, guard) }); err != nil {
		taskLogger(s.project.ID, taskID).Warn("the report guard could not be cleared", roundAttr(n), logs.ErrAttr(err))
	}
}

type landing struct {
	head      string
	moved     bool // commits are on it beyond the head the round started from
	rewritten bool // its history no longer holds that head
	gone      bool // it is no longer open
}

// landRound finds the pull request head the round's commits are on; a branch pushed beside the pull request's own is moved onto it.
func (r *Registry) landRound(ctx context.Context, rd *Round, at pullAt, branch string, several bool) (landing, string) {
	gh, owner, repo := r.gh, at.owner, at.repo
	pr, err := gh.PullRequestState(ctx, owner, repo, at.number)
	switch {
	case err != nil:
		return landing{}, "Could not read the pull request on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	case pr.State != github.PRStateOpen:
		return landing{gone: true}, ""
	case (branch == "" || branch == pr.HeadRef) && pr.HeadSHA == rd.HeadBefore:
		return landing{head: pr.HeadSHA}, ""
	case branch == "" || branch == pr.HeadRef:
		if several {
			// With several pull requests a moved head tells where the round pushed: not where its start is unknown, nor where GitHub merged the base in.
			if rd.HeadBefore == "" {
				return landing{}, ""
			}
			switch _, baseOnly, err := r.baseMergesSince(ctx, owner, repo, pr.BaseRef, []string{rd.HeadBefore}, pr.HeadSHA); {
			case err != nil:
				return landing{}, "Could not read the pull request's commits on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
			case baseOnly:
				return landing{head: rd.HeadBefore}, ""
			}
		}
		_, behind, err := gh.Divergence(ctx, owner, repo, rd.HeadBefore, pr.HeadSHA)
		return landing{head: pr.HeadSHA, moved: true, rewritten: err == nil && behind > 0}, ""
	}
	sha, err := gh.BranchHead(ctx, owner, repo, branch)
	switch {
	case github.IsNotFound(err):
		return landing{}, "Branch " + branch + " is not on GitHub yet — push it and call report_outcome again."
	case err != nil:
		return landing{}, "Could not read branch " + branch + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	ahead, behind, err := gh.Divergence(ctx, owner, repo, pr.HeadSHA, sha)
	switch {
	case err != nil:
		return landing{}, "Could not compare " + branch + " with the pull request on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	case ahead == 0:
		return landing{}, "Branch " + branch + " has no commits beyond the pull request head " + shortSHA(pr.HeadSHA) + "."
	case behind > 0:
		return landing{}, "Branch " + branch + " does not contain the pull request head " + shortSHA(pr.HeadSHA) + ": start from origin/" + pr.HeadRef + ", reapply your commits and push again."
	}
	if err := gh.FastForwardBranch(ctx, owner, repo, pr.HeadRef, sha); err != nil {
		if github.IsRefused(err) {
			return landing{}, "A branch rule of the repository refuses updates to " + pr.HeadRef + " by arbetern's token, which your pushes use too. Report cannot_fix and say so; an admin has to let the token's account update the project's branches, such as " + pr.HeadRef + "."
		}
		return landing{}, "Could not move " + pr.HeadRef + " onto " + branch + " (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	if other, err := gh.FindOpenPullRequestByHead(ctx, owner, repo, branch); err == nil && other == nil {
		if err := gh.DeleteBranch(ctx, owner, repo, branch); err != nil {
			logger.Warn("a merged-in branch could not be deleted", logs.RepoAttr(owner, repo), logs.BranchAttr(branch), logs.ErrAttr(err))
		}
	}
	return landing{head: sha, moved: true}, ""
}

func (r *Registry) postReplies(ctx context.Context, p *Project, taskID, owner, repo string, number int, replies []plannedReply) (int, []int64) {
	posted := 0
	var botThreads []int64
	for _, rp := range replies {
		body := r.signComment(ctx, p, taskID, owner, repo, cleanPRText(rp.body, maxReplyChars))
		inline := strings.HasPrefix(rp.item.ID, github.DiscussionInline+":") && rp.item.Thread != 0
		var err error
		if inline {
			_, err = r.gh.ReplyToReviewComment(ctx, owner, repo, number, rp.item.Thread, body)
		} else {
			_, err = r.gh.CommentOnPullRequest(ctx, owner, repo, number, quotedReply(rp.item, body))
		}
		if err != nil {
			logger.Warn("a reply could not be posted", logs.RepoAttr(owner, repo), logs.PullRequestAttr(number), logs.CommentAttr(fmt.Sprint(rp.item.ID)), logs.ErrAttr(err))
			continue
		}
		posted++
		if inline && rp.item.Bot && rp.item.ID == feedbackID(github.DiscussionInline, rp.item.Thread) {
			botThreads = append(botThreads, rp.item.Thread)
		}
	}
	return posted, botThreads
}

func quotedReply(f Feedback, body string) string {
	quote := oneLine(cleanPRText(f.Body, 600), 200)
	who := "@" + f.Author
	if f.Bot {
		who = cleanPRText(f.Author, 100)
	}
	if f.URL != "" {
		return fmt.Sprintf("> %s [wrote](%s): %s\n\n%s", who, f.URL, quote, body)
	}
	return fmt.Sprintf("> %s wrote: %s\n\n%s", who, quote, body)
}

func (r *Registry) rerunChecks(ctx context.Context, at pullAt, rd *Round) bool {
	if rv := at.c.Review; rv != nil && rv.RerunHead == rd.HeadBefore {
		return false
	}
	runs := map[int64]bool{}
	for _, c := range rd.Checks {
		o, r, id, err := github.ParseWorkflowRunURL(c.URL)
		if err == nil && strings.EqualFold(o, at.owner) && strings.EqualFold(r, at.repo) {
			runs[id] = true
		}
	}
	rerun := false
	for id := range runs {
		if err := r.gh.RerunFailedJobs(ctx, at.owner, at.repo, id); err != nil {
			logger.Warn("the failed jobs of a run could not be re-run", logs.RepoAttr("", at.name()), logs.WorkflowRunAttr(id), logs.ErrAttr(err))
			continue
		}
		rerun = true
	}
	return rerun
}

func (r *Registry) recheck(ctx context.Context, owner, repo, head, check string) bool {
	checks, err := r.gh.ChecksForRef(ctx, owner, repo, head)
	if err != nil {
		logger.Warn("the checks of a commit could not be read", logs.RepoAttr(owner, repo), headAttr(shortSHA(head)), logs.ErrAttr(err))
		return false
	}
	for _, c := range checks {
		if !strings.EqualFold(c.Name, check) || c.Status != github.CheckCompleted || c.Conclusion == "skipped" {
			continue
		}
		runOwner, runRepo, id, err := github.ParseWorkflowRunURL(c.URL)
		if err != nil || !strings.EqualFold(runOwner, owner) || !strings.EqualFold(runRepo, repo) {
			continue
		}
		if err := r.gh.RerunWorkflow(ctx, owner, repo, id); err != nil {
			logger.Warn("a run could not be re-run for a new description", logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(id), logs.ErrAttr(err))
			return false
		}
		return true
	}
	return false
}

func roundComment(p *Project, rd *Round, o Outcome, owner, repo, head string, posted int, rerun bool, extra []string) string {
	label := map[OutcomeStatus]string{
		OutcomeFixed:     "pushed a fix",
		OutcomeAnswered:  "answered without changing code",
		OutcomeCannotFix: "needs a person",
	}[o.Status]
	blocked := roundBlocks(rd, o)
	if blocked {
		label = "blocked by failing checks"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**Follow-up round %d: %s.**\n\n", rd.N, label)
	b.WriteString(cleanPRText(o.Summary, 4000))
	if t := cleanPRText(o.Testing, 2000); t != "" {
		b.WriteString("\n\n**Testing**\n\n" + t)
	}
	var facts []string
	if head != "" && rd.HeadBefore != "" && head != rd.HeadBefore {
		facts = append(facts, fmt.Sprintf("Changes: https://github.com/%s/%s/compare/%s...%s", owner, repo, rd.HeadBefore, head))
	}
	if len(rd.Items) > 0 {
		facts = append(facts, fmt.Sprintf("Answered %d of %d review comments in their threads.", posted, len(rd.Items)))
	}
	if rerun {
		facts = append(facts, "Re-ran the failed jobs on `"+shortSHA(head)+"`.")
	}
	facts = append(facts, extra...)
	if blocked {
		resume := "arbetern merges the base branch in as it moves and resumes once these checks pass."
		if p.Review.effective().MergeMethod == github.MergeRebase {
			resume = "arbetern resumes once these checks pass."
		}
		facts = append(facts, resume+" A comment here starts a round sooner.")
	}
	if q := cleanPRText(o.Question, maxQuestionChars); q != "" {
		facts = append(facts, "**Decision needed:** "+q+" Reply in this pull request and a follow-up round applies the answer.")
	}
	if len(facts) > 0 {
		b.WriteString("\n\n- " + strings.Join(facts, "\n- "))
	}
	return b.String()
}
