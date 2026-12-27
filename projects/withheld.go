package projects

import (
	"context"
	"log"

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
	owner, repo, number := prCoordinates(s.project, t)
	pr, err := r.gh.PullRequestState(ctx, owner, repo, number)
	if err != nil {
		log.Printf("[projects] %s task %s round %d: reading the withheld description from pull request #%d: %v", s.project.ID, t.ID, s.roundN, number, err)
		return t
	}
	o := *t.Outcome
	o.Question, o.Summary = readDescription(pr.Body)
	return t.withOutcome(o)
}
