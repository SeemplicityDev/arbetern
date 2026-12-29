package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

var errUnchanged = errors.New("unchanged")

// UpsertSpec is a project as a descriptor declares it; the runtime fields of Project are ignored.
type UpsertSpec struct {
	Project
	Enabled *bool `json:"enabled"` // nil starts a new project and leaves a stored one as it is
}

// Upsert creates the project at spec.ID or applies spec to the stored one, which keeps its tasks, backlog and notes.
func (r *Registry) Upsert(ctx context.Context, spec UpsertSpec) (p *Project, changed bool, err error) {
	if !store.IDRe.MatchString(spec.ID) {
		return nil, false, fmt.Errorf("invalid project id %q", spec.ID)
	}
	draft := spec.Project
	if err := draft.normalize(); err != nil {
		return nil, false, err
	}
	cur, err := r.project(ctx, spec.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, false, err
	}
	if cur != nil {
		r.fillBaseBranch(ctx, &draft.Repo, cur.Repo)
		if spec.matches(cur, &draft) {
			return cur, false, nil
		}
	}

	runs := spec.Enabled == nil || *spec.Enabled
	if runs {
		if err := r.CheckRunAs(ctx, &draft); err != nil {
			return nil, false, err
		}
	}
	if err := r.vet(ctx, &draft); err != nil {
		return nil, false, err
	}
	if cur == nil {
		if p, err = r.add(ctx, spec.ID, &draft, runs, spec.CreatedBy); err != nil {
			return nil, false, err
		}
		logger.Info("project created by a sync", logs.ProjectAttr(p.ID), logs.NameAttr(p.Name), logs.ManagedByAttr(p.Source))
		return p, true, nil
	}

	if err := r.leaveRepo(ctx, cur, draft.Repo); err != nil {
		return nil, false, err
	}
	p, err = r.updateDescriptor(ctx, spec.ID, func(p *Project) error {
		if spec.matches(p, &draft) {
			return errUnchanged
		}
		p.declare(&draft)
		p.Enabled = spec.enables(p)
		p.UpdatedAt = stamp(time.Now())
		return nil
	})
	if errors.Is(err, errUnchanged) {
		return cur, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	r.states.Invalidate(spec.ID)
	logger.Info("project updated by a sync", logs.ProjectAttr(p.ID), logs.NameAttr(p.Name), logs.ManagedByAttr(p.Source))
	return p, true, nil
}

func (r *Registry) fillBaseBranch(ctx context.Context, repo *Repo, stored Repo) {
	if repo.org() || repo.BaseBranch != "" {
		return
	}
	base, err := r.defaultBranch(ctx, *repo)
	if err != nil && repo.String() == stored.String() {
		base = stored.BaseBranch
	}
	repo.BaseBranch = base
}

func (s UpsertSpec) matches(stored, draft *Project) bool {
	return s.enables(stored) == stored.Enabled && stored.declaration() == draft.declaration()
}

func (s UpsertSpec) enables(stored *Project) bool {
	switch {
	case s.Enabled == nil:
		return stored.Enabled
	case !*s.Enabled:
		return false
	}
	// A pause by a person, or after repeated failures, ends only when a person resumes it.
	return stored.Enabled || (!stored.Paused && stored.DisabledReason == "")
}

func (p *Project) declaration() string {
	var d Project
	d.declare(p)
	body, _ := json.Marshal(d)
	return string(body)
}

// ListBySource returns copies of the projects whose Source equals src.
func (r *Registry) ListBySource(src string) []*Project {
	var out []*Project
	r.docs.Range(func(_ string, p *Project) {
		if p.Source == src {
			out = append(out, p)
		}
	})
	return out
}
