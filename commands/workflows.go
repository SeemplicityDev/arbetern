package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/internal/crud"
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
				Name:        "call_workflow",
				Description: "Run another workflow once, synchronously, by id or short_name. Use this to compose workflows: a parent workflow can farm sub-tasks out to more specialised child workflows (the 'flow of deployments' pattern). Returns the child workflow's final result text so the caller can chain reasoning on top of it. Does not affect the child's own schedule.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"label":{"type":"string","description":"Label the target workflow is grouped under. Only needed when two labels hold the same id or short_name."},
						"id":{"type":"string","description":"Workflow id (16-hex from the view URL) OR the short_name. Use list_workflows to discover."}
					},
					"required":["id"]
				}`),
			},
		},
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
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "create_workflow",
				Description: "Create a scheduled or event-triggered workflow under a label. Each run is one session of the workflow's service principal (run_as, or the label when run_as is empty), so prompts can use whatever that service is granted: Jira search, GitHub PR creation, Slack posting (post_slack_message), etc. Four execution patterns are supported:\n\n  - Monoflow: supply `prompt` only.\n  - Flow of subflows: supply `tasks` (ordered list of {name, prompt}). The tasks run one after another in the same session, so each sees the answers before it.\n  - Flow of deployments: write a `prompt` that uses `call_workflow` against already-registered child workflows.\n  - Event-triggered: set `trigger.type` to 'on_success' or 'on_failure' and `trigger.ref` to '<label>/<id>' of the upstream workflow. Cron is ignored.\n\nScheduled workflows fire on a `cron` expression in UTC. Use scheduled monoflow when the user says 'every N minutes', 'poll X and do Y', 'daily at HH:MM UTC'. Use tasks for multi-step recurring processes. Use event triggers when something should happen 'after workflow X succeeds / fails'. Returns the id, short_name, and view URL which you MUST include in your reply.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"label":{"type":"string","description":"Free-form grouping the workflow is filed under (lowercase letters, digits and hyphens). It is also the service the workflow runs as unless run_as is set."},
						"run_as":{"type":"string","description":"Service principal the workflow runs as. Omit to run as the service named like the label."},
						"skills":{"type":"array","items":{"type":"string"},"description":"Ids of skills to pin into every run."},
						"name":{"type":"string","description":"Human title of the workflow."},
						"short_name":{"type":"string","description":"Short slug shown on the workflow card (lowercase, hyphenated, <=24 chars)."},
						"description":{"type":"string","description":"One-sentence summary."},
						"cron":{"type":"string","description":"Standard 5-field UTC cron expression for scheduled workflows. Examples: '0 5 * * *' = daily at 05:00 UTC, '*/15 * * * *' = every 15 minutes, '0 18 * * 1-4' = Mon-Thu at 18:00 UTC, '0 5 * * 0-4' = Sun-Thu at 05:00 UTC (skip Fri/Sat), '0 9,17 * * 1-5' = weekdays at 09:00 and 17:00 UTC. Descriptors '@every 1h', '@daily', '@hourly' also accepted. Default '@every 5m' when omitted. Ignored for event-triggered or manual workflows. Cron-driven workflows automatically catch up missed runs on server restart so daily reports are not lost across deploys."},
						"prompt":{"type":"string","description":"Monoflow prompt. Required unless 'tasks' is provided. Must be complete and self-contained (include channel IDs, project keys, repos, labels, assignees)."},
						"tasks":{"type":"array","description":"Ordered multi-step task list (flow-of-subflows pattern). The tasks share one session, so each task sees the answers before it.","items":{"type":"object","properties":{"name":{"type":"string"},"prompt":{"type":"string"}},"required":["name","prompt"]}},
						"trigger":{"type":"object","description":"Execution trigger. Omit for schedule. Use {type:'on_success'|'on_failure', ref:'<label>/<id>'} for event-driven. Use {type:'manual'} to disable scheduled runs entirely.","properties":{"type":{"type":"string","enum":["schedule","on_success","on_failure","manual"]},"ref":{"type":"string"}}}
					},
					"required":["label","name","short_name"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "delete_workflow",
				Description: "Stop a workflow's background execution, remove its stored JSON, and make its view URL return 404. Requires the workflow id.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"id":{"type":"string","description":"Workflow id (the 16-hex segment from the view URL)."},
						"label":{"type":"string","description":"Label the workflow is grouped under. Only needed when two labels hold the same id."}
					},
					"required":["id"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "update_workflow",
				Description: "Edit an existing workflow. Only the fields you pass are changed; all others (including run history, id, created_at, and short_name) are preserved. Use this when the user asks to 'update', 'edit', 'change', 'tweak', 'amend', 'fix', or 'modify' a workflow's behaviour — for example changing the prompt to always post a Slack message, adjusting the cron schedule, pausing/resuming, switching trigger type, or rewriting the task list. The change takes effect on the next run. Requires the workflow id (discover via list_workflows if the user only gave a name). Returns the updated descriptor and its view URL.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"id":{"type":"string","description":"Workflow id (16-hex segment from the view URL). Required."},
						"label":{"type":"string","description":"Label the workflow is grouped under. Only needed when two labels hold the same id."},
						"run_as":{"type":"string","description":"Service principal the workflow runs as; an empty string means the service named like the label. Omit to leave unchanged."},
						"skills":{"type":"array","items":{"type":"string"},"description":"Replacement list of pinned skill ids. Omit to leave unchanged."},
						"name":{"type":"string","description":"New human title. Omit to leave unchanged."},
						"description":{"type":"string","description":"New one-sentence summary. Omit to leave unchanged."},
						"cron":{"type":"string","description":"New standard 5-field UTC cron expression (e.g. '0 5 * * *' for daily 05:00 UTC, '0 5 * * 0-4' for Sun-Thu 05:00 UTC, '*/15 * * * *' for every 15 minutes, '@every 1h' for every hour). Cannot be empty. Omit to leave unchanged."},
						"prompt":{"type":"string","description":"New monoflow prompt. Omit to leave unchanged. Pass an empty string ONLY if you are simultaneously providing a non-empty 'tasks' array."},
						"tasks":{"type":"array","description":"Replacement ordered task list. Omit to leave unchanged. Pass an empty array to switch the workflow to a prompt-only monoflow.","items":{"type":"object","properties":{"name":{"type":"string"},"prompt":{"type":"string"}},"required":["name","prompt"]}},
						"trigger":{"type":"object","description":"Replacement trigger. Omit to leave unchanged.","properties":{"type":{"type":"string","enum":["schedule","on_success","on_failure","manual"]},"ref":{"type":"string"}}},
						"enabled":{"type":"boolean","description":"Pause (false) or resume (true) the workflow. Omit to leave unchanged."}
					},
					"required":["id"]
				}`),
			},
		},
	}
}

// executeWorkflowTool dispatches the workflow-related LLM tool calls.
// Returns ("", false) when the tool name is not a workflow tool.
func (h *GeneralHandler) executeWorkflowTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	if h.workflows == nil {
		return "", false
	}
	switch name {
	case "create_workflow":
		if h.unattended {
			return "Error: an unattended run cannot create workflows.", true
		}
		var args struct {
			Label       string            `json:"label"`
			RunAs       string            `json:"run_as"`
			Skills      []string          `json:"skills"`
			Name        string            `json:"name"`
			ShortName   string            `json:"short_name"`
			Description string            `json:"description"`
			Cron        string            `json:"cron"`
			Prompt      string            `json:"prompt"`
			Tasks       []workflows.Task  `json:"tasks"`
			Trigger     workflows.Trigger `json:"trigger"`
		}
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
		if args.Label == "" {
			return "Error: 'label' is required.", true
		}
		if args.Name == "" {
			return "Error: 'name' is required.", true
		}
		if strings.TrimSpace(args.Prompt) == "" && len(args.Tasks) == 0 {
			return "Error: either 'prompt' or a non-empty 'tasks' list is required.", true
		}
		w, err := h.workflows.Create(ctx, workflows.CreateOpts{
			Label:       args.Label,
			RunAs:       args.RunAs,
			Skills:      args.Skills,
			CreatedBy:   userID,
			Name:        args.Name,
			ShortName:   args.ShortName,
			Description: args.Description,
			Cron:        args.Cron,
			Prompt:      args.Prompt,
			Tasks:       args.Tasks,
			Trigger:     args.Trigger,
		})
		if err != nil {
			return fmt.Sprintf("Error creating workflow: %v", err), true
		}
		log.Printf("[user=%s channel=%s] created workflow label=%s id=%s pattern=%s", userID, channelID, w.Label, w.ID, w.Pattern())
		url := h.appURL + w.ViewURL()
		return fmt.Sprintf("Created %s workflow %q (label=%s, id=%s, short=%s). View: %s", w.Pattern(), w.Name, w.Label, w.ID, w.ShortName, url), true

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
			fmt.Fprintf(&b, "- %s — %s (label=%s, short=%s, pattern=%s, cron=%s)\n  %s\n  %s\n", w.ID, w.Name, w.Label, w.ShortName, w.Pattern(), w.Cron, w.Description, h.appURL+w.ViewURL())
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
			fmt.Fprintf(&b, "- %s — %s (label=%s, short=%s, pattern=%s, cron=%s, last run %s)\n  %s\n", w.ID, w.Name, w.Label, w.ShortName, w.Pattern(), w.Cron, lastRun, h.appURL+w.ViewURL())
		}
		return b.String(), true

	case "delete_workflow":
		if h.unattended {
			return "Error: an unattended run cannot delete workflows.", true
		}
		var args struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		}
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
		if args.ID == "" {
			return "Error: 'id' is required.", true
		}
		w, err := h.workflows.Locate(args.Label, args.ID)
		if err != nil {
			return fmt.Sprintf("Error deleting workflow: %v", err), true
		}
		if err := h.workflows.Delete(w.Label, w.ID); err != nil {
			return fmt.Sprintf("Error deleting workflow: %v", err), true
		}
		log.Printf("[user=%s channel=%s] deleted workflow label=%s id=%s", userID, channelID, w.Label, w.ID)
		return fmt.Sprintf("Deleted workflow %s/%s.", w.Label, w.ID), true

	case "update_workflow":
		if h.unattended {
			return "Error: an unattended run cannot update workflows.", true
		}
		// Parse into a raw map first so we can tell which fields were
		// actually supplied by the model (as opposed to JSON zero values,
		// which we MUST NOT interpret as "clear this field").
		var raw map[string]json.RawMessage
		if msg := unmarshalArgs(argsJSON, &raw); msg != "" {
			return msg, true
		}
		idRaw, ok := raw["id"]
		if !ok {
			return "Error: 'id' is required.", true
		}
		var id string
		if err := json.Unmarshal(idRaw, &id); err != nil || id == "" {
			return "Error: 'id' must be a non-empty string.", true
		}
		var label string
		if v, ok := raw["label"]; ok {
			if err := json.Unmarshal(v, &label); err != nil {
				return fmt.Sprintf("Error: 'label' must be a string: %v", err), true
			}
		}
		var opts workflows.UpdateOpts
		if v, ok := raw["run_as"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Sprintf("Error: 'run_as' must be a string: %v", err), true
			}
			opts.RunAs = &s
		}
		if v, ok := raw["skills"]; ok {
			skills := []string{}
			if err := json.Unmarshal(v, &skills); err != nil {
				return fmt.Sprintf("Error: 'skills' must be an array of skill ids: %v", err), true
			}
			opts.Skills = &skills
		}
		if v, ok := raw["name"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Sprintf("Error: 'name' must be a string: %v", err), true
			}
			opts.Name = &s
		}
		if v, ok := raw["description"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Sprintf("Error: 'description' must be a string: %v", err), true
			}
			opts.Description = &s
		}
		if v, ok := raw["cron"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Sprintf("Error: 'cron' must be a string: %v", err), true
			}
			opts.Cron = &s
		}
		if v, ok := raw["prompt"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Sprintf("Error: 'prompt' must be a string: %v", err), true
			}
			opts.Prompt = &s
		}
		if v, ok := raw["tasks"]; ok {
			var tasks []workflows.Task
			if err := json.Unmarshal(v, &tasks); err != nil {
				return fmt.Sprintf("Error: 'tasks' must be an array of {name,prompt}: %v", err), true
			}
			opts.Tasks = &tasks
		}
		if v, ok := raw["trigger"]; ok {
			var trig workflows.Trigger
			if err := json.Unmarshal(v, &trig); err != nil {
				return fmt.Sprintf("Error: 'trigger' must be an object: %v", err), true
			}
			opts.Trigger = &trig
		}
		if v, ok := raw["enabled"]; ok {
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				return fmt.Sprintf("Error: 'enabled' must be a boolean: %v", err), true
			}
			opts.Enabled = &b
		}
		found, err := h.workflows.Locate(label, id)
		if err != nil {
			return fmt.Sprintf("Error updating workflow: %v", err), true
		}
		w, err := h.workflows.Update(ctx, found.Label, found.ID, opts)
		if err != nil {
			return fmt.Sprintf("Error updating workflow: %v", err), true
		}
		log.Printf("[user=%s channel=%s] updated workflow label=%s id=%s pattern=%s", userID, channelID, w.Label, w.ID, w.Pattern())
		url := h.appURL + w.ViewURL()
		return fmt.Sprintf("Updated workflow %q (id=%s, pattern=%s, cron=%s, enabled=%t). View: %s",
			w.Name, w.ID, w.Pattern(), w.Cron, w.Enabled, url), true

	case "call_workflow":
		var args struct {
			Label string `json:"label"`
			ID    string `json:"id"`
		}
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
		if args.ID == "" {
			return "Error: 'id' is required.", true
		}
		w, err := h.workflowByRef(args.Label, args.ID)
		if err != nil {
			return fmt.Sprintf("Error: %v.", err), true
		}
		out, err := h.workflows.RunOnce(ctx, w.Label, w.ID, "call_workflow")
		if err != nil {
			return fmt.Sprintf("Workflow %s/%s finished with error: %v\nResult:\n%s", w.Label, w.ID, err, out), true
		}
		return fmt.Sprintf("Workflow %s/%s (%q) completed.\nResult:\n%s", w.Label, w.ID, w.Name, out), true
	}
	return "", false
}

func (h *GeneralHandler) workflowByRef(label, ref string) (*workflows.Workflow, error) {
	w, err := h.workflows.Locate(label, ref)
	if err == nil {
		return w, nil
	}
	var named []*workflows.Workflow
	for _, cand := range h.workflows.List(label) {
		if cand.ShortName == ref {
			named = append(named, cand)
		}
	}
	if len(named) == 0 {
		return nil, err
	}
	return crud.One("workflow", ref, named, func(w *workflows.Workflow) string { return w.Label })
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
		log.Printf("[catalog] workflow search failed, falling back to text match: %v", err)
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
