package dashboards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/store"
)

// RegisterRoutes mounts the dashboards API; authorize gates every request that changes state or starts a run,
// and mayView decides whether a request's caller is one of the viewers a dashboard names.
//
//	GET    /api/dashboards                       → list (optional ?label=)
//	GET    /api/dashboards/<label>/<id>          → latest stored JSON
//	DELETE /api/dashboards/<label>/<id>          → delete
//	PATCH  /api/dashboards/<label>/<id>          → move to a new label / set run_as and skills of a prompt dashboard
//	POST   /api/dashboards/<label>/<id>/render   → render a prompt instance
//	POST   /api/dashboards/<label>/<id>/refresh  → sync now (returns 202)
func (r *Registry) RegisterRoutes(apiMux httpx.Router, authorize func(req *http.Request, label, id string) bool, mayView func(req *http.Request, viewers []string) bool) {
	shown := func(req *http.Request, d *Dashboard) bool {
		viewers := r.ViewersOf(d)
		return len(viewers) == 0 || (mayView != nil && mayView(req, viewers))
	}
	crud.Mount(apiMux, crud.Spec{
		Kind:       "dashboard",
		KindPlural: "dashboards",
		Fetch:      func(ctx context.Context, label, id string) { _, _ = r.docs.Find(ctx, store.Key(label, id)) },
		Get: func(label, id string) (any, string, bool) {
			d, ok := r.Get(label, id)
			if !ok {
				return nil, "", false
			}
			return d, d.Source, true
		},
		List: func(req *http.Request, label string) any {
			list := r.ListSummaries(label)
			return slices.DeleteFunc(list, func(d *Dashboard) bool { return !shown(req, d) })
		},
		Delete: func(label, id string) error {
			return r.Delete(label, id)
		},
		Custom:    r.handleCustom,
		Authorize: authorize,
		Visible: func(req *http.Request, label, id string) bool {
			d, ok := r.Get(label, id)
			return !ok || shown(req, d)
		},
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
	if len(subpath) == 1 && subpath[0] == "refresh" {
		if req.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return true
		}
		r.handleRefresh(w, req, label, id)
		return true
	}
	if len(subpath) == 0 && (req.Method == http.MethodPatch || req.Method == http.MethodPut) {
		r.handleUpdate(w, req, label, id)
		return true
	}
	return false
}

func (r *Registry) handleRefresh(w http.ResponseWriter, req *http.Request, label, id string) {
	err := r.Refresh(req.Context(), label, id)
	switch {
	case errors.Is(err, crud.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, crud.ErrBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{
			"accepted": true,
			"label":    label,
			"id":       id,
			"message":  "refresh started; poll the dashboard until its last_sync changes",
		})
	}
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
// the instance's view URL. The LLM render runs in the background on this
// replica (started by RenderInstance); the client polls the instance until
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
