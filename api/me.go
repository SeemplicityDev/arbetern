package api

import (
	"net/http"
	"os"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
)

func (a *API) handleMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := a.principalOf(r)
	if !ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"anonymous": true})
		return
	}
	ctx := r.Context()
	var roles []string
	for _, role := range []string{access.RoleAccessAdmin, access.RoleProjectAdmin, access.RoleConnectorAdmin, access.RoleStateViewer, access.RoleWorkflowAdmin, access.RoleDashboardAdmin, access.RoleSkillAdmin} {
		if a.access.HasRole(ctx, p, role) {
			roles = append(roles, role)
		}
	}
	use := a.access.MayUse(ctx, p)
	me := map[string]any{
		"anonymous": false, "kind": p.Kind, "id": p.ID, "email": p.Email, "name": p.Name, "groups": p.Groups,
		"may_use": use.Allow, "reason": use.Reason, "roles": roles, "access": a.access.Grant(ctx, p),
		"start": a.access.Startable(ctx, p),
	}
	if perms, ok := a.access.KeyPermissions(p); ok {
		me["api"] = perms.API
	}
	httpx.WriteJSON(w, http.StatusOK, me)
}

// Reads only the documents keyed to the identities this request authenticated as, so it takes no role.
func (a *API) handleContext(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := a.principalOf(r)
	if !ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"anonymous": true})
		return
	}
	profile, err := a.o.UserContext.Profile(r.Context(), []string{p.Email, p.ID})
	if err != nil {
		contextLogger.Warn("profile not read", emailAttr(redactEmail(p.Email)), logs.ErrAttr(err))
		http.Error(w, "failed to read your stored context", http.StatusBadGateway)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, profile)
}

func (a *API) handleSettings(w http.ResponseWriter, _ *http.Request) {
	headerTitle := os.Getenv("UI_HEADER")
	if headerTitle == "" {
		headerTitle = "arbetern"
	}
	httpx.WriteJSON(w, http.StatusOK, settingsAnswer{Header: headerTitle, Projects: a.o.Config.ProjectsEnabled, Subscriptions: a.o.Subscriptions != nil, Gateway: a.o.Gateway != nil, Version: buildVersion(), Desktop: a.desktopSettings()})
}
