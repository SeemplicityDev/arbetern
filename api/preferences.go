package api

import (
	"errors"
	"net/http"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/preferences"
)

func (a *API) registerPreferences(mux httpx.Router) {
	mux.HandleFunc("GET /api/me/preferences", a.handlePreferences)
	mux.HandleFunc("PATCH /api/me/preferences", a.handleSetPreferences)
}

func hasPreferences(w http.ResponseWriter, p access.Principal) bool {
	if p.Kind == access.Person && slackUserRe.MatchString(p.ID) {
		return true
	}
	apiError(w, http.StatusForbidden, "only people have preferences")
	return false
}

func (a *API) handlePreferences(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok || !hasPreferences(w, p) {
		return
	}
	pick, err := a.preferences.Console(r.Context(), p.ID)
	if err != nil {
		logger.Error("preferences not read", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read your preferences")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, pick)
}

func (a *API) handleSetPreferences(w http.ResponseWriter, r *http.Request) {
	p, ok := a.writer(w, r)
	if !ok || !hasPreferences(w, p) {
		return
	}
	var change preferences.Change
	if !readJSON(w, r, 1024, &change) {
		return
	}
	if change.Theme == nil && change.Mode == nil {
		apiError(w, http.StatusBadRequest, "the request changes nothing")
		return
	}
	pick, err := a.preferences.SetConsole(r.Context(), p.ID, change)
	var invalid *preferences.InvalidError
	switch {
	case errors.As(err, &invalid):
		apiError(w, http.StatusBadRequest, invalid.Error())
	case err != nil:
		logger.Error("preferences not saved", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not save your preferences")
	default:
		httpx.WriteJSON(w, http.StatusOK, pick)
	}
}
