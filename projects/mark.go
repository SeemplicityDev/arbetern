package projects

import (
	"context"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/provenance"
)

func (r *Registry) mark(p *Project, taskID string) provenance.Mark {
	return provenance.Mark{Source: origin.Project, ProjectID: p.ID, ProjectName: oneLine(p.Name, 80), TaskID: taskID, Console: r.deps.ConsoleURL}
}

func (r *Registry) repoMark(ctx context.Context, p *Project, taskID, owner, repo string) provenance.Mark {
	m := r.mark(p, taskID)
	m.ProjectName = cleanPRText(m.ProjectName, 80)
	return r.gh.MarkFor(ctx, owner, repo, m)
}

func (r *Registry) signComment(ctx context.Context, p *Project, taskID, owner, repo, body string) string {
	return github.Closed(body) + "\n\n" + github.Line(r.repoMark(ctx, p, taskID, owner, repo)) + "\n" + commentMarker
}

func (r *Registry) comment(ctx context.Context, p *Project, taskID, owner, repo string, number int, body string) error {
	_, err := r.gh.CommentOnPullRequest(ctx, owner, repo, number, r.signComment(ctx, p, taskID, owner, repo, body))
	return err
}
