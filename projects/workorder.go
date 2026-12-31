package projects

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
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

const sessionWrapUp = 10 * time.Minute

type workOrder struct {
	id      string
	project *Project
	ledger  *Ledger
	task    *Task
	roundN  int

	withholds bool
}

func (s *workOrder) round() *Round {
	if s.roundN == 0 {
		return nil
	}
	return s.task.roundRecord(s.roundN)
}

// name is the repository's on GitHub, which the ledger leaves out in a single-repository project.
func (s *workOrder) changeIn(name string) *Change {
	for _, c := range s.task.changes() {
		if strings.EqualFold(s.project.repoFor(c).Name, name) {
			return c
		}
	}
	return nil
}

func (s *workOrder) learningKey() string {
	if s.roundN > 0 {
		return s.task.ID + "#" + strconv.Itoa(s.roundN)
	}
	return s.task.ID
}

func (s *workOrder) live() bool {
	finished, running := sessionFinished(s.task, s.roundN)
	return running || time.Since(parseTime(finished)) < sessionWrapUp
}

// apply keeps s current, so later calls in the same MCP batch see the transition.
func (r *Registry) apply(ctx context.Context, s *workOrder, fn func(*Ledger) bool) (bool, error) {
	led, changed, err := r.mergeLedger(ctx, s.project.ID, s.ledger, fn)
	if err != nil {
		return false, err
	}
	s.ledger = led
	if t := led.task(s.task.ID); t != nil {
		s.task = t
	}
	return changed, nil
}

func (r *Registry) getTask(ctx context.Context, s *workOrder, raw json.RawMessage) (string, bool, error) {
	if err := decodeStrict(raw, &struct{}{}); err != nil {
		return "get_task takes no arguments.", true, nil
	}
	mem, err := r.readMemory(ctx, s.project.ID)
	if err != nil {
		return "", false, fmt.Errorf("reading project memory: %w", err)
	}
	skills := r.skillsFor(s.project.Skills)
	if s.roundN > 0 {
		if s.round() == nil {
			return "This follow-up round is no longer in the ledger.", true, nil
		}
		t := r.recalled(ctx, s)
		return renderRoundBrief(s.project, t, t.round(s.roundN), r.descriptions(ctx, s), mem.Notes, skills), false, nil
	}
	recent := s.ledger.recentOutcomes(s.task.ID, recentOutcomeCount)
	inflight := s.ledger.inFlight(s.task.ID)
	var repos []github.OrgRepository
	if s.project.repoLimit(s.task) > 1 || s.project.Repo.org() && s.project.repoFor(&s.task.Change).Name == "" {
		// Without the list the work order still names the patterns, and the session's git scope and report_outcome check the choice.
		if repos, err = r.scopeRepos(ctx, s.project.Repo); err != nil {
			taskLogger(s.project.ID, s.task.ID).Warn("the repositories of the work order could not be listed", logs.ErrAttr(err))
		}
	}
	return renderBrief(s.project, s.task, mem.Notes, recent, inflight, skills, repos), false, nil
}

type replyArg struct {
	ID   string `json:"id"`
	Body string `json:"body"`
}

type moreArg struct {
	Repository string `json:"repository"`
	Title      string `json:"title"`
	Summary    string `json:"summary"`
	Testing    string `json:"testing"`
	Branch     string `json:"branch"`
}

type reportArgs struct {
	Status      string     `json:"status"`
	Summary     string     `json:"summary"`
	Title       string     `json:"title"`
	Branch      string     `json:"branch"`
	Testing     string     `json:"testing"`
	Question    string     `json:"question"`
	Headline    string     `json:"headline"`
	Ticket      *ticketArg `json:"ticket"`
	Replies     []replyArg `json:"replies"`
	RerunChecks bool       `json:"rerun_checks"`
	Description string     `json:"description"`
	Repository  string     `json:"repository"`
	More        []moreArg  `json:"more"`

	QuestionResolved bool `json:"question_resolved"`
}

func summaryLimit(p *Project) int {
	if p.Conventions.Description == descriptionSession {
		return maxSessionSummary
	}
	return 4000
}

func (a reportArgs) common(now time.Time, maxSummary int) (o Outcome, problem string) {
	o = Outcome{
		Status:     OutcomeStatus(strings.TrimSpace(a.Status)),
		Summary:    strings.TrimSpace(stripControl(a.Summary)),
		Testing:    strings.TrimSpace(stripControl(a.Testing)),
		Title:      oneLine(a.Title, 4*120),
		Question:   strings.TrimSpace(stripControl(a.Question)),
		Headline:   oneLine(stripControl(a.Headline), 4*maxHeadlineChars),
		ReportedAt: stamp(now),
	}
	for _, c := range []error{
		checkText("summary", o.Summary, 1, maxSummary),
		checkText("testing", o.Testing, 0, 2000),
		checkText("title", o.Title, 0, 120),
		checkText("question", o.Question, 0, maxQuestionChars),
		checkText("headline", o.Headline, 0, maxHeadlineChars),
	} {
		if c != nil {
			return o, c.Error() + "."
		}
	}
	return o, ""
}

func checkPushBranch(branch, base string) (string, string) {
	branch = strings.TrimSpace(branch)
	switch {
	case branch == "":
		return "", "branch is required when status is fixed: push your work and pass the branch name."
	case !validBranchName(branch):
		return "", fmt.Sprintf("branch %q is not a valid branch name.", oneLine(branch, 200))
	case branch == base:
		return "", "branch must not be the base branch."
	}
	return branch, ""
}

func (a reportArgs) outcome(p *Project, base string, now time.Time) (o Outcome, problem string) {
	o, problem = a.common(now, summaryLimit(p))
	switch {
	case problem != "":
		return o, problem
	case len(a.Replies) > 0 || a.RerunChecks || strings.TrimSpace(a.Description) != "" || a.QuestionResolved:
		return o, "replies, rerun_checks, question_resolved and description belong to follow-up rounds only."
	}
	if !slices.Contains(taskOutcomes, o.Status) {
		return o, "status must be one of " + orList(taskOutcomes) + "."
	}
	if o.Status != OutcomeFixed {
		switch {
		case o.Question != "":
			return o, "question goes with status fixed: push your best option and ask about the alternatives."
		case len(a.More) > 0:
			return o, "more goes with status fixed: it lists the further repositories you pushed a fix to."
		}
		return o, ""
	}
	if o.Title == "" {
		return o, "title is required when status is fixed."
	}
	if problem := titleProblem(p, o.Title); problem != "" {
		return o, problem
	}
	o.Branch, problem = checkPushBranch(a.Branch, base)
	return o, problem
}

func titleProblem(p *Project, title string) string {
	if pattern := p.Conventions.TitlePattern; pattern != "" && !regexp.MustCompile(pattern).MatchString(title) {
		return "title " + strconvQuote(title) + " does not follow the repository's convention: it must match " + pattern + "."
	}
	return ""
}

// Read again from the store while the task shows no repository: another replica may have taken the push that bound one.
func (r *Registry) boundRepos(ctx context.Context, s *workOrder) []Repo {
	t := s.task
	if t.Repo == "" && s.project.Repo.org() {
		led, err := r.readLedger(ctx, s.project.ID)
		if err != nil {
			return nil
		}
		if t = led.task(s.task.ID); t == nil {
			return nil
		}
	}
	var out []Repo
	for _, c := range t.changes() {
		if c.Repo != "" {
			out = append(out, Repo{Owner: s.project.Repo.Owner, Name: c.Repo, BaseBranch: c.BaseBranch})
		}
	}
	return out
}

func repoNames(repos []Repo) string {
	names := make([]string, len(repos))
	for i, r := range repos {
		names[i] = r.Owner + "/" + r.Name
	}
	return andList(names)
}

func andList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func (r *Registry) reportRepo(ctx context.Context, s *workOrder, named string, bound []Repo) (Repo, string) {
	p := s.project
	named = strings.TrimSpace(named)
	if owner, name, ok := strings.Cut(named, "/"); ok {
		if !strings.EqualFold(owner, p.Repo.Owner) {
			return Repo{}, "repository " + strconvQuote(named) + " is not a repository of " + p.Repo.Owner + "."
		}
		named = name
	}
	// A task its pushes bound keeps those repositories even if the patterns changed since, so a report of one needs no name.
	for _, b := range bound {
		if strings.EqualFold(named, b.Name) || named == "" && len(bound) == 1 {
			return b, ""
		}
	}
	switch {
	case len(bound) > 0 && named == "":
		return Repo{}, "repository is required: this work order pushed to " + repoNames(bound) + ". Name the one that holds the main change, and list each other one under more."
	case len(bound) > 0 && p.repoLimit(s.task) == 1:
		return Repo{}, "This work order pushed to " + repoNames(bound) + "; report that repository."
	case len(bound) > 0:
		return Repo{}, "This work order pushed to " + repoNames(bound) + ", and not to " + p.Repo.Owner + "/" + oneLine(named, 140) + ": push your branch there first, or leave that repository out."
	case !p.Repo.org():
		if named != "" && !strings.EqualFold(named, p.Repo.Name) {
			return Repo{}, "This project changes only " + p.Repo.String() + "; leave repository out."
		}
		return p.Repo, ""
	case named == "":
		return Repo{}, "repository is required with status fixed: name the repository of " + p.Repo.Owner + " your branch is in."
	}
	found, ok, err := r.scopeRepo(ctx, p.Repo, named)
	switch {
	case err != nil:
		return Repo{}, "Could not list the repositories this project may change (" + githubProblem(err) + "); call report_outcome again in a minute."
	case !ok:
		return Repo{}, "repository " + strconvQuote(named) + " is not one of the repositories this project may change; your work order lists them."
	}
	return Repo{Owner: p.Repo.Owner, Name: found.Name, BaseBranch: found.DefaultBranch}, ""
}

func strconvQuote(s string) string { return strconv.Quote(oneLine(s, 200)) }

func reported(t *Task) (string, bool) {
	switch pulls := t.pulls(); {
	case len(pulls) == 1:
		return "Opened pull request " + pulls[0].PR.URL + ". You can stop now.", true
	case len(pulls) > 1:
		urls := make([]string, len(pulls))
		for i, c := range pulls {
			urls[i] = c.PR.URL
		}
		return "Opened pull requests " + andList(urls) + ". You can stop now.", true
	case t.Outcome != nil:
		return "An outcome (" + string(t.Outcome.Status) + ") was already recorded for this work order. You can stop now.", true
	}
	return "", false
}

type changePlan struct {
	repo    Repo
	outcome Outcome
	several bool // the report has more than one repository, so its problems name theirs
}

func (pl changePlan) problem(text string) string {
	if !pl.several || text == "" {
		return text
	}
	return pl.repo.Owner + "/" + pl.repo.Name + ": " + text
}

func (r *Registry) planMore(ctx context.Context, s *workOrder, own changePlan, more []moreArg, bound []Repo) ([]changePlan, string) {
	p := s.project
	limit := p.repoLimit(s.task)
	switch {
	case len(more) == 0:
		return []changePlan{own}, r.unreported(ctx, s, []changePlan{own}, bound)
	case limit == 1:
		return nil, "This work order changes one repository, " + own.repo.Owner + "/" + own.repo.Name + "; leave more out."
	case 1+len(more) > limit:
		return nil, fmt.Sprintf("more lists %d repositories, and one work order changes at most %d with its own; put the rest into a question or the summary.", len(more), limit)
	}
	own.several = true
	plans := []changePlan{own}
	for _, m := range more {
		if strings.TrimSpace(m.Repository) == "" {
			return nil, "Every entry of more needs its repository."
		}
		repo, problem := r.reportRepo(ctx, s, m.Repository, bound)
		if problem != "" {
			return nil, problem
		}
		plan := changePlan{repo: repo, several: true}
		if slices.ContainsFunc(plans, func(other changePlan) bool { return strings.EqualFold(other.repo.Name, repo.Name) }) {
			return nil, plan.problem("it is reported twice; one repository gets one pull request.")
		}
		o := Outcome{
			Status:     OutcomeFixed,
			Summary:    strings.TrimSpace(stripControl(m.Summary)),
			Testing:    strings.TrimSpace(stripControl(m.Testing)),
			Title:      oneLine(m.Title, 4*120),
			Question:   own.outcome.Question,
			ReportedAt: own.outcome.ReportedAt,
		}
		for _, c := range []error{
			checkText("summary", o.Summary, 1, summaryLimit(p)),
			checkText("testing", o.Testing, 0, 2000),
			checkText("title", o.Title, 1, 120),
		} {
			if c != nil {
				return nil, plan.problem(c.Error() + ".")
			}
		}
		if problem = titleProblem(p, o.Title); problem == "" {
			o.Branch, problem = checkPushBranch(cmp.Or(m.Branch, own.outcome.Branch), repo.BaseBranch)
		}
		if problem == "" {
			if err := s.pushAllowed(repo.Name, o.Branch); err != nil {
				problem = "Report the branch your work order named: " + err.Error() + "."
			}
		}
		if problem == "" {
			problem = r.placeholderProblem(ctx, p, repo, "summary", o.Summary)
		}
		if problem != "" {
			return nil, plan.problem(problem)
		}
		plan.outcome = o
		plans = append(plans, plan)
	}
	return plans, r.unreported(ctx, s, plans, bound)
}

// Every pull request from a work order's branch is on its task, so one in a repository the report leaves out refuses the report.
func (r *Registry) unreported(ctx context.Context, s *workOrder, plans []changePlan, bound []Repo) string {
	if r.gh == nil {
		return ""
	}
	for _, b := range bound {
		if slices.ContainsFunc(plans, func(pl changePlan) bool { return strings.EqualFold(pl.repo.Name, b.Name) }) {
			continue
		}
		found, err := r.gh.FindOpenPullRequestByHead(ctx, b.Owner, b.Name, s.branchIn(b.Name))
		switch {
		case err != nil:
			return "Could not look for open pull requests in " + b.Owner + "/" + b.Name + " (" + githubProblem(err) + "); call report_outcome again in a minute."
		case found != nil:
			return b.Owner + "/" + b.Name + " has an open pull request from your branch (" + found.URL + "), and the report leaves that repository out. List it under more with its own title and summary, so that arbetern follows it with the rest."
		}
	}
	return ""
}

func (r *Registry) reportOutcome(ctx context.Context, s *workOrder, raw json.RawMessage) (string, bool, error) {
	var a reportArgs
	if err := decodeStrict(raw, &a); err != nil {
		return "Invalid arguments: " + oneLine(err.Error(), 200), true, nil
	}
	if s.roundN > 0 {
		return r.reportRound(ctx, s, a)
	}
	if reply, done := reported(s.task); done {
		return reply, false, nil
	}
	now := time.Now().UTC()
	fixed := OutcomeStatus(strings.TrimSpace(a.Status)) == OutcomeFixed
	repo := s.project.repoFor(&s.task.Change)
	var bound []Repo
	if fixed {
		var problem string
		bound = r.boundRepos(ctx, s)
		if repo, problem = r.reportRepo(ctx, s, a.Repository, bound); problem != "" {
			return problem, true, nil
		}
	}
	o, problem := a.outcome(s.project, repo.BaseBranch, now)
	var plans []changePlan
	var ticket *TicketRequest
	if problem == "" && fixed {
		if err := s.pushAllowed(repo.Name, o.Branch); err != nil {
			problem = "Report the branch your work order named: " + err.Error() + "."
		}
		if problem == "" {
			problem = r.placeholderProblem(ctx, s.project, repo, "summary", o.Summary)
		}
		if problem == "" {
			plans, problem = r.planMore(ctx, s, changePlan{repo: repo, outcome: o}, a.More, bound)
		}
		if tc := s.project.Conventions.Ticket; problem == "" && tc != nil {
			var summary, description string
			var fields map[string]any
			if summary, description, fields, problem = a.Ticket.check(tc); problem == "" {
				ticket = &TicketRequest{Project: tc.Project, IssueType: tc.IssueType, Summary: summary, Description: description,
					AssigneeID: tc.AssigneeID, Labels: tc.Labels, Fields: ticketFields(tc, taskSites(s.project, s.task.Group), fields),
					SessionFields: slices.Sorted(maps.Keys(fields)), ActiveSprint: tc.ActiveSprint}
			}
		}
	}
	if problem != "" {
		return problem, true, nil
	}
	switch {
	case isTerminal(s.task.Status):
		return "This work order is already finished (" + string(s.task.Status) + ").", true, nil
	case s.task.Status != StatusRunning:
		return "This work order is not running.", true, nil
	case fixed:
		return r.openPullRequests(ctx, s, plans, ticket, now)
	}
	taskID, limits, kept := s.task.ID, s.project.Limits.effective(), s.kept(o)
	changed, err := r.apply(ctx, s, func(l *Ledger) bool { return l.reportNoFix(taskID, kept, limits, now) })
	if err != nil {
		return "", false, err
	}
	if !changed {
		if reply, done := reported(s.task); done {
			return reply, false, nil
		}
		return "A pull request is being opened for this work order; call report_outcome again in a minute.", true, nil
	}
	taskLogger(s.project.ID, taskID).Info("task reported", logs.OutcomeAttr(string(o.Status)))
	r.refreshStats(s.project.ID, s.ledger)
	r.notify(s.project, s.task, noteNoFix(s.task.withOutcome(o), o))
	if key := s.task.Ticket; key != "" && r.deps.Tickets != nil {
		note := r.mark(s.project, taskID).SignMarkdown(defuseMentions("No pull request was opened for this issue. The session reported " + strings.ReplaceAll(string(o.Status), "_", " ") + ": " + oneLine(o.Summary, 2000)))
		projectID := s.project.ID
		safego.Go("projects: ticket note "+taskID, func() {
			cctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
			defer cancel()
			if err := r.deps.Tickets.CommentTicket(cctx, key, note); err != nil {
				taskLogger(projectID, taskID).Warn("the outcome was not commented on the ticket", logs.TicketAttr(key), logs.ErrAttr(err))
			}
		})
	}
	return "Recorded. You can stop now.", false, nil
}

type openedPull struct {
	plan          changePlan
	url           string
	number        int
	branch        string
	sessionBranch string
	body          string
	created       bool // by this report, not found open already
	problem       string
}

func (r *Registry) openPullRequests(ctx context.Context, s *workOrder, plans []changePlan, ticket *TicketRequest, now time.Time) (string, bool, error) {
	p, taskID := s.project, s.task.ID
	guard := now.Format(time.RFC3339Nano)
	if _, err := r.apply(ctx, s, func(l *Ledger) bool { return l.beginOpening(taskID, guard, now) }); err != nil {
		return "", false, err
	}
	if reply, done := reported(s.task); done {
		return reply, false, nil
	}
	switch {
	case s.task.Opening == guard:
	case s.task.OpenAttempts >= maxOpenAttempts && !openingFresh(s.task, now):
		return fmt.Sprintf("report_outcome with status fixed already failed %d times for this work order; report cannot_fix with what you found instead.", maxOpenAttempts), true, nil
	default:
		return "A pull request is already being opened for this work order; call report_outcome again in a minute if it does not appear.", true, nil
	}
	pulls, problem := r.pullRequestsFor(ctx, s, plans, ticket)
	if problem != "" {
		if r.withdraw(ctx, s, guard, pulls) {
			problem += " The pull requests this report had opened in the other repositories are closed again; the next report opens them anew."
		}
		return problem, true, nil
	}
	opened := time.Now().UTC()
	changes := make([]Change, len(pulls))
	for i, pull := range pulls {
		pr := PR{Number: pull.number, URL: pull.url, Title: prTitle(p, s.task, pull.plan.outcome.Title), State: prStateOpen, CreatedAt: stamp(opened), BodySHA: bodySHA(pull.body)}
		changes[i] = Change{Branch: pull.branch, PR: &pr}
		if p.Repo.org() {
			changes[i].Repo, changes[i].BaseBranch = pull.plan.repo.Name, pull.plan.repo.BaseBranch
		}
	}
	o := plans[0].outcome
	o.Branch = pulls[0].branch
	follow, draft := p.Review.FollowUp, opensDraft(p, o)
	kept := s.kept(o)
	changed, err := r.apply(ctx, s, func(l *Ledger) bool { return l.openPR(taskID, kept, changes, follow, draft, opened) })
	if err != nil {
		r.releaseOpening(s, guard)
		taskLogger(p.ID, taskID).Error("the opened pull requests were not recorded", logs.URLAttr(pulledURLs(pulls)), logs.ErrAttr(err))
		return "Opened " + pulledURLs(pulls) + " but could not record it; call report_outcome again with the same arguments.", true, nil
	}
	if !changed {
		if reply, done := reported(s.task); done {
			return reply, false, nil
		}
		return "The work order changed while the pull request was being opened (it is now " + string(s.task.Status) + ").", true, nil
	}
	taskLogger(p.ID, taskID).Info("pull requests opened", logs.URLAttr(pulledURLs(pulls)))
	r.refreshStats(p.ID, s.ledger)
	r.notifyNeed(p, s.task, o, noteOpened(s.task.withOutcome(o), o))
	key, labels := s.task.Ticket, slices.Clone(p.Conventions.Labels)
	safego.Go("projects: after opening "+taskID, func() { r.afterOpening(p, taskID, key, pulls, labels) })
	reply, _ := reported(s.task)
	return reply, false, nil
}

func pulledURLs(pulls []openedPull) string {
	urls := make([]string, len(pulls))
	for i, pull := range pulls {
		urls[i] = pull.url
	}
	noun := "pull request "
	if len(urls) > 1 {
		noun = "pull requests "
	}
	return noun + andList(urls)
}

func (r *Registry) afterOpening(p *Project, taskID, ticket string, pulls []openedPull, labels []string) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	if ticket != "" && r.deps.Tickets != nil {
		if err := r.deps.Tickets.CommentTicket(ctx, ticket, r.mark(p, taskID).SignMarkdown(ticketLinks(pulls))); err != nil {
			taskLogger(p.ID, taskID).Warn("the pull requests were not linked from the ticket", logs.URLAttr(pulledURLs(pulls)), logs.TicketAttr(ticket), logs.ErrAttr(err))
		}
	}
	if r.gh == nil {
		return
	}
	safego.Each("projects: after opening "+taskID, len(pulls), prReadsAtOnce, func(i int) {
		pull := pulls[i]
		repo := pull.plan.repo
		if len(labels) > 0 {
			r.labelPullRequest(ctx, p.ID, taskID, repo, pull.url, pull.number, labels)
		}
		if note := siblingNote(pulls, i); note != "" {
			if err := r.comment(ctx, p, taskID, repo.Owner, repo.Name, pull.number, note); err != nil {
				taskLogger(p.ID, taskID).Warn("the other pull requests were not named on a pull request", logs.URLAttr(pull.url), logs.ErrAttr(err))
			}
		}
		if pull.sessionBranch == pull.branch {
			return
		}
		if other, err := r.gh.FindOpenPullRequestByHead(ctx, repo.Owner, repo.Name, pull.sessionBranch); err == nil && other == nil {
			if err := r.gh.DeleteBranch(ctx, repo.Owner, repo.Name, pull.sessionBranch); err != nil {
				taskLogger(p.ID, taskID).Warn("the session branch could not be deleted", logs.BranchAttr(pull.sessionBranch), logs.ErrAttr(err))
			}
		}
	})
}

func ticketLinks(pulls []openedPull) string {
	if len(pulls) == 1 {
		return "Pull request: " + pulls[0].url
	}
	lines := make([]string, len(pulls))
	for i, pull := range pulls {
		lines[i] = "- " + pull.url
	}
	return "Pull requests, one per repository of the change:\n" + strings.Join(lines, "\n")
}

func siblingNote(pulls []openedPull, i int) string {
	if len(pulls) < 2 {
		return ""
	}
	var others []string
	for j, pull := range pulls {
		if j != i {
			others = append(others, fmt.Sprintf("- %s/%s#%d", pull.plan.repo.Owner, pull.plan.repo.Name, pull.number))
		}
	}
	return fmt.Sprintf("**One change across %d repositories.** The same work order opened these as well, and they belong together:\n\n%s", len(pulls), strings.Join(others, "\n"))
}

func (r *Registry) labelPullRequest(ctx context.Context, projectID, taskID string, repo Repo, url string, number int, labels []string) {
	have, err := r.gh.RepoLabels(ctx, repo.Owner, repo.Name)
	if err != nil {
		taskLogger(projectID, taskID).Warn("the pull request could not be labelled", logs.URLAttr(url), logs.ErrAttr(err))
		return
	}
	found, missing := github.MatchLabels(have, labels)
	if len(missing) > 0 {
		taskLogger(projectID, taskID).Warn("the pull request was opened without the labels its repository does not have", logs.URLAttr(url), logs.RepoAttr(repo.Owner, repo.Name), logs.LabelsAttr(missing))
	}
	if err := r.gh.AddLabels(ctx, repo.Owner, repo.Name, number, found); err != nil {
		taskLogger(projectID, taskID).Warn("the pull request could not be labelled", logs.URLAttr(url), logs.ErrAttr(err))
	}
}

func opensDraft(p *Project, o Outcome) bool { return p.Review.Draft || o.Question != "" }

func (r *Registry) releaseOpening(s *workOrder, guard string) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	taskID := s.task.ID
	if _, err := r.apply(ctx, s, func(l *Ledger) bool { return l.clearOpening(taskID, guard) }); err != nil {
		taskLogger(s.project.ID, taskID).Warn("the pull request guard could not be cleared", logs.ErrAttr(err))
	}
}

func githubProblem(err error) string {
	return oneLine(redact.Text(err.Error()), 300)
}

// The ticket is filed once, after every branch is checked and before any pull request opens; one already open on a branch is taken as it is.
func (r *Registry) pullRequestsFor(ctx context.Context, s *workOrder, plans []changePlan, ticket *TicketRequest) ([]openedPull, string) {
	if r.gh == nil {
		return nil, "GitHub is not configured in this deployment, so no pull request can be opened."
	}
	const interrupted = "arbetern failed while it prepared this pull request; call report_outcome again in a minute."
	problems := make([]string, len(plans))
	safego.Each("projects: check a pushed branch", len(plans), prReadsAtOnce, func(i int) {
		problems[i] = plans[i].problem(interrupted)
		problems[i] = plans[i].problem(r.unpushedProblem(ctx, plans[i]))
	})
	if i := slices.IndexFunc(problems, func(problem string) bool { return problem != "" }); i >= 0 {
		return nil, problems[i]
	}
	if ticket != nil {
		if problem := r.fileTaskTicket(ctx, s, *ticket); problem != "" {
			return nil, problem
		}
	}
	pulls := make([]openedPull, len(plans))
	safego.Each("projects: open a pull request", len(plans), prReadsAtOnce, func(i int) {
		pulls[i] = openedPull{plan: plans[i], problem: plans[i].problem(interrupted)}
		pulls[i] = r.pullRequestFor(ctx, s, plans[i])
	})
	if i := slices.IndexFunc(pulls, func(pull openedPull) bool { return pull.problem != "" }); i >= 0 {
		return pulls, pulls[i].problem
	}
	return pulls, ""
}

// A failed report closes the pull requests it created, and only under a guard taken anew: a retry that took over a stale guard may have recorded them.
func (r *Registry) withdraw(ctx context.Context, s *workOrder, guard string, pulls []openedPull) bool {
	opened := slices.DeleteFunc(slices.Clone(pulls), func(pull openedPull) bool { return !pull.created || pull.number == 0 })
	if len(opened) == 0 {
		r.releaseOpening(s, guard)
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	p, taskID := s.project, s.task.ID
	fresh := time.Now().UTC().Format(time.RFC3339Nano)
	switch held, err := r.apply(ctx, s, func(l *Ledger) bool { return l.renewOpening(taskID, guard, fresh) }); {
	case err != nil:
		taskLogger(p.ID, taskID).Error("pull requests left open after a failed report: the guard could not be taken", logs.URLAttr(pulledURLs(opened)), logs.ErrAttr(err))
		return false
	case !held:
		taskLogger(p.ID, taskID).Info("pull requests left open after a failed report: another report took over", logs.URLAttr(pulledURLs(opened)))
		return false
	}
	closed := make([]bool, len(opened))
	safego.Each("projects: withdraw a pull request", len(opened), prReadsAtOnce, func(i int) {
		pull, repo := opened[i], opened[i].plan.repo
		if err := r.gh.ClosePullRequest(ctx, repo.Owner, repo.Name, pull.number); err != nil {
			taskLogger(p.ID, taskID).Warn("a pull request could not be closed after another repository's failed to open", logs.URLAttr(pull.url), logs.ErrAttr(err))
			return
		}
		closed[i] = true
		note := "Closed again: this is one part of a change across repositories, and its pull request in another repository could not be opened. The work order's next report opens this one anew."
		if err := r.comment(ctx, p, taskID, repo.Owner, repo.Name, pull.number, note); err != nil {
			taskLogger(p.ID, taskID).Warn("why a pull request was closed could not be said on it", logs.URLAttr(pull.url), logs.ErrAttr(err))
		}
	})
	r.releaseOpening(s, fresh)
	return slices.Contains(closed, true)
}

func (r *Registry) unpushedProblem(ctx context.Context, plan changePlan) string {
	owner, repo, base, branch := plan.repo.Owner, plan.repo.Name, plan.repo.BaseBranch, plan.outcome.Branch
	exists, err := r.gh.BranchExists(ctx, owner, repo, branch)
	if err != nil {
		return "Could not check branch " + branch + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	if !exists {
		return "Branch " + branch + " is not on GitHub yet — push it and call report_outcome again."
	}
	ahead, err := r.gh.CommitsAhead(ctx, owner, repo, base, branch)
	if err != nil {
		return "Could not compare " + branch + " with " + base + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	if ahead == 0 {
		return "Branch " + branch + " has no commits ahead of base " + base + " — commit and push your change, then call report_outcome again."
	}
	return ""
}

func (r *Registry) pullRequestFor(ctx context.Context, s *workOrder, plan changePlan) openedPull {
	gh, p, o := r.gh, s.project, plan.outcome
	owner, repo, base := plan.repo.Owner, plan.repo.Name, plan.repo.BaseBranch
	out := openedPull{plan: plan, sessionBranch: o.Branch, branch: prBranch(p, s.task, o)}
	fail := func(problem string) openedPull {
		out.problem = plan.problem(problem)
		return out
	}
	if out.branch != o.Branch {
		if problem := r.placeBranch(ctx, plan.repo, o.Branch, out.branch); problem != "" {
			return fail(problem)
		}
	}
	existing, err := gh.FindOpenPullRequestByHead(ctx, owner, repo, out.branch)
	if err != nil {
		return fail("Could not look for an open pull request on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute.")
	}
	if existing != nil && existing.URL != "" {
		out.url, out.body = existing.URL, existing.Body
	} else {
		create := gh.CreatePullRequest
		if opensDraft(p, o) {
			create = gh.CreateDraftPullRequest
		}
		out.body = prBody(p, s.task, o, r.repoMark(ctx, p, s.task.ID, owner, repo))
		if out.url, err = create(ctx, owner, repo, base, out.branch, prTitle(p, s.task, o.Title), out.body); err != nil {
			return fail("GitHub did not open the pull request (" + githubProblem(err) + "); call report_outcome again in a minute, and report cannot_fix if it keeps failing.")
		}
		out.created = true
	}
	if _, _, out.number, err = github.ParsePRURL(out.url); err != nil {
		taskLogger(p.ID, s.task.ID).Error("GitHub returned an unexpected pull request URL", logs.ErrAttr(err))
		return fail("GitHub answered with a pull request address arbetern cannot read; call report_outcome again in a minute.")
	}
	return out
}

func (r *Registry) fileTaskTicket(ctx context.Context, s *workOrder, req TicketRequest) string {
	if s.task.Ticket != "" {
		return ""
	}
	if r.deps.Tickets == nil {
		return "This deployment has no Jira connection, so the ticket this project files with every pull request cannot be created. Report cannot_fix and say so."
	}
	if req.Description == "" {
		req.Description = req.Summary
	}
	req.Summary, req.Description = defuseMentions(req.Summary), r.mark(s.project, s.task.ID).SignMarkdown(defuseMentions(req.Description))+" | task "+s.task.ID
	key, url, dropped, err := fileTicket(ctx, r.deps.Tickets, req)
	var refused *refusedFieldsError
	switch {
	case errors.As(err, &refused):
		return "Jira refused ticket.fields " + strings.Join(refused.fields, ", ") + " (" + oneLine(redact.Text(refused.err.Error()), 300) + "). Correct the value, or leave the field out when you cannot find a valid one, then call report_outcome again."
	case err != nil:
		taskLogger(s.project.ID, s.task.ID).Error("the ticket could not be filed", logs.ErrAttr(err))
		return "Could not file the ticket in Jira (" + oneLine(redact.Text(err.Error()), 300) + "); call report_outcome again in a minute."
	}
	if len(dropped) > 0 {
		taskLogger(s.project.ID, s.task.ID).Warn("the ticket was filed without the fields Jira refused", logs.TicketAttr(key), logs.FieldsAttr(dropped))
	}
	taskID := s.task.ID
	// Jira may answer after the request's deadline; the key must still be recorded or a retry files a second issue.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	if _, err := r.apply(pctx, s, func(l *Ledger) bool { return l.setTicket(taskID, key, url) }); err != nil {
		taskLogger(s.project.ID, taskID).Error("the ticket was not recorded", logs.TicketAttr(key), logs.ErrAttr(err))
		return "Filed " + key + " but could not record it; call report_outcome again in a minute."
	}
	if s.task.Ticket != key {
		return "Another report filed the ticket for this work order first; call report_outcome again."
	}
	if req.ActiveSprint {
		projectID, project, tickets := s.project.ID, req.Project, r.deps.Tickets
		safego.Go("projects: sprint "+key, func() {
			ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
			defer cancel()
			if err := tickets.AddToActiveSprint(ctx, project, key); err != nil {
				taskLogger(projectID, taskID).Warn("the ticket could not be added to the active sprint", logs.TicketAttr(key), logs.ErrAttr(err))
			}
		})
	}
	return ""
}

func (r *Registry) placeBranch(ctx context.Context, target Repo, from, to string) string {
	owner, repo := target.Owner, target.Name
	if !validBranchName(to) || to == target.BaseBranch {
		return "The pull request branch the conventions name, " + strconvQuote(to) + ", is not usable; adjust the title and call report_outcome again."
	}
	sha, err := r.gh.BranchHead(ctx, owner, repo, from)
	if err != nil {
		return "Could not read branch " + from + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	current, err := r.gh.BranchHead(ctx, owner, repo, to)
	switch {
	case github.IsNotFound(err):
		if err := r.gh.CreateBranchAt(ctx, owner, repo, to, sha); err != nil {
			return "Could not create branch " + to + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
		}
	case err != nil:
		return "Could not read branch " + to + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	case current != sha:
		if err := r.gh.FastForwardBranch(ctx, owner, repo, to, sha); err != nil {
			return "Could not move " + to + " to the head of " + from + " (" + githubProblem(err) + "); call report_outcome again in a minute."
		}
	}
	return ""
}

func (r *Registry) recordLearning(ctx context.Context, s *workOrder, raw json.RawMessage) (string, bool, error) {
	var a struct {
		Note string `json:"note"`
	}
	if err := decodeStrict(raw, &a); err != nil {
		return "Invalid arguments: " + oneLine(err.Error(), 200), true, nil
	}
	if s.withholds {
		return "Not saved: this session has read a sensitive integration, and project memory is stored. Put what later sessions need in the code or the pull request.", true, nil
	}
	note := oneLine(a.Note, 4*maxNoteChars)
	if err := checkText("note", note, 1, maxNoteChars); err != nil {
		return err.Error() + ".", true, nil
	}
	note = text.Truncate(redact.Text(note), maxNoteChars)
	learnings := s.task.Learnings
	if rd := s.round(); rd != nil {
		learnings = rd.Learnings
	}
	switch {
	case isTerminal(s.task.Status):
		return "This work order is already finished (" + string(s.task.Status) + ").", true, nil
	case learnings >= maxLearnings:
		return fmt.Sprintf("You already recorded %d learnings for this work order.", maxLearnings), true, nil
	}
	id, err := store.NewID()
	if err != nil {
		return "", false, err
	}
	taskID, noteKey, roundN := s.task.ID, s.learningKey(), s.roundN
	n := Note{ID: id, Text: note, Source: noteSession, Task: noteKey, At: stamp(time.Now())}
	count := 0
	_, added, err := r.mergeMemory(ctx, s.project.ID, func(m *Memory) bool {
		count = m.count(noteSession, noteKey)
		return count < maxLearnings && m.add(n)
	})
	if err != nil {
		return "", false, err
	}
	if !added {
		if count >= maxLearnings {
			return fmt.Sprintf("You already recorded %d learnings for this work order.", maxLearnings), true, nil
		}
		return "Project memory is full of admin notes; the note was not saved.", true, nil
	}
	if _, err := r.apply(ctx, s, func(l *Ledger) bool { return l.setLearnings(taskID, roundN, count+1) }); err != nil {
		taskLogger(s.project.ID, taskID).Warn("a learning could not be counted", logs.ErrAttr(err))
	}
	return "Saved.", false, nil
}

// Each repository a work order pushes to is bound on the stored ledger, so every replica refuses the ones past its limit.
func (r *Registry) pushRepo(ctx context.Context, s *workOrder, target Repo) error {
	if !s.project.Repo.org() || s.task.change(target.Name) != nil {
		return nil
	}
	taskID, limit := s.task.ID, s.project.repoLimit(s.task)
	bind := func(l *Ledger) bool { return l.bindRepo(taskID, target, limit) }
	led, err := r.readLedger(ctx, s.project.ID)
	if err == nil {
		led, _, err = r.mergeLedger(ctx, s.project.ID, led, bind)
	}
	if err == nil {
		// A push that bound a repository and never landed there must not keep the work order from the one it chooses instead.
		if t := led.task(taskID); t != nil && t.change(target.Name) == nil {
			if dead := r.unpushed(ctx, s, t); len(dead) > 0 {
				led, _, err = r.mergeLedger(ctx, s.project.ID, led, func(l *Ledger) bool {
					freed := l.freeRepos(taskID, dead)
					return bind(l) || freed
				})
			}
		}
	}
	if err != nil {
		taskLogger(s.project.ID, taskID).Warn("git scope: the ledger could not be read", logs.ErrAttr(err))
		return errors.New("the push could not be checked; try again shortly")
	}
	t := led.task(taskID)
	if t == nil {
		return errors.New("this work order is no longer in the ledger")
	}
	if t.change(target.Name) != nil {
		return nil
	}
	var bound []Repo
	for _, c := range t.changes() {
		if c.Repo != "" {
			bound = append(bound, Repo{Owner: target.Owner, Name: c.Repo})
		}
	}
	switch {
	case len(bound) == 0:
		return errors.New("this work order has finished, so nothing more can be pushed")
	case t.opened() || limit == 1:
		return fmt.Errorf("this work order already pushed to %s; push only there", repoNames(bound))
	}
	return fmt.Errorf("this work order already pushed to %s, and one work order changes at most %d repositories", repoNames(bound), limit)
}

func (r *Registry) unpushed(ctx context.Context, s *workOrder, t *Task) []string {
	if r.gh == nil || t.opened() {
		return nil
	}
	var out []string
	for _, c := range t.changes() {
		if c.Repo == "" {
			continue
		}
		own := cmp.Or(c.Branch, t.Branch, taskBranch(s.project, t))
		names, err := r.gh.BranchNames(ctx, s.project.Repo.Owner, c.Repo, own)
		if err == nil && !slices.ContainsFunc(names, func(name string) bool { return namedAfter(own, name) }) {
			out = append(out, c.Repo)
		}
	}
	return out
}

func (r *Registry) gitTarget(ctx context.Context, s *workOrder, owner, name string) (Repo, error) {
	if !ownerRe.MatchString(owner) || !repoNameRe.MatchString(name) || name == "." || name == ".." {
		return Repo{}, errors.New("not a repository path")
	}
	p := s.project
	if !strings.EqualFold(owner, p.Repo.Owner) {
		return Repo{}, fmt.Errorf("this session may only reach repositories of %s", p.Repo.Owner)
	}
	if c := s.changeIn(name); c != nil {
		return p.repoFor(c), nil
	}
	if !p.Repo.org() {
		return Repo{}, fmt.Errorf("this session may only reach %s/%s", p.Repo.Owner, p.repoFor(&s.task.Change).Name)
	}
	found, ok, err := r.scopeRepo(ctx, p.Repo, name)
	switch {
	case err != nil:
		taskLogger(p.ID, s.task.ID).Warn("git scope could not be decided", logs.ErrAttr(err))
		return Repo{}, errors.New("the repositories this project may change could not be listed; try again shortly")
	case !ok:
		return Repo{}, fmt.Errorf("%s/%s is not one of the repositories this project may change", p.Repo.Owner, name)
	}
	return Repo{Owner: p.Repo.Owner, Name: found.Name, BaseBranch: found.DefaultBranch}, nil
}

func (s *workOrder) branchIn(repo string) string { return s.branchOf(s.changeIn(repo)) }

func (s *workOrder) branchOf(c *Change) string {
	if c == nil {
		c = &s.task.Change
	}
	return cmp.Or(c.Branch, taskBranch(s.project, s.task))
}

// pushAllowed limits a session to the branch its work order named and names derived from it: the task's branch from dispatch time,
// which becomes each pull request's branch once one is open, so a renamed project does not move it.
func (s *workOrder) pushAllowed(repo, branch string) error {
	c := s.changeIn(repo)
	if s.roundN > 0 && (c == nil || !c.PR.open()) {
		return fmt.Errorf("a follow-up round pushes only to its task's open pull requests, and %s has none", repo)
	}
	return s.branchAllowed(c, branch)
}

func (s *workOrder) branchAllowed(c *Change, branch string) error {
	own := s.branchOf(c)
	// A branch beside a pull request's own is moved onto it by the report, which names only one branch.
	if s.roundN > 0 && len(s.task.openPulls()) > 1 {
		if branch == own {
			return nil
		}
		return fmt.Errorf("while its task has several pull requests open, this session may push only %s here, not %s", own, branch)
	}
	if namedAfter(own, branch) {
		return nil
	}
	return fmt.Errorf("this session may push only %s or a name starting with %s-, not %s", own, own, branch)
}

func namedAfter(own, branch string) bool {
	return branch == own || strings.HasPrefix(branch, own+"-")
}

func objectSchema(props map[string]any, required ...string) json.RawMessage {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	raw, _ := json.Marshal(s)
	return raw
}

var workOrderTools = []sessions.Tool{
	{
		Name:        "get_task",
		Description: "Return your work order: the goal, the problem with its production evidence, the rules, project notes and recent outcomes; in a follow-up round, the failing checks and the review comments to answer. Call it first.",
		Schema:      objectSchema(nil),
	},
	{
		Name:        "report_outcome",
		Description: "Report the result of the work order exactly once. For status fixed, commit and push first; arbetern checks the branch and opens the pull request, or in a follow-up round adds your commits to it and posts your replies. Otherwise report why no change was made.",
		Schema: objectSchema(map[string]any{
			"status":  map[string]any{"type": "string", "enum": reportStatuses(), "description": "answered is for follow-up rounds only; not_reproducible and already_fixed are for first sessions only."},
			"summary": map[string]any{"type": "string", "maxLength": maxSessionSummary, "description": "What you found and, for fixed, what you changed and why; 4000 characters unless the work order makes it the whole pull request description. In a follow-up round it is posted on the pull request."},
			"title":   map[string]any{"type": "string", "maxLength": 120, "description": "Pull request title; required for fixed in a first session. In a follow-up round, pass it only when the round changed what the pull request does: arbetern renames the pull request unless someone renamed it on GitHub."},
			"branch":  map[string]any{"type": "string", "maxLength": 200, "description": "The branch you pushed, as the work order names it; required for fixed, except in a follow-up round of a task with several pull requests, where arbetern finds the ones you pushed to."},
			"repository": map[string]any{"type": "string", "maxLength": 140,
				"description": "The repository your branch is in, by name; required for fixed when the work order has you choose the repository. In a follow-up round of a task with several pull requests, the one that title, description or branch is about."},
			"more": map[string]any{
				"type": "array", "maxItems": maxTaskRepos - 1,
				"description": "First sessions, when the work order allows a fix across repositories: one entry for each further repository you pushed your branch to. Each gets a pull request of its own on the same task and ticket.",
				"items": json.RawMessage(objectSchema(map[string]any{
					"repository": map[string]any{"type": "string", "maxLength": 140},
					"title":      map[string]any{"type": "string", "minLength": 1, "maxLength": 120, "description": "That pull request's title."},
					"summary":    map[string]any{"type": "string", "minLength": 1, "maxLength": maxSessionSummary, "description": "What you changed in that repository and why; it becomes that pull request's description, under the same rules as summary."},
					"testing":    map[string]any{"type": "string", "maxLength": 2000},
					"branch":     map[string]any{"type": "string", "maxLength": 200, "description": "The branch you pushed there; leave it out when it is the one in branch."},
				}, "repository", "title", "summary")),
			},
			"testing": map[string]any{"type": "string", "maxLength": 2000, "description": "How you verified the change."},
			"question": map[string]any{"type": "string", "maxLength": maxQuestionChars,
				"description": "A decision only a person can make, with the options named so a one-line reply picks one. A first session's pull request opens as a draft and stays one until a reviewer answers in it."},
			"headline": map[string]any{"type": "string", "maxLength": maxHeadlineChars, "description": "One line for the team's channel naming what failed, where, and how much."},
			"ticket": json.RawMessage(objectSchema(map[string]any{
				"summary":     map[string]any{"type": "string", "minLength": 1, "maxLength": maxTicketSummary},
				"description": map[string]any{"type": "string", "maxLength": maxTicketText},
				"fields":      map[string]any{"type": "object", "description": "Only the fields the work order names."},
			}, "summary")),
			"replies": map[string]any{
				"type": "array", "maxItems": maxReplies,
				"description": "Follow-up rounds: one entry per review comment in the work order, saying what you changed and why, or why you changed nothing. Each is posted as a reply to its comment.",
				"items": json.RawMessage(objectSchema(map[string]any{
					"id":   map[string]any{"type": "string", "maxLength": 64},
					"body": map[string]any{"type": "string", "minLength": 1, "maxLength": maxReplyChars},
				}, "id", "body")),
			},
			"rerun_checks":      map[string]any{"type": "boolean", "description": "Follow-up rounds: the failing checks are unrelated to this change, so arbetern re-runs their failed jobs once."},
			"question_resolved": map[string]any{"type": "boolean", "description": "Follow-up rounds: you settled the pull request's open question yourself, with fixed or answered; say how in summary. arbetern drops the decision callout."},
			"description": map[string]any{"type": "string", "maxLength": maxSessionSummary,
				"description": "Follow-up rounds, when the work order allows it: the whole corrected pull request description, replacing the current one."},
		}, "status", "summary"),
	},
	{
		Name:        "record_learning",
		Description: fmt.Sprintf("Save one durable fact about this project's code that future sessions need; name the repository it is about when the project spans several. At most %d per work order.", maxLearnings),
		Schema: objectSchema(map[string]any{
			"note": map[string]any{"type": "string", "minLength": 1, "maxLength": maxNoteChars},
		}, "note"),
	},
}

func reportStatuses() []string {
	all := slices.Clone(taskOutcomes)
	for _, o := range roundOutcomes {
		if !slices.Contains(all, o) {
			all = append(all, o)
		}
	}
	names := make([]string, len(all))
	for i, o := range all {
		names[i] = string(o)
	}
	return names
}
