package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/workflows"
)

func (h *GeneralHandler) workflowTools() []llm.Tool {
	if h.workflows == nil {
		return nil
	}
	return []llm.Tool{
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "list_workflows",
				Description: "List the workflows, returning their labels, ids, names, short names, cron schedules, patterns, and last-run timestamps. Covers every label unless 'label' narrows it.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"label":{"type":"string","description":"Only list workflows grouped under this label."}}}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "find_workflow",
				Description: "Find workflows by meaning: describe what the workflow does (for example 'posts the daily AWS cost to Slack') and get the closest matches with their labels and ids. Searches every label unless 'label' narrows it. Prefer it over list_workflows when the user refers to a workflow by purpose rather than by exact name or id.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"What the workflow does, in a few words."},"label":{"type":"string","description":"Only search workflows grouped under this label."}},"required":["query"]}`),
			},
		},
	}
}

// executeWorkflowTool dispatches the workflow-related LLM tool calls.
// Returns ("", false) when the tool name is not a workflow tool.
func (h *GeneralHandler) executeWorkflowTool(ctx context.Context, _, _, name, argsJSON string) (string, bool) {
	if h.workflows == nil {
		return "", false
	}
	switch name {
	case "find_workflow":
		var args struct {
			Query string `json:"query"`
			Label string `json:"label"`
		}
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
		if strings.TrimSpace(args.Query) == "" {
			return "Error: 'query' is required.", true
		}
		hits := h.findWorkflows(ctx, args.Label, args.Query)
		if len(hits) == 0 {
			return "No workflow matches that description. Use list_workflows to see them all.", true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Closest workflows for %q:\n", args.Query)
		for _, w := range hits {
			fmt.Fprintf(&b, "- %s — %s (label=%s, short=%s, pattern=%s, cron=%s)\n  %s\n  %s\n%s", w.ID, w.Name, w.Label, w.ShortName, w.Pattern(), w.Cron, w.Description, h.appURL+w.ViewURL(), definedIn(w))
		}
		return b.String(), true

	case "list_workflows":
		var args struct {
			Label string `json:"label"`
		}
		if strings.TrimSpace(argsJSON) != "" {
			if msg := unmarshalArgs(argsJSON, &args); msg != "" {
				return msg, true
			}
		}
		list := h.workflows.List(args.Label)
		if len(list) == 0 {
			return "No workflows are currently registered" + underLabel(args.Label) + ".", true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Workflows%s (%d):\n", underLabel(args.Label), len(list))
		for _, w := range list {
			lastRun := w.LastRun
			if lastRun == "" {
				lastRun = "pending"
			}
			fmt.Fprintf(&b, "- %s — %s (label=%s, short=%s, pattern=%s, cron=%s, last run %s)\n  %s\n%s", w.ID, w.Name, w.Label, w.ShortName, w.Pattern(), w.Cron, lastRun, h.appURL+w.ViewURL(), definedIn(w))
		}
		return b.String(), true
	}
	return "", false
}

func definedIn(w *workflows.Workflow) string {
	if w.SourceRef == "" {
		return ""
	}
	return "  defined in " + w.SourceRef + "\n"
}

func underLabel(label string) string {
	if label == "" {
		return ""
	}
	return " under label " + label
}

// findWorkflows ranks workflows against query, semantically when the catalog
// index is available and by substring otherwise. An empty label searches all.
func (h *GeneralHandler) findWorkflows(ctx context.Context, label, query string) []*workflows.Workflow {
	const limit = 5
	if h.catalog != nil && h.catalog.Enabled() {
		hits, err := h.catalog.Search(ctx, catalog.KindWorkflow, label, query, limit)
		if err == nil {
			out := make([]*workflows.Workflow, 0, len(hits))
			for _, hit := range hits {
				if w, ok := h.workflows.Get(hit.Label, hit.ID); ok {
					out = append(out, w)
				}
			}
			return out
		}
		catalogLogger.Warn("search by meaning failed, falling back to a text match", logs.KindAttr("workflow"), logs.ErrAttr(err))
	}
	var out []*workflows.Workflow
	for _, w := range h.workflows.List(label) {
		if textMatches(query, w.Name, w.ShortName, w.Description, w.Prompt) {
			out = append(out, w)
		}
		if len(out) == limit {
			break
		}
	}
	return out
}

// textMatches reports whether every word of query appears in one of fields.
func textMatches(query string, fields ...string) bool {
	hay := strings.ToLower(strings.Join(fields, "\n"))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(hay, word) {
			return false
		}
	}
	return true
}
