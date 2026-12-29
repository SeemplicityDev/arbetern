// Package gitopssync wires the skills registry into the shared
// internal/gitopssync reconcile loop. A descriptor has the same fields as a
// stored skill; runtime fields are ignored on read.
package gitopssync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	core "github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/skills"
)

var syncLogger = logs.For("skills/gitopssync")

type (
	Config = core.Config
	Syncer = core.Syncer
)

const (
	SourceMarker = core.SourceMarker

	// Skills have no label, so they all sync under this one.
	label = "skills"

	deleteTimeout = 15 * time.Second
)

// New constructs a Syncer wired against the skills registry.
func New(cfg Config, gh *github.Client, reg *skills.Registry) (*Syncer, error) {
	return core.New(cfg, gh, &backend{reg: reg})
}

type backend struct{ reg *skills.Registry }

func (b *backend) Kind() string { return "skills" }

func (b *backend) ListManaged() []core.ManagedItem {
	managed := b.reg.ListBySource(SourceMarker)
	out := make([]core.ManagedItem, 0, len(managed))
	for _, s := range managed {
		_, from, _ := strings.Cut(s.SourceRef, ":")
		out = append(out, core.ManagedItem{Label: label, ID: s.ID, Name: s.Name, Path: from})
	}
	return out
}

func (b *backend) Delete(_, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	return b.reg.Delete(ctx, id)
}

func (b *backend) Move(context.Context, string, string, string) error {
	return errors.New("a skill has no label to change")
}

type fileSpec struct {
	skills.UpsertSpec
	InstructionsPath string `json:"instructions_path"`
}

func (b *backend) Parse(ctx context.Context, repoPath string, body []byte, fetch core.FetchFunc) (string, string, core.UpsertFunc, error) {
	var spec fileSpec
	id, err := core.DecodeStrict(body, &spec)
	if id == "" || err != nil {
		return "", id, nil, err
	}
	if ref := strings.TrimSpace(spec.InstructionsPath); ref != "" {
		if strings.TrimSpace(spec.Instructions) != "" {
			syncLogger.Warn("a descriptor sets a field both inline and by path, and the path wins", logs.PathAttr(repoPath), logs.FieldAttr("instructions"))
		}
		content, err := fetch(ctx, ref)
		if err != nil {
			return "", id, nil, fmt.Errorf("resolve instructions_path %q: %w", ref, err)
		}
		spec.Instructions = content
	}
	upsert := func(ctx context.Context, sourceRef string) (bool, string, error) {
		spec.Source, spec.SourceRef = SourceMarker, sourceRef
		changed, err := b.reg.Upsert(ctx, spec.UpsertSpec)
		return changed, "", err
	}
	return label, id, upsert, nil
}
