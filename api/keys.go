package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
)

const maxKeyBytes = 64 << 10

type keysAnswer struct {
	Keys  []access.APIKey  `json:"keys"`
	Areas []access.KeyArea `json:"areas"`
}

type keyRequest struct {
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Enabled     *bool                 `json:"enabled"`
	Permissions access.KeyPermissions `json:"permissions"`
}

type createdKey struct {
	Key   access.APIKey `json:"key"`
	Token string        `json:"token"`
}

func (a *API) registerKeys(mux httpx.Router) {
	mux.HandleFunc("GET /api/access/keys", a.handleKeys)
	mux.HandleFunc("POST /api/access/keys", a.handleCreateKey)
	mux.HandleFunc("GET /api/access/keys/{id}", a.handleKey)
	mux.HandleFunc("PATCH /api/access/keys/{id}", a.handleUpdateKey)
	mux.HandleFunc("DELETE /api/access/keys/{id}", a.handleDeleteKey)
}

func (a *API) keyAdmin(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return access.Principal{}, false
	}
	return a.admin(w, r)
}

func readKeyBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxKeyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apiError(w, http.StatusBadRequest, "the body is not valid JSON, or names a field that does not exist")
		return false
	}
	return true
}

func keyError(w http.ResponseWriter, by access.Principal, action string, err error) {
	switch {
	case errors.Is(err, access.ErrKeyNotFound):
		apiError(w, http.StatusNotFound, "no such API key")
	case errors.Is(err, access.ErrKeyNameTaken):
		apiError(w, http.StatusConflict, "another API key already has that name")
	case errors.Is(err, access.ErrKeyRejected):
		apiError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, access.ErrKeyForbidden):
		apiError(w, http.StatusForbidden, "access admins only")
	default:
		logger.Error("API key change failed", logs.OperationAttr(action), logs.PrincipalAttr(by.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not "+action)
	}
}

func (a *API) handleKeys(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.keyAdmin(w, r); ok {
		httpx.WriteJSON(w, http.StatusOK, keysAnswer{Keys: a.access.Keys(), Areas: access.KeyAreas()})
	}
}

func (a *API) handleKey(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.keyAdmin(w, r); !ok {
		return
	}
	k, ok := a.access.Key(r.PathValue("id"))
	if !ok {
		apiError(w, http.StatusNotFound, "no such API key")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, k)
}

func (a *API) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	by, ok := a.keyAdmin(w, r)
	if !ok {
		return
	}
	var in keyRequest
	if !readKeyBody(w, r, &in) {
		return
	}
	draft := access.APIKey{Name: in.Name, Description: in.Description, Enabled: in.Enabled == nil || *in.Enabled, Permissions: in.Permissions}
	k, token, err := a.access.CreateKey(r.Context(), draft, by)
	if err != nil {
		keyError(w, by, "create the API key", err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, createdKey{Key: k, Token: token})
}

func (a *API) handleUpdateKey(w http.ResponseWriter, r *http.Request) {
	by, ok := a.keyAdmin(w, r)
	if !ok {
		return
	}
	var patch access.KeyPatch
	if !readKeyBody(w, r, &patch) {
		return
	}
	k, err := a.access.UpdateKey(r.Context(), r.PathValue("id"), patch, by)
	if err != nil {
		keyError(w, by, "change the API key", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, k)
}

func (a *API) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	by, ok := a.keyAdmin(w, r)
	if !ok {
		return
	}
	if err := a.access.DeleteKey(r.Context(), r.PathValue("id"), by); err != nil {
		keyError(w, by, "delete the API key", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
