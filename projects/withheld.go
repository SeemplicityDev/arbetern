package projects

import (
	"context"
	"strings"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/sessions"
)

func (s *workOrder) kept(o Outcome) Outcome {
	if !s.withholds && !o.Withheld {
		return o
	}
	text := sessions.WithheldResult
	if s.roundN > 0 || o.Status == OutcomeFixed {
		text += " The pull request has it."
	}
	o.Withheld, o.Summary = true, text
	o.Testing, o.Title, o.Headline = "", "", ""
	if o.Question != "" {
		o.Question = text
	}
	return o
}

func (t *Task) withOutcome(o Outcome) *Task {
	next := *t
	next.Outcome = &o
	return &next
}

func (r *Registry) recalled(ctx context.Context, s *workOrder) *Task {
	t := s.task
	if t.Outcome == nil || !t.Outcome.Withheld || t.PR == nil || r.gh == nil {
		return t
	}
	owner, repo, number := prCoordinates(s.project, &t.Change)
	pr, err := r.gh.PullRequestState(ctx, owner, repo, number)
	if err != nil {
		taskLogger(s.project.ID, t.ID).Warn("the withheld description could not be read from the pull request", roundAttr(s.roundN), logs.PullRequestAttr(number), logs.ErrAttr(err))
		return t
	}
	o := *t.Outcome
	o.Question, o.Summary = readDescription(pr.Body)
	return t.withOutcome(o)
}

// The ledger keeps the report of the task's first pull request only; what the others say is read from GitHub.
func (r *Registry) descriptions(ctx context.Context, s *workOrder) map[string]string {
	var more []*Change
	for _, c := range s.task.openPulls() {
		if !s.task.first(c) {
			more = append(more, c)
		}
	}
	if len(more) == 0 || r.gh == nil {
		return nil
	}
	said := make([]string, len(more))
	safego.Each("projects: read a pull request description", len(more), prReadsAtOnce, func(i int) {
		owner, repo, number := prCoordinates(s.project, more[i])
		pr, err := r.gh.PullRequestState(ctx, owner, repo, number)
		if err != nil {
			taskLogger(s.project.ID, s.task.ID).Warn("the description of the pull request could not be read", roundAttr(s.roundN), logs.PullRequestAttr(number), logs.ErrAttr(err))
			return
		}
		_, said[i] = readDescription(pr.Body)
	})
	out := make(map[string]string, len(more))
	for i, c := range more {
		out[strings.ToLower(c.Repo)] = said[i]
	}
	return out
}
