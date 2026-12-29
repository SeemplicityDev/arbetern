package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/provenance"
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
	if s.roundN == 0 || s.task.Review == nil {
		return nil
	}
	return s.task.Review.round(s.roundN)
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
		rd := s.round()
		if rd == nil {
			return "This follow-up round is no longer in the ledger.", true, nil
		}
		return renderRoundBrief(s.project, r.recalled(ctx, s), rd, mem.Notes, skills), false, nil
	}
	recent := s.ledger.recentOutcomes(s.task.ID, recentOutcomeCount)
	inflight := s.ledger.inFlight(s.task.ID)
	var repos []github.OrgRepository
	if s.project.Repo.org() && s.project.repoFor(s.task).Name == "" {
		// Without the list the work order still names the patterns, and the session's git scope and report_outcome check the choice.
		if repos, err = r.scopeRepos(ctx, s.project.Repo); err != nil {
			log.Printf("[projects] %s task %s: %v", s.project.ID, s.task.ID, err)
		}
	}
	return renderBrief(s.project, s.task, mem.Notes, recent, inflight, skills, repos), false, nil
}

type replyArg struct {
	ID   string `json:"id"`
	Body string `json:"body"`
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

	QuestionResolved bool `json:"question_resolved"`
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
	maxSummary := 4000
	if p.Conventions.Description == descriptionSession {
		maxSummary = maxSessionSummary
	}
	o, problem = a.common(now, maxSummary)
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
		if o.Question != "" {
			return o, "question goes with status fixed: push your best option and ask about the alternatives."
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

func (r *Registry) boundRepo(ctx context.Context, s *workOrder) (name, base string) {
	if s.task.Repo != "" || !s.project.Repo.org() {
		return s.task.Repo, s.task.BaseBranch
	}
	led, err := r.readLedger(ctx, s.project.ID)
	if err != nil {
		return "", ""
	}
	if t := led.task(s.task.ID); t != nil {
		return t.Repo, t.BaseBranch
	}
	return "", ""
}

func (r *Registry) reportRepo(ctx context.Context, s *workOrder, named string) (Repo, string) {
	p := s.project
	named = strings.TrimSpace(named)
	if owner, name, ok := strings.Cut(named, "/"); ok {
		if !strings.EqualFold(owner, p.Repo.Owner) {
			return Repo{}, "repository " + strconvQuote(named) + " is not a repository of " + p.Repo.Owner + "."
		}
		named = name
	}
	// A task its first push bound keeps that repository even if the patterns changed since, so the report needs no name.
	if bound, base := r.boundRepo(ctx, s); bound != "" {
		if named != "" && !strings.EqualFold(named, bound) {
			return Repo{}, "This work order pushed to " + p.Repo.Owner + "/" + bound + "; report that repository."
		}
		return Repo{Owner: p.Repo.Owner, Name: bound, BaseBranch: base}, ""
	}
	if !p.Repo.org() {
		if named != "" && !strings.EqualFold(named, p.Repo.Name) {
			return Repo{}, "This project changes only " + p.Repo.String() + "; leave repository out."
		}
		return p.Repo, ""
	}
	if named == "" {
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
	switch {
	case t.PR != nil:
		return "Opened pull request " + t.PR.URL + ". You can stop now.", true
	case t.Outcome != nil:
		return "An outcome (" + string(t.Outcome.Status) + ") was already recorded for this work order. You can stop now.", true
	}
	return "", false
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
	repo := s.project.repoFor(s.task)
	if OutcomeStatus(strings.TrimSpace(a.Status)) == OutcomeFixed {
		var problem string
		if repo, problem = r.reportRepo(ctx, s, a.Repository); problem != "" {
			return problem, true, nil
		}
	}
	o, problem := a.outcome(s.project, repo.BaseBranch, now)
	var ticket *TicketRequest
	if problem == "" && o.Status == OutcomeFixed {
		if err := s.pushAllowed(o.Branch); err != nil {
			problem = "Report the branch your work order named: " + err.Error() + "."
		}
		if problem == "" {
			problem = r.placeholderProblem(ctx, s.project, repo, "summary", o.Summary)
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
	case o.Status == OutcomeFixed:
		return r.openPullRequest(ctx, s, repo, o, ticket, now)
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
	log.Printf("[projects] %s task %s reported %s", s.project.ID, taskID, o.Status)
	r.refreshStats(s.project.ID, s.ledger)
	r.notify(s.project, noteNoFix(s.task.withOutcome(o), o))
	if key := s.task.Ticket; key != "" && r.deps.Tickets != nil {
		note := r.mark(s.project, taskID).SignMarkdown(defuseMentions("No pull request was opened for this issue. The session reported " + strings.ReplaceAll(string(o.Status), "_", " ") + ": " + oneLine(o.Summary, 2000)))
		projectID := s.project.ID
		safego.Go("projects: ticket note "+taskID, func() {
			cctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
			defer cancel()
			if err := r.deps.Tickets.CommentTicket(cctx, key, note); err != nil {
				log.Printf("[projects] %s task %s: commenting the outcome on %s: %v", projectID, taskID, key, err)
			}
		})
	}
	return "Recorded. You can stop now.", false, nil
}

func (r *Registry) openPullRequest(ctx context.Context, s *workOrder, repo Repo, o Outcome, ticket *TicketRequest, now time.Time) (string, bool, error) {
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
	url, branch, body, problem := r.pullRequestFor(ctx, s, repo, o, ticket)
	if problem != "" {
		r.releaseOpening(s, guard)
		return problem, true, nil
	}
	sessionBranch := o.Branch
	o.Branch = branch
	_, _, number, err := github.ParsePRURL(url)
	if err != nil {
		r.releaseOpening(s, guard)
		return "", false, fmt.Errorf("GitHub returned an unexpected pull request URL: %w", err)
	}
	opened := time.Now().UTC()
	pr := PR{Number: number, URL: url, Title: prTitle(p, s.task, o.Title), State: prStateOpen, CreatedAt: stamp(opened), BodySHA: bodySHA(body)}
	follow, draft := p.Review.FollowUp, opensDraft(p, o)
	var chosen Repo
	if p.Repo.org() {
		chosen = repo
	}
	kept := s.kept(o)
	changed, err := r.apply(ctx, s, func(l *Ledger) bool { return l.openPR(taskID, kept, pr, chosen, follow, draft, opened) })
	if err != nil {
		r.releaseOpening(s, guard)
		log.Printf("[projects] %s task %s: recording pull request %s: %v", p.ID, taskID, url, err)
		return "Opened pull request " + url + " but could not record it; call report_outcome again with the same arguments.", true, nil
	}
	if !changed {
		if reply, done := reported(s.task); done {
			return reply, false, nil
		}
		return "The work order changed while the pull request was being opened (it is now " + string(s.task.Status) + ").", true, nil
	}
	log.Printf("[projects] %s task %s opened %s", p.ID, taskID, url)
	r.refreshStats(p.ID, s.ledger)
	r.notify(p, noteOpened(s.task.withOutcome(o), o))
	key, labels, mark := s.task.Ticket, slices.Clone(p.Conventions.Labels), r.mark(p, taskID)
	safego.Go("projects: after opening "+taskID, func() {
		r.afterOpening(mark, repo, key, sessionBranch, branch, url, number, labels)
	})
	return "Opened pull request " + url + ". You can stop now.", false, nil
}

func (r *Registry) afterOpening(mark provenance.Mark, repo Repo, ticket, sessionBranch, branch, url string, number int, labels []string) {
	projectID, taskID := mark.ProjectID, mark.TaskID
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	if ticket != "" && r.deps.Tickets != nil {
		if err := r.deps.Tickets.CommentTicket(ctx, ticket, mark.SignMarkdown("Pull request: "+url)); err != nil {
			log.Printf("[projects] %s task %s: linking %s from %s: %v", projectID, taskID, url, ticket, err)
		}
	}
	if r.gh == nil {
		return
	}
	if len(labels) > 0 {
		r.labelPullRequest(ctx, projectID, taskID, repo, url, number, labels)
	}
	if sessionBranch == branch {
		return
	}
	if other, err := r.gh.FindOpenPullRequestByHead(ctx, repo.Owner, repo.Name, sessionBranch); err == nil && other == nil {
		if err := r.gh.DeleteBranch(ctx, repo.Owner, repo.Name, sessionBranch); err != nil {
			log.Printf("[projects] %s task %s: deleting the session branch %s: %v", projectID, taskID, sessionBranch, err)
		}
	}
}

func (r *Registry) labelPullRequest(ctx context.Context, projectID, taskID string, repo Repo, url string, number int, labels []string) {
	have, err := r.gh.RepoLabels(ctx, repo.Owner, repo.Name)
	if err != nil {
		log.Printf("[projects] %s task %s: labelling %s: %v", projectID, taskID, url, err)
		return
	}
	found, missing := github.MatchLabels(have, labels)
	if len(missing) > 0 {
		log.Printf("[projects] %s task %s: %s opened without the labels %s/%s does not have: %s", projectID, taskID, url, repo.Owner, repo.Name, strings.Join(missing, ", "))
	}
	if err := r.gh.AddLabels(ctx, repo.Owner, repo.Name, number, found); err != nil {
		log.Printf("[projects] %s task %s: labelling %s: %v", projectID, taskID, url, err)
	}
}

func opensDraft(p *Project, o Outcome) bool { return p.Review.Draft || o.Question != "" }

func (r *Registry) releaseOpening(s *workOrder, guard string) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	taskID := s.task.ID
	if _, err := r.apply(ctx, s, func(l *Ledger) bool { return l.clearOpening(taskID, guard) }); err != nil {
		log.Printf("[projects] %s task %s: clearing the pull request guard: %v", s.project.ID, taskID, err)
	}
}

func githubProblem(err error) string {
	return oneLine(redact.Text(err.Error()), 300)
}

func (r *Registry) pullRequestFor(ctx context.Context, s *workOrder, target Repo, o Outcome, ticket *TicketRequest) (url, branch, body, problem string) {
	gh := r.gh
	if gh == nil {
		return "", "", "", "GitHub is not configured in this deployment, so no pull request can be opened."
	}
	p := s.project
	owner, repo, base := target.Owner, target.Name, target.BaseBranch
	exists, err := gh.BranchExists(ctx, owner, repo, o.Branch)
	if err != nil {
		return "", "", "", "Could not check branch " + o.Branch + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	if !exists {
		return "", "", "", "Branch " + o.Branch + " is not on GitHub yet — push it and call report_outcome again."
	}
	ahead, err := gh.CommitsAhead(ctx, owner, repo, base, o.Branch)
	if err != nil {
		return "", "", "", "Could not compare " + o.Branch + " with " + base + " on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	if ahead == 0 {
		return "", "", "", "Branch " + o.Branch + " has no commits ahead of base " + base + " — commit and push your change, then call report_outcome again."
	}
	if ticket != nil {
		if problem = r.fileTaskTicket(ctx, s, *ticket); problem != "" {
			return "", "", "", problem
		}
	}
	branch = prBranch(p, s.task, o)
	if branch != o.Branch {
		if problem = r.placeBranch(ctx, target, o.Branch, branch); problem != "" {
			return "", "", "", problem
		}
	}
	existing, err := gh.FindOpenPullRequestByHead(ctx, owner, repo, branch)
	if err != nil {
		return "", "", "", "Could not look for an open pull request on GitHub (" + githubProblem(err) + "); call report_outcome again in a minute."
	}
	if existing != nil && existing.URL != "" {
		return existing.URL, branch, existing.Body, ""
	}
	create := gh.CreatePullRequest
	if opensDraft(p, o) {
		create = gh.CreateDraftPullRequest
	}
	body = prBody(p, s.task, o, r.repoMark(ctx, p, s.task.ID, owner, repo))
	url, err = create(ctx, owner, repo, base, branch, prTitle(p, s.task, o.Title), body)
	if err != nil {
		return "", "", "", "GitHub did not open the pull request (" + githubProblem(err) + "); call report_outcome again in a minute, and report cannot_fix if it keeps failing."
	}
	return url, branch, body, ""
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
		log.Printf("[projects] %s task %s: filing the ticket: %v", s.project.ID, s.task.ID, err)
		return "Could not file the ticket in Jira (" + oneLine(redact.Text(err.Error()), 300) + "); call report_outcome again in a minute."
	}
	if len(dropped) > 0 {
		log.Printf("[projects] %s task %s: filed %s without the fields Jira refused: %s", s.project.ID, s.task.ID, key, strings.Join(dropped, ", "))
	}
	taskID := s.task.ID
	// Jira may answer after the request's deadline; the key must still be recorded or a retry files a second issue.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	if _, err := r.apply(pctx, s, func(l *Ledger) bool { return l.setTicket(taskID, key, url) }); err != nil {
		log.Printf("[projects] %s task %s: recording ticket %s: %v", s.project.ID, taskID, key, err)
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
				log.Printf("[projects] %s task %s: %s: %v", projectID, taskID, key, err)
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
		log.Printf("[projects] %s task %s: counting a learning: %v", s.project.ID, taskID, err)
	}
	return "Saved.", false, nil
}

func (r *Registry) pushRepo(ctx context.Context, s *workOrder, target Repo) error {
	if !s.project.Repo.org() || strings.EqualFold(s.task.Repo, target.Name) {
		return nil
	}
	// A work order pushes to one repository: the first push binds it on the stored ledger, so every replica refuses the others.
	taskID := s.task.ID
	led, err := r.readLedger(ctx, s.project.ID)
	if err == nil {
		if t := led.task(taskID); t != nil && t.Repo == "" {
			led, _, err = r.mergeLedger(ctx, s.project.ID, nil, func(l *Ledger) bool { return l.bindRepo(taskID, target) })
		} else if t != nil && t.PR == nil && !strings.EqualFold(t.Repo, target.Name) && r.noBranchIn(ctx, s, t) {
			// The push that bound it never landed there, so the work order may still choose another repository.
			from := t.Repo
			led, _, err = r.mergeLedger(ctx, s.project.ID, nil, func(l *Ledger) bool { return l.rebindRepo(taskID, from, target) })
		}
	}
	if err != nil {
		log.Printf("[projects] %s task %s: git scope: reading the ledger: %v", s.project.ID, taskID, err)
		return errors.New("the push could not be checked; try again shortly")
	}
	switch t := led.task(taskID); {
	case t == nil:
		return errors.New("this work order is no longer in the ledger")
	case t.Repo == "":
		return errors.New("this work order has finished, so nothing more can be pushed")
	case !strings.EqualFold(t.Repo, target.Name):
		return fmt.Errorf("this work order already pushed to %s/%s; push only there", target.Owner, t.Repo)
	}
	return nil
}

func (r *Registry) noBranchIn(ctx context.Context, s *workOrder, t *Task) bool {
	if r.gh == nil {
		return false
	}
	branch := t.Branch
	if branch == "" {
		branch = taskBranch(s.project, t)
	}
	exists, err := r.gh.BranchExists(ctx, s.project.Repo.Owner, t.Repo, branch)
	return err == nil && !exists
}

func (r *Registry) gitTarget(ctx context.Context, s *workOrder, owner, name string) (Repo, error) {
	if !ownerRe.MatchString(owner) || !repoNameRe.MatchString(name) || name == "." || name == ".." {
		return Repo{}, errors.New("not a repository path")
	}
	repo := s.project.repoFor(s.task)
	if !strings.EqualFold(owner, repo.Owner) {
		return Repo{}, fmt.Errorf("this session may only reach repositories of %s", repo.Owner)
	}
	if repo.Name != "" && strings.EqualFold(name, repo.Name) {
		return repo, nil
	}
	if !s.project.Repo.org() {
		return Repo{}, fmt.Errorf("this session may only reach %s/%s", repo.Owner, repo.Name)
	}
	found, ok, err := r.scopeRepo(ctx, s.project.Repo, name)
	switch {
	case err != nil:
		log.Printf("[projects] %s task %s: git scope: %v", s.project.ID, s.task.ID, err)
		return Repo{}, errors.New("the repositories this project may change could not be listed; try again shortly")
	case !ok:
		return Repo{}, fmt.Errorf("%s/%s is not one of the repositories this project may change", repo.Owner, name)
	}
	return Repo{Owner: repo.Owner, Name: found.Name, BaseBranch: found.DefaultBranch}, nil
}

// pushAllowed limits a session to the branch its work order named and names derived from it: the task's branch from dispatch time,
// which becomes the pull request's branch once one is open, so a renamed project does not move it.
func (s *workOrder) pushAllowed(branch string) error {
	own := s.task.Branch
	if own == "" {
		own = taskBranch(s.project, s.task)
	}
	if branch == own || strings.HasPrefix(branch, own+"-") {
		return nil
	}
	return fmt.Errorf("this session may push only %s or a name starting with %s-, not %s", own, own, branch)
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
			"branch":  map[string]any{"type": "string", "maxLength": 200, "description": "The branch you pushed, as the work order names it; required for fixed."},
			"repository": map[string]any{"type": "string", "maxLength": 140,
				"description": "The repository your branch is in, by name; required for fixed when the work order has you choose the repository."},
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
