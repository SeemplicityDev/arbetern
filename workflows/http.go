package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/httpx"
)

// RegisterRoutes mounts the workflows API; authorize gates every request that changes state or starts a run.
//
//	GET    /api/workflows                    → list (optional ?label=)
//	GET    /api/workflows/<label>/<id>       → get
//	PATCH  /api/workflows/<label>/<id>       → partial update
//	DELETE /api/workflows/<label>/<id>       → delete
//	POST   /api/workflows/<label>/<id>/run   → run now (returns 202)
func (r *Registry) RegisterRoutes(apiMux *http.ServeMux, authorize func(req *http.Request, label, id string) bool) {
	crud.Mount(apiMux, crud.Spec{
		Kind:       "workflow",
		KindPlural: "workflows",
		Get: func(label, id string) (any, string, bool) {
			wf, ok := r.Get(label, id)
			if !ok {
				return nil, "", false
			}
			return wf, wf.Source, true
		},
		List: func(label string) any {
			return r.ListSummaries(label)
		},
		Delete: func(label, id string) error {
			return r.Delete(label, id)
		},
		Custom:    r.handleCustom,
		Authorize: authorize,
	})
}

// handleCustom dispatches workflow-specific verbs. crud.Mount has already
// validated label/id and stripped the `/api/workflows/<label>/<id>` prefix
// into subpath.
func (r *Registry) handleCustom(w http.ResponseWriter, req *http.Request, label, id string, subpath []string) bool {
	// /<label>/<id>/run — fire-and-forget manual trigger.
	if len(subpath) == 1 && subpath[0] == "run" {
		if req.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return true
		}
		// Queue the run and return 202 immediately. Workflow ticks routinely
		// run for several minutes (a session's model and tool calls, rate-limit
		// back-offs); blocking the HTTP response that long ties up the "Run
		// now" UI button and is usually killed by intermediate proxies before
		// the tick completes. The caller polls GET /api/workflows/<label>/<id>
		// to see results in run history. The per-workflow busy try-lock inside runOnce still
		// prevents concurrent runs of the same workflow.
		if err := r.Trigger(req.Context(), label, id, "manual:api"); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return true
		}
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{
			"accepted": true,
			"label":    label,
			"id":       id,
			"message":  "workflow run queued; poll the workflow until the run appears in its history",
		})
		return true
	}

	// Bare /<label>/<id> with PATCH/PUT — partial update.
	if len(subpath) == 0 && (req.Method == http.MethodPatch || req.Method == http.MethodPut) {
		r.handleAPIUpdate(label, id, w, req)
		return true
	}
	return false
}

// maxUpdateBytes bounds a workflow edit payload. A workflow carries a prompt
// and a task list, so it is larger than a typical form post but nowhere near
// unbounded.
const maxUpdateBytes = 256 << 10

// handleAPIUpdate applies a partial edit to a workflow from the UI. Body is a
// JSON object; only the keys actually present in the payload are treated as
// intentional edits, so a missing field means "unchanged" rather than "clear".
func (r *Registry) handleAPIUpdate(label, id string, w http.ResponseWriter, req *http.Request) {
	req.Body = http.MaxBytesReader(w, req.Body, maxUpdateBytes)
	// Reject UI edits to gitops-managed workflows. Toggling enabled is the
	// only allowed mutation; everything else is reverted on the next reconcile.
	if existing, ok := r.Get(label, id); ok && existing.Source == "gitops" {
		bodyBytes, _ := io.ReadAll(req.Body)
		_ = req.Body.Close()
		var peek map[string]json.RawMessage
		if err := json.Unmarshal(bodyBytes, &peek); err != nil {
			http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
			return
		}
		onlyEnabled := len(peek) > 0
		for k := range peek {
			if k != "enabled" {
				onlyEnabled = false
				break
			}
		}
		if !onlyEnabled {
			http.Error(w, "workflow is managed via GitOps and cannot be edited from the UI; edit the file in the source repo instead", http.StatusForbidden)
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}
	var raw map[string]json.RawMessage
	dec := json.NewDecoder(req.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return
	}
	var opts UpdateOpts
	if v, ok := raw["name"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			http.Error(w, "'name' must be a string", http.StatusBadRequest)
			return
		}
		opts.Name = &s
	}
	if v, ok := raw["description"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			http.Error(w, "'description' must be a string", http.StatusBadRequest)
			return
		}
		opts.Description = &s
	}
	if v, ok := raw["cron"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			http.Error(w, "'cron' must be a string (5-field cron expression in UTC, or '@every 1h' / '@daily' descriptor)", http.StatusBadRequest)
			return
		}
		opts.Cron = &s
	}
	if v, ok := raw["prompt"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			http.Error(w, "'prompt' must be a string", http.StatusBadRequest)
			return
		}
		opts.Prompt = &s
	}
	if v, ok := raw["tasks"]; ok {
		var tasks []Task
		if err := json.Unmarshal(v, &tasks); err != nil {
			http.Error(w, "'tasks' must be an array of {name,prompt}", http.StatusBadRequest)
			return
		}
		opts.Tasks = &tasks
	}
	if v, ok := raw["trigger"]; ok {
		var trig Trigger
		if err := json.Unmarshal(v, &trig); err != nil {
			http.Error(w, "'trigger' must be an object", http.StatusBadRequest)
			return
		}
		opts.Trigger = &trig
	}
	if v, ok := raw["enabled"]; ok {
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			http.Error(w, "'enabled' must be a boolean", http.StatusBadRequest)
			return
		}
		opts.Enabled = &b
	}
	if v, ok := raw["run_as"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			http.Error(w, "'run_as' must be a string (a service name, or empty to run as the label)", http.StatusBadRequest)
			return
		}
		opts.RunAs = &s
	}
	if v, ok := raw["skills"]; ok {
		skills := []string{}
		if err := json.Unmarshal(v, &skills); err != nil {
			http.Error(w, "'skills' must be an array of skill ids", http.StatusBadRequest)
			return
		}
		opts.Skills = &skills
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	updated, err := r.Update(ctx, label, id, opts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}
