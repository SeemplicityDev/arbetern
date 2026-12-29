package skills

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

var logger = logs.For("skills")

var errUnchanged = errors.New("unchanged")

// UpsertSpec is a skill as a descriptor declares it; the runtime fields of Skill are ignored.
type UpsertSpec struct {
	Skill
	Enabled *bool `json:"enabled"` // nil means enabled
}

// Upsert creates the skill at spec.ID or applies spec to the stored one, and reports whether anything changed.
func (r *Registry) Upsert(ctx context.Context, spec UpsertSpec) (bool, error) {
	switch {
	case !store.IDRe.MatchString(spec.ID):
		return false, fmt.Errorf("invalid skill id %q", spec.ID)
	case isBuiltin(spec.ID):
		return false, fmt.Errorf("id %q belongs to a built-in skill", spec.ID)
	}
	draft := spec.Skill
	draft.Enabled = spec.Enabled == nil || *spec.Enabled
	if err := draft.normalize(); err != nil {
		return false, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s, err := r.docs.Update(ctx, docKey(spec.ID), func(s *Skill) error {
		before := *s
		s.declare(&draft)
		if reflect.DeepEqual(before, *s) {
			return errUnchanged
		}
		s.UpdatedAt = now
		return nil
	})
	verb := "updated"
	switch {
	case errors.Is(err, errUnchanged):
		return false, nil
	case errors.Is(err, store.ErrNotFound):
		verb = "created"
		s = &Skill{ID: spec.ID, Kind: KindCustom, CreatedBy: strings.TrimSpace(spec.CreatedBy), CreatedAt: now}
		s.declare(&draft)
		err = r.docs.Create(ctx, docKey(s.ID), s)
	}
	if err != nil {
		return false, err
	}
	logger.Info("skill written by a sync", logs.ChangeAttr(verb), logs.SkillAttr(s.ID), logs.NameAttr(s.Name), logs.ManagedByAttr(s.Source))
	return true, nil
}

func (s *Skill) declare(from *Skill) {
	s.Name, s.Description, s.Instructions = from.Name, from.Description, from.Instructions
	s.Audience, s.Integrations, s.Enabled = from.Audience, from.Integrations, from.Enabled
	s.Source, s.SourceRef = from.Source, from.SourceRef
}

// ListBySource returns copies of the stored skills whose Source equals src.
func (r *Registry) ListBySource(src string) []*Skill {
	var out []*Skill
	r.docs.Range(func(_ string, s *Skill) {
		if s.Source == src {
			out = append(out, s)
		}
	})
	return out
}
