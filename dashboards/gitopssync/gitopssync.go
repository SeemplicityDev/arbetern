// Package gitopssync wires the dashboards registry into the shared
// internal/gitopssync reconcile loop. A descriptor has the same fields as a
// dashboard registry entry; runtime fields (Data, LastSync, LastError,
// Account) are ignored on read.
package gitopssync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/integrations/github"
	core "github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/internal/logs"
)

var syncLogger = logs.For("dashboards/gitopssync")

type (
	Config = core.Config
	Syncer = core.Syncer
)

const SourceMarker = core.SourceMarker

// New constructs a Syncer wired against the dashboards registry.
func New(cfg Config, gh *github.Client, reg *dashboards.Registry) (*Syncer, error) {
	return core.New(cfg, gh, &backend{reg: reg})
}

type backend struct{ reg *dashboards.Registry }

func (b *backend) Kind() string { return "dashboards" }

func (b *backend) ListManaged() []core.ManagedItem {
	managed := b.reg.ListBySource(SourceMarker)
	out := make([]core.ManagedItem, 0, len(managed))
	for _, d := range managed {
		_, from, _ := strings.Cut(d.SourceRef, ":")
		out = append(out, core.ManagedItem{Label: d.Label, ID: d.ID, Name: d.Name, Path: from})
	}
	return out
}

func (b *backend) Delete(label, id string) error { return b.reg.Delete(label, id) }

func (b *backend) Move(ctx context.Context, label, id, newLabel string) error {
	_, err := b.reg.Move(ctx, label, id, newLabel)
	return err
}

type fileSpec struct {
	ID           string                  `json:"id"`
	Label        string                  `json:"label"`
	Name         string                  `json:"name"`
	ShortName    string                  `json:"short_name"`
	Description  string                  `json:"description"`
	Kind         string                  `json:"kind"`
	SyncInterval string                  `json:"sync_interval"`
	Sources      []dashboards.DataSource `json:"sources"`
	Prompt       string                  `json:"prompt"`
	// PromptPath, when set, loads the prompt from a companion file via the
	// gitops fetcher (mirrors the workflow descriptor convention). Used by
	// kind:"prompt" dashboards.
	PromptPath string   `json:"prompt_path"`
	RunAs      string   `json:"run_as"`
	Skills     []string `json:"skills"`
	Viewers    []string `json:"viewers"`
	CreatedBy  string   `json:"created_by"`
}

func (b *backend) Parse(ctx context.Context, repoPath string, body []byte, fetch core.FetchFunc) (string, string, core.UpsertFunc, error) {
	var spec fileSpec
	if err := json.Unmarshal(body, &spec); err != nil {
		return "", "", nil, fmt.Errorf("parse: %w", err)
	}
	if strings.TrimSpace(spec.ID) == "" {
		return "", "", nil, nil
	}
	label, err := core.ResolveLabel(spec.Label, spec.RunAs)
	if err != nil {
		return "", spec.ID, nil, err
	}
	if pp := strings.TrimSpace(spec.PromptPath); pp != "" {
		if strings.TrimSpace(spec.Prompt) != "" {
			syncLogger.Warn("a descriptor sets a field both inline and by path, and the path wins", logs.PathAttr(repoPath), logs.FieldAttr("prompt"))
		}
		content, err := fetch(ctx, pp)
		if err != nil {
			return "", spec.ID, nil, fmt.Errorf("resolve prompt_path %q: %w", pp, err)
		}
		spec.Prompt = content
	}
	upsert := func(ctx context.Context, sourceRef string) (bool, string, error) {
		d, changed, err := b.reg.UpsertFromSpec(ctx, dashboards.UpsertSpec{
			ID:           spec.ID,
			Label:        label,
			Name:         spec.Name,
			ShortName:    spec.ShortName,
			Description:  spec.Description,
			Kind:         spec.Kind,
			SyncInterval: spec.SyncInterval,
			Sources:      spec.Sources,
			Prompt:       spec.Prompt,
			RunAs:        spec.RunAs,
			Skills:       spec.Skills,
			Viewers:      spec.Viewers,
			CreatedBy:    spec.CreatedBy,
			Source:       SourceMarker,
			SourceRef:    sourceRef,
		})
		if err != nil {
			return false, "", err
		}
		warning := ""
		if d.Kind == dashboards.KindPrompt {
			if cerr := b.reg.CheckService(d.ServiceName()); cerr != nil {
				warning = cerr.Error()
			}
		}
		return changed, warning, nil
	}
	return label, spec.ID, upsert, nil
}
