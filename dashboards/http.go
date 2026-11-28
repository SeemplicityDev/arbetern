package dashboards

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/httpx"
)

// RegisterRoutes mounts the dashboards API; authorize gates every request that changes state or starts a run.
//
//	GET    /api/dashboards                      → list (optional ?label=)
//	GET    /api/dashboards/<label>/<id>         → latest stored JSON
//	DELETE /api/dashboards/<label>/<id>         → delete
//	PATCH  /api/dashboards/<label>/<id>         → move to a new label / set run_as and skills of a prompt dashboard
//	POST   /api/dashboards/<label>/<id>/render  → render a prompt instance
func (r *Registry) RegisterRoutes(apiMux *http.ServeMux, authorize func(req *http.Request, label, id string) bool) {
	crud.Mount(apiMux, crud.Spec{
		Kind:       "dashboard",
		KindPlural: "dashboards",
		Get: func(label, id string) (any, string, bool) {
			d, ok := r.Get(label, id)
			if !ok {
				return nil, "", false
			}
			return d, d.Source, true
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

// handleCustom dispatches dashboard-specific verbs. crud.Mount has already
// validated label/id and stripped the `/api/dashboards/<label>/<id>` prefix
// into subpath.
func (r *Registry) handleCustom(w http.ResponseWriter, req *http.Request, label, id string, subpath []string) bool {
	// /<label>/<id>/render — render a prompt template into a per-input instance.
	if len(subpath) == 1 && subpath[0] == "render" {
		if req.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return true
		}
		r.handleRender(w, req, label, id)
		return true
	}
	if len(subpath) == 0 && (req.Method == http.MethodPatch || req.Method == http.MethodPut) {
		r.handleUpdate(w, req, label, id)
		return true
	}
	return false
}

const maxUpdateBytes = 16 << 10

type updateRequest struct {
	Label  *string   `json:"label"`
	RunAs  *string   `json:"run_as"`
	Skills *[]string `json:"skills"`
}

func (r *Registry) handleUpdate(w http.ResponseWriter, req *http.Request, label, id string) {
	existing, ok := r.Get(label, id)
	if !ok {
		http.NotFound(w, req)
		return
	}
	var body updateRequest
	req.Body = http.MaxBytesReader(w, req.Body, maxUpdateBytes)
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return
	}
	newLabel := label
	if body.Label != nil {
		newLabel = strings.TrimSpace(*body.Label)
	}
	if existing.Source == "gitops" {
		msg := "dashboard is managed via GitOps and cannot be edited from the UI; edit the file in the source repo instead"
		if newLabel != label {
			msg = crud.GitOpsLabelNote("dashboard")
		}
		http.Error(w, msg, http.StatusForbidden)
		return
	}
	opts := UpdateOpts{RunAs: body.RunAs, Skills: body.Skills}
	edits := opts.RunAs != nil || opts.Skills != nil
	if body.Label != nil && newLabel == label && !edits {
		httpx.WriteJSON(w, http.StatusOK, existing)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 30*time.Second)
	defer cancel()
	var moved *Dashboard
	if newLabel != label {
		if err := crud.CheckLabel(newLabel); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := r.checkMovable(existing); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		probe := *existing
		probe.Label = newLabel
		if edits {
			if err := applyUpdate(&probe, opts); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		// The move itself changes the service only of a prompt dashboard without run_as; other edits are checked as Update checks them.
		if probe.Kind == KindPrompt && (probe.RunAs == "" || edits) {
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
		if !edits {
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

// maxRenderBytes bounds a dashboard render payload, which is a small map of
// template inputs.
const maxRenderBytes = 64 << 10

type renderRequest struct {
	Inputs   map[string]string `json:"inputs"`
	Interval string            `json:"interval"`
}

// handleRender renders a prompt template into an instance and returns 202 with
// the instance's view URL. The LLM render runs in the instance's runner
// goroutine (started by RenderInstance); the client polls the instance until
// Markdown appears — the same fire-and-forget model as the workflow "run now"
// button.
func (r *Registry) handleRender(w http.ResponseWriter, req *http.Request, label, id string) {
	var body renderRequest
	if req.Body != nil {
		req.Body = http.MaxBytesReader(w, req.Body, maxRenderBytes)
		dec := json.NewDecoder(req.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil && err.Error() != "EOF" {
			http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	inputs := make(map[string]string, len(body.Inputs))
	for k, v := range body.Inputs {
		inputs[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}

	ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
	defer cancel()
	inst, err := r.RenderInstance(ctx, label, id, inputs, body.Interval)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{
		"accepted": true,
		"label":    label,
		"id":       inst.ID,
		"view_url": inst.ViewURL(),
		"message":  "render queued; poll the instance until markdown appears",
	})
}
