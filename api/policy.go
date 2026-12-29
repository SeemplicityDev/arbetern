package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
)

const (
	maxPolicyBytes = 1 << 20
	auditPageSize  = 500
)

func (a *API) admin(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	p, ok := a.caller(w, r)
	if ok && !a.access.HasRole(r.Context(), p, access.RoleAccessAdmin) {
		apiError(w, http.StatusForbidden, "access admins only")
		return p, false
	}
	return p, ok
}

func (a *API) handlePolicy(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admin(w, r); ok {
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, a.access.Policy())
	}
}

func (a *API) handleSetPolicy(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, ok := a.admin(w, r)
	if !ok {
		return
	}
	var next access.Policy
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPolicyBytes))
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&next) != nil {
		apiError(w, http.StatusBadRequest, "the policy is not valid JSON, or names a field that does not exist")
		return
	}
	saved, err := a.access.SetPolicy(r.Context(), next, p)
	switch {
	case errors.Is(err, access.ErrConflict):
		apiError(w, http.StatusConflict, "the policy changed since you loaded it; reload and apply your edit again")
	case errors.Is(err, access.ErrInvalid):
		apiError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, access.ErrForbidden):
		apiError(w, http.StatusForbidden, "access admins only")
	case err != nil:
		logger.Error("policy not saved", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not save the policy")
	default:
		a.auditDays.Invalidate(time.Now().UTC().Format(time.DateOnly))
		httpx.WriteJSON(w, http.StatusOK, saved)
	}
}

type catalogTool struct {
	Name        string `json:"name"`
	Integration string `json:"integration"`
	Write       bool   `json:"write,omitempty"`
	Confirm     bool   `json:"confirm,omitempty"`
}

func (a *API) handlePolicyCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admin(w, r); !ok {
		return
	}
	tools := []catalogTool{}
	for _, t := range a.toolbox.Catalog() {
		tools = append(tools, catalogTool{Name: t.Name, Integration: t.Policy.Integration, Write: t.Policy.Write, Confirm: t.Policy.Confirm})
	}
	if a.browser {
		tools = append(tools, catalogTool{Name: browser.Integration, Integration: browser.Integration, Write: true})
	}
	if a.downloads {
		tools = append(tools, catalogTool{Name: downloads.Integration, Integration: downloads.Integration})
	}
	out := map[string]any{"tools": tools, "labels": commands.CapabilityLabels()}
	ctx, cancel := context.WithTimeout(r.Context(), groupListWait)
	defer cancel()
	if groups, err := a.directory.Groups(ctx); err != nil {
		logger.Error("policy catalog not built", logs.ErrAttr(err))
	} else {
		out["groups"] = groups
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) handleAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admin(w, r); !ok {
		return
	}
	day := r.URL.Query().Get("day")
	if day == "" {
		day = time.Now().UTC().Format(time.DateOnly)
	}
	list, err := a.auditDays.Get(r.Context(), day)
	if err != nil {
		apiError(w, http.StatusBadRequest, "could not read the audit log for that day")
		return
	}
	if list == nil {
		list = []access.Entry{}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"day": day, "entries": list})
}
