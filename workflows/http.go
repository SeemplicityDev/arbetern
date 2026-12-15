package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/httpx"
)

// RegisterRoutes mounts the workflows API; authorize gates every request that changes state or starts a run.
//
//	GET    /api/workflows                    → list (optional ?label=)
//	GET    /api/workflows/<label>/<id>       → get
//	PATCH  /api/workflows/<label>/<id>       → partial update; a new "label" moves it
//	DELETE /api/workflows/<label>/<id>       → delete
//	POST   /api/workflows/<label>/<id>/run   → run now (returns 202)
func (r *Registry) RegisterRoutes(apiMux httpx.Router, authorize func(req *http.Request, label, id string) bool) {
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
		List: func(_ *http.Request, label string) any {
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
		// to see results in run history. runOnce still prevents concurrent
		// runs of the same workflow.
		var body runRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxRunBytes)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, "the body must be a JSON object, optionally with \"inputs\": {\"<name>\": \"<value>\"}", http.StatusBadRequest)
			return true
		}
		wf, ok := r.Get(label, id)
		if !ok {
			http.Error(w, fmt.Sprintf("workflow %s/%s not found", label, id), http.StatusNotFound)
			return true
		}
		if err := wf.checkGiven(body.Inputs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return true
		}
		if err := r.Trigger(req.Context(), label, id, "manual:api", body.Inputs); err != nil {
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

const maxRunBytes = 16 << 10

type runRequest struct {
	Inputs map[string]string `json:"inputs"`
}

// handleAPIUpdate applies a partial edit to a workflow from the UI. Body is a
// JSON object; only the keys actually present in the payload are treated as
// intentional edits, so a missing field means "unchanged" rather than "clear".
func (r *Registry) handleAPIUpdate(label, id string, w http.ResponseWriter, req *http.Request) {
	req.Body = http.MaxBytesReader(w, req.Body, maxUpdateBytes)
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(req.Body).Decode(&raw); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return
	}
	existing, ok := r.Get(label, id)
	if !ok {
		http.Error(w, fmt.Sprintf("workflow %s/%s not found", label, id), http.StatusNotFound)
		return
	}
	newLabel := label
	if v, ok := raw["label"]; ok {
		if err := json.Unmarshal(v, &newLabel); err != nil {
			http.Error(w, "'label' must be a string", http.StatusBadRequest)
			return
		}
		newLabel = strings.TrimSpace(newLabel)
		delete(raw, "label")
	}
	// Reject UI edits to gitops-managed workflows. Toggling enabled is the
	// only allowed mutation; everything else is reverted on the next reconcile.
	if existing.Source == "gitops" {
		if newLabel != label {
			http.Error(w, crud.GitOpsLabelNote("workflow"), http.StatusForbidden)
			return
		}
		if _, onlyEnabled := raw["enabled"]; !onlyEnabled || len(raw) != 1 {
			http.Error(w, "workflow is managed via GitOps and cannot be edited from the UI; edit the file in the source repo instead", http.StatusForbidden)
			return
		}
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
	var moved *Workflow
	if newLabel != label {
		if err := crud.CheckLabel(newLabel); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		probe := *existing
		probe.Label = newLabel
		if err := applyUpdate(&probe, opts); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// The move itself changes the service only of a workflow without run_as; other edits are checked as Update checks them.
		if probe.Enabled && (probe.RunAs == "" || len(raw) > 0) {
			if err := r.CheckService(probe.ServiceName()); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		var err error
		if moved, err = r.Move(ctx, label, id, newLabel); err != nil {
			http.Error(w, err.Error(), crud.MoveStatus(err))
			return
		}
		label = newLabel
		if len(raw) == 0 {
			httpx.WriteJSON(w, http.StatusOK, moved)
			return
		}
	}
	updated, err := r.Update(ctx, label, id, opts)
	if err != nil {
		if moved != nil {
			err = fmt.Errorf("moved to %s/%s, but the other changes were not saved: %w", label, id, err)
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}
