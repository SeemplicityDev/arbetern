// Package gitopssync wires the projects registry into the shared
// internal/gitopssync reconcile loop. A descriptor has the same fields as a
// stored project; runtime fields are ignored on read.
package gitopssync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/justmike1/arbetern/integrations/github"
	core "github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/projects"
)

type (
	Config = core.Config
	Syncer = core.Syncer
	Status = core.Status
)

const (
	SourceMarker = core.SourceMarker

	// Projects have no label, so they all sync under this one.
	label = "projects"
)

// New constructs a Syncer wired against the projects registry.
func New(cfg Config, gh *github.Client, reg *projects.Registry) (*Syncer, error) {
	return core.New(cfg, gh, &backend{reg: reg})
}

type backend struct{ reg *projects.Registry }

func (b *backend) Kind() string            { return "projects" }
func (b *backend) DefaultBasePath() string { return "arbetern/projects" }

func (b *backend) ListManaged() []core.ManagedItem {
	managed := b.reg.ListBySource(SourceMarker)
	out := make([]core.ManagedItem, 0, len(managed))
	for _, p := range managed {
		_, from, _ := strings.Cut(p.SourceRef, ":")
		out = append(out, core.ManagedItem{Label: label, ID: p.ID, Name: p.Name, Path: from})
	}
	return out
}

func (b *backend) Delete(_, id string) error { return b.reg.Delete(id) }

func (b *backend) Move(context.Context, string, string, string) error {
	return errors.New("a project has no label to change")
}

type fileSpec struct {
	projects.UpsertSpec
	GoalPath         string `json:"goal_path"`
	InstructionsPath string `json:"instructions_path"`
}

func (b *backend) Parse(ctx context.Context, repoPath string, body []byte, fetch core.FetchFunc) (string, string, core.UpsertFunc, error) {
	var named struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &named); err != nil {
		return "", "", nil, fmt.Errorf("parse: %w", err)
	}
	if strings.TrimSpace(named.ID) == "" {
		return "", "", nil, nil
	}
	var spec fileSpec
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return "", named.ID, nil, fmt.Errorf("parse: %w", err)
	}
	for _, f := range []struct {
		field, ref string
		text       *string
	}{
		{"goal", spec.GoalPath, &spec.Goal},
		{"instructions", spec.InstructionsPath, &spec.Instructions},
	} {
		ref := strings.TrimSpace(f.ref)
		if ref == "" {
			continue
		}
		if strings.TrimSpace(*f.text) != "" {
			log.Printf("[projects/gitopssync] %s: both '%s' and '%s_path' set — %s_path wins", repoPath, f.field, f.field, f.field)
		}
		content, err := fetch(ctx, ref)
		if err != nil {
			return "", spec.ID, nil, fmt.Errorf("resolve %s_path %q: %w", f.field, ref, err)
		}
		*f.text = content
	}
	upsert := func(ctx context.Context, sourceRef string) (bool, string, error) {
		spec.Source, spec.SourceRef = SourceMarker, sourceRef
		p, changed, err := b.reg.Upsert(ctx, spec.UpsertSpec)
		if err != nil {
			return false, "", err
		}
		warning := ""
		if cerr := b.reg.CheckRunAs(ctx, p); cerr != nil {
			warning = cerr.Error()
		}
		return changed, warning, nil
	}
	return label, spec.ID, upsert, nil
}
