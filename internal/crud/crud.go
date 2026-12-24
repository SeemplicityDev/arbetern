// Package crud holds what the workflows and dashboards registries share: the
// REST list/get/delete verbs with their GitOps 403 gate, the run_as and skills
// rules, and moving an item to another label. Per-package extras (POST
// /<id>/run, PATCH) are wired in via Spec.Custom.
package crud

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/store"
)

// Spec parameterises Mount with entity-specific behaviour. All callbacks
// are required except Fetch, Create, Custom, Authorize and Visible.
type Spec struct {
	// Kind is the singular noun used in console URL paths and error
	// messages (e.g. "workflow" → /<label>/workflow/<id>).
	Kind string
	// KindPlural is the API base segment (e.g. "workflows" → /api/workflows).
	KindPlural string

	// Fetch, when set, runs before a request looks an item up and caches one that another replica has just stored.
	Fetch func(ctx context.Context, label, id string)
	// Get returns the entity (any JSON-marshalable shape) and its GitOps
	// source marker. src == "gitops" triggers the 403 gate on DELETE.
	Get func(label, id string) (entity any, src string, ok bool)
	// List returns the JSON-marshalable list payload of what req may see, filtered when label != "".
	List func(req *http.Request, label string) any
	// Delete removes the entity after the GitOps gate has passed.
	Delete func(label, id string) error
	// Create, when set, answers POST on the collection, which Authorize is asked about with an empty label and id.
	Create func(w http.ResponseWriter, req *http.Request)

	// Custom is invoked for sub-resources (e.g. /<id>/run) and for verbs
	// other than GET/DELETE on the bare /<label>/<id> path. Return true
	// once the response has been written; false to fall through to the
	// built-in 404/405.
	Custom func(w http.ResponseWriter, req *http.Request, label, id string, subpath []string) bool

	// Authorize gates every request that changes state or starts a run and
	// receives the label and id of the item addressed. A nil Authorize allows everything.
	Authorize func(req *http.Request, label, id string) bool

	// Visible, when set, refuses every request on an item its caller may not see.
	Visible func(req *http.Request, label, id string) bool
}

// writes reports whether the method changes state or starts work.
func writes(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// permit applies the same-origin check and the Spec authorizer to a
// state-changing request, writing the rejection itself when it fails.
func (spec Spec) permit(w http.ResponseWriter, req *http.Request, label, id string) bool {
	if !writes(req.Method) {
		return true
	}
	if err := httpx.CheckSameOrigin(req); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return false
	}
	if spec.Authorize != nil && !spec.Authorize(req, label, id) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

// Mount wires the API routes:
//
//	GET    /api/<plural>                   → List (optional ?label=)
//	POST   /api/<plural>                   → Spec.Create
//	GET    /api/<plural>/<label>/<id>      → Get
//	DELETE /api/<plural>/<label>/<id>      → Delete (403 if src == "gitops")
//	*      /api/<plural>/<label>/<id>/...  → Spec.Custom
func Mount(apiMux httpx.Router, spec Spec) {
	apiMux.HandleFunc("/api/"+spec.KindPlural, func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet:
			httpx.WriteJSON(w, http.StatusOK, spec.List(req, LabelParam(req.URL.Query())))
		case req.Method == http.MethodPost && spec.Create != nil:
			if spec.permit(w, req, "", "") {
				spec.Create(w, req)
			}
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	apiMux.HandleFunc("/api/"+spec.KindPlural+"/", func(w http.ResponseWriter, req *http.Request) {
		handleAPIItem(spec, w, req)
	})
}

// LabelParam reads the label filter of a query.
func LabelParam(q url.Values) string { return q.Get("label") }

// ViewPath is the management-console page that renders one entity.
func ViewPath(kind, label, id string) string {
	return "/ui/" + label + "/" + kind + "/" + id
}

// MaxSkills caps the skills one item may pin.
const MaxSkills = 16

var serviceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,126}$`)

// NormalizeRun trims and validates run_as and the pinned skill ids of an item.
func NormalizeRun(runAs string, skills []string) (string, []string, error) {
	runAs = strings.TrimSpace(runAs)
	if runAs != "" && !serviceRe.MatchString(runAs) {
		return "", nil, fmt.Errorf("invalid run_as %q: a service name is lowercase letters, digits and . _ : / -", runAs)
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range skills {
		id = strings.TrimSpace(id)
		if !store.IDRe.MatchString(id) {
			return "", nil, fmt.Errorf("invalid skill id %q", id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) > MaxSkills {
		return "", nil, fmt.Errorf("at most %d skills may be pinned, got %d", MaxSkills, len(out))
	}
	return runAs, out, nil
}

// EffectiveService is the service an item runs as: run_as, else its label.
func EffectiveService(runAs, label string) string {
	if runAs != "" {
		return runAs
	}
	return label
}

func handleAPIItem(spec Spec, w http.ResponseWriter, req *http.Request) {
	trimmed := strings.TrimPrefix(req.URL.Path, "/api/"+spec.KindPlural+"/")
	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		http.Error(w, "usage: /api/"+spec.KindPlural+"/<label>/<id>", http.StatusBadRequest)
		return
	}
	label, id := parts[0], parts[1]
	if !store.LabelRe.MatchString(label) || !store.IDRe.MatchString(id) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	sub := parts[2:]
	if spec.Fetch != nil {
		spec.Fetch(req.Context(), label, id)
	}
	if spec.Visible != nil && !spec.Visible(req, label, id) {
		http.Error(w, "this "+spec.Kind+" is shown only to the viewers it names", http.StatusForbidden)
		return
	}
	if !spec.permit(w, req, label, id) {
		return
	}

	// Sub-resources (e.g. /<id>/run) always go through Custom.
	if len(sub) > 0 {
		if spec.Custom != nil && spec.Custom(w, req, label, id, sub) {
			return
		}
		http.NotFound(w, req)
		return
	}

	// Bare /<label>/<id>: built-in GET/DELETE, everything else via Custom.
	switch req.Method {
	case http.MethodGet:
		entity, _, ok := spec.Get(label, id)
		if !ok {
			http.NotFound(w, req)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, entity)
	case http.MethodDelete:
		if _, src, ok := spec.Get(label, id); ok && src == "gitops" {
			http.Error(w, spec.Kind+" is managed via GitOps and cannot be deleted from the UI; remove the file from the source repo instead", http.StatusForbidden)
			return
		}
		if err := spec.Delete(label, id); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		if spec.Custom != nil && spec.Custom(w, req, label, id, sub) {
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// One picks the item an id names across labels; an id held under several labels is an error naming them.
func One[T any](kind, id string, matches []T, labelOf func(T) string) (T, error) {
	var zero T
	switch len(matches) {
	case 0:
		return zero, fmt.Errorf("%s %q not found", kind, id)
	case 1:
		return matches[0], nil
	}
	labels := make([]string, len(matches))
	for i, m := range matches {
		labels[i] = labelOf(m)
	}
	return zero, fmt.Errorf("%s id %q exists under %d labels (%s): pass the label to choose one", kind, id, len(labels), strings.Join(labels, ", "))
}
