// Package gitopssync wires the workflows registry into the shared
// internal/gitopssync reconcile loop. A descriptor has the same fields as a
// workflow registry entry; runtime fields are ignored on read.
package gitopssync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	core "github.com/justmike1/arbetern/internal/gitopssync"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/workflows"
)

var syncLogger = logs.For("workflows/gitopssync")

// Re-exports so existing call sites keep working.
type (
	Config = core.Config
	Syncer = core.Syncer
)

const SourceMarker = core.SourceMarker

// New constructs a Syncer wired against the workflows registry.
func New(cfg Config, gh *github.Client, reg *workflows.Registry) (*Syncer, error) {
	return core.New(cfg, gh, &backend{reg: reg})
}

type backend struct{ reg *workflows.Registry }

func (b *backend) Kind() string { return "workflows" }

func (b *backend) ListManaged() []core.ManagedItem {
	managed := b.reg.ListBySource(SourceMarker)
	out := make([]core.ManagedItem, 0, len(managed))
	for _, w := range managed {
		_, from, _ := strings.Cut(w.SourceRef, ":")
		out = append(out, core.ManagedItem{Label: w.Label, ID: w.ID, Name: w.Name, Path: from})
	}
	return out
}

func (b *backend) Delete(label, id string) error { return b.reg.Delete(label, id) }

func (b *backend) Move(ctx context.Context, label, id, newLabel string) error {
	_, err := b.reg.Move(ctx, label, id, newLabel)
	return err
}

// fileSpec is the declarative on-disk shape. Runtime fields on
// workflows.Workflow are absent so contributors can paste registry
// exports unchanged.
type fileSpec struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Name        string `json:"name"`
	ShortName   string `json:"short_name"`
	Description string `json:"description"`
	Cron        string `json:"cron"`
	Prompt      string `json:"prompt"`
	// PromptPath, when set, loads the prompt from a companion file via the
	// gitops fetcher. See docs/GITOPS.md for the supported reference forms.
	PromptPath string            `json:"prompt_path"`
	Tasks      []taskSpec        `json:"tasks"`
	Model      string            `json:"model"`
	Size       string            `json:"size"`
	Trigger    workflows.Trigger `json:"trigger"`
	RunAs      string            `json:"run_as"`
	Skills     []string          `json:"skills"`
	Inputs     []workflows.Input `json:"inputs"`
	Items      *workflows.Items  `json:"items"`
	CreatedBy  string            `json:"created_by"`
	Enabled    *bool             `json:"enabled"`
}

// taskSpec is a task as a descriptor writes it; prompt_path loads its prompt like the workflow's own, run_path its script.
type taskSpec struct {
	workflows.Task
	PromptPath string `json:"prompt_path"`
	RunPath    string `json:"run_path"`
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
	var tasks []workflows.Task
	for i, t := range spec.Tasks {
		if pp := strings.TrimSpace(t.PromptPath); pp != "" {
			content, err := fetch(ctx, pp)
			if err != nil {
				return "", spec.ID, nil, fmt.Errorf("resolve tasks[%d].prompt_path %q: %w", i, pp, err)
			}
			t.Prompt = content
		}
		if rp := strings.TrimSpace(t.RunPath); rp != "" {
			content, err := fetch(ctx, rp)
			if err != nil {
				return "", spec.ID, nil, fmt.Errorf("resolve tasks[%d].run_path %q: %w", i, rp, err)
			}
			t.Run = content
		}
		tasks = append(tasks, t.Task)
	}
	upsert := func(ctx context.Context, sourceRef string) (bool, string, error) {
		// Preserve a UI-driven pause across reconciles: when the descriptor
		// doesn't pin `enabled` explicitly, fall back to the current registry
		// state (default true for first-time creates) instead of forcing
		// enabled=true on every sync.
		effective := true
		if spec.Enabled != nil {
			effective = *spec.Enabled
		} else if existing, ok := b.reg.Get(label, spec.ID); ok {
			effective = existing.Enabled
		}
		w, changed, err := b.reg.Upsert(ctx, workflows.UpsertSpec{
			ID:          spec.ID,
			Label:       label,
			Name:        spec.Name,
			ShortName:   spec.ShortName,
			Description: spec.Description,
			Cron:        spec.Cron,
			Prompt:      spec.Prompt,
			Tasks:       tasks,
			Model:       spec.Model,
			Size:        spec.Size,
			Trigger:     spec.Trigger,
			RunAs:       spec.RunAs,
			Skills:      spec.Skills,
			Inputs:      spec.Inputs,
			Items:       spec.Items,
			CreatedBy:   spec.CreatedBy,
			Enabled:     effective,
			Source:      SourceMarker,
			SourceRef:   sourceRef,
		})
		if err != nil {
			return false, "", err
		}
		warning := ""
		if cerr := b.reg.CheckService(w.ServiceName()); cerr != nil {
			warning = cerr.Error()
		}
		return changed, warning, nil
	}
	return label, spec.ID, upsert, nil
}
