package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/instructions"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxComposerBytes = 64 << 10
	maxPolicyBytes   = 1 << 20
	auditPageSize    = 500
	groupListWait    = 5 * time.Second
)

func apiError(w http.ResponseWriter, status int, msg string) {
	httpx.WriteJSON(w, status, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || json.Unmarshal(body, v) != nil {
		apiError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func (rt *runtime) caller(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	p, ok := rt.principalOf(r)
	if !ok {
		apiError(w, http.StatusUnauthorized, "sign in to use this")
	}
	return p, ok
}

func (rt *runtime) writer(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return access.Principal{}, false
	}
	return rt.caller(w, r)
}

type sessionView struct {
	*sessions.Session
	TokenHash string `json:"token_hash,omitempty"`
	// Role is what the caller is in the session: opener, collaborator or viewer; empty for a state viewer looking in.
	Role     string `json:"role,omitempty"`
	MayAsk   bool   `json:"may_ask"`
	MayShare bool   `json:"may_share"`
	// Missing is what the caller's access lacks to send requests, when the share list makes them a collaborator.
	Missing *access.Grant `json:"missing,omitempty"`
}

func (rt *runtime) session(w http.ResponseWriter, r *http.Request) (access.Principal, *sessions.Session, bool) {
	p, s, _, ok := rt.seat(w, r)
	return p, s, ok
}

// seat reads the session a request names and what its caller may do there; it answers the request itself when they may not see it.
func (rt *runtime) seat(w http.ResponseWriter, r *http.Request) (access.Principal, *sessions.Session, standing, bool) {
	p, ok := rt.caller(w, r)
	if !ok {
		return p, nil, standing{}, false
	}
	s, err := rt.ctrl.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, sessions.ErrNotFound) {
		apiError(w, http.StatusNotFound, "no such session")
		return p, nil, standing{}, false
	}
	if err != nil {
		log.Printf("[api] session %s: %v", r.PathValue("id"), err)
		apiError(w, http.StatusBadGateway, "could not read the session")
		return p, nil, standing{}, false
	}
	st := rt.standingOf(r.Context(), p, s)
	switch {
	case st.see:
		return p, s, st, true
	case !grantEmpty(st.missing):
		refuseMissing(w, "You cannot open this session", st.missing)
	default:
		apiError(w, http.StatusNotFound, "no such session")
	}
	return p, nil, standing{}, false
}

func (rt *runtime) registerAPI(mux httpx.Router) {
	rt.sessionLists = newDayCache(sessionListTTL, rt.listSessions)
	rt.auditDays = newDayCache(auditTodayTTL, func(ctx context.Context, day string) ([]access.Entry, error) {
		return rt.audit.Read(ctx, day, auditPageSize)
	})
	mux.HandleFunc("GET /api/me", rt.handleMe)
	mux.HandleFunc("GET /api/me/confirmations", rt.handleAskedOfMe)
	mux.HandleFunc("GET /api/sessions", rt.handleSessions)
	mux.HandleFunc("POST /api/sessions", rt.handleCompose)
	mux.HandleFunc("GET /api/models", rt.handleModels)
	mux.HandleFunc("GET /api/sessions/{id}", rt.handleSession)
	mux.HandleFunc("GET /api/sessions/{id}/events", rt.handleSessionEvents)
	mux.HandleFunc("GET /api/sessions/{id}/inference", rt.handleSessionInference)
	mux.HandleFunc("POST /api/sessions/{id}/prompts", rt.handleCompose)
	mux.HandleFunc("DELETE /api/sessions/{id}/prompts/{key}", rt.handleWithdraw)
	mux.HandleFunc("GET /api/sessions/{id}/share", rt.handleShare)
	mux.HandleFunc("PUT /api/sessions/{id}/share", rt.handleSetShare)
	mux.HandleFunc("GET /api/directory", rt.handleDirectory)
	mux.HandleFunc("GET /api/directory/names", rt.handleDirectoryNames)
	mux.HandleFunc("POST /api/sessions/{id}/stop", rt.handleSessionStop)
	mux.HandleFunc("GET /api/sessions/{id}/confirmations", rt.handleConfirmations)
	mux.HandleFunc("POST /api/sessions/{id}/confirmations/{confirmation}", rt.handleConfirmation)
	mux.HandleFunc("GET /api/instructions", rt.handleInstructions)
	mux.HandleFunc("GET /api/access/policy", rt.handlePolicy)
	mux.HandleFunc("PUT /api/access/policy", rt.handleSetPolicy)
	mux.HandleFunc("GET /api/access/catalog", rt.handlePolicyCatalog)
	mux.HandleFunc("GET /api/access/audit", rt.handleAudit)
	rt.registerKeyAPI(mux)
	rt.registerLiveAPI(mux)
	rt.registerPreferencesAPI(mux)
}

func (rt *runtime) handleMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := rt.principalOf(r)
	if !ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"anonymous": true})
		return
	}
	ctx := r.Context()
	var roles []string
	for _, role := range []string{access.RoleAccessAdmin, access.RoleProjectAdmin, access.RoleConnectorAdmin, access.RoleStateViewer, access.RoleWorkflowAdmin, access.RoleDashboardAdmin, access.RoleSkillAdmin} {
		if rt.access.HasRole(ctx, p, role) {
			roles = append(roles, role)
		}
	}
	use := rt.access.MayUse(ctx, p)
	me := map[string]any{
		"anonymous": false, "kind": p.Kind, "id": p.ID, "email": p.Email, "name": p.Name, "groups": p.Groups,
		"may_use": use.Allow, "reason": use.Reason, "roles": roles, "access": rt.access.Grant(ctx, p),
		"start": rt.access.Startable(ctx, p),
	}
	if perms, ok := rt.access.KeyPermissions(p); ok {
		me["api"] = perms.API
	}
	httpx.WriteJSON(w, http.StatusOK, me)
}

func (rt *runtime) handleSessions(w http.ResponseWriter, r *http.Request) {
	p, ok := rt.caller(w, r)
	if !ok {
		return
	}
	list, err := rt.sessionLists.Get(r.Context(), r.URL.Query().Get("day"))
	if err != nil {
		apiError(w, http.StatusBadRequest, "could not list sessions")
		return
	}
	ctx := r.Context()
	all := rt.access.HasRole(ctx, p, access.RoleStateViewer)
	out, shared := []sessions.Summary{}, []sessions.Summary{}
	for _, s := range list {
		mine := s.Opener == p.ID
		switch {
		case !mine && s.Kind == sessions.KindConsole && rt.shareRole(ctx, p, s.Share) != "":
			shared = append(shared, s)
		case all || mine:
			out = append(out, s)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, sessionsAnswer{Sessions: out, Shared: shared})
}

func (rt *runtime) listSessions(ctx context.Context, day string) ([]sessions.Summary, error) {
	if day == "" {
		return rt.ctrl.ListOpen(ctx)
	}
	return rt.ctrl.ListEnded(ctx, day)
}

func (rt *runtime) handleSession(w http.ResponseWriter, r *http.Request) {
	if _, s, st, ok := rt.seat(w, r); ok {
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, rt.viewOf(s, st))
	}
}

func (rt *runtime) handleSessionEvents(w http.ResponseWriter, r *http.Request) {
	_, s, ok := rt.session(w, r)
	if !ok {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	events, err := rt.ctrl.Events(r.Context(), s.ID, max(after, 0))
	if err != nil {
		apiError(w, http.StatusBadGateway, "could not read the session's events")
		return
	}
	if events == nil {
		events = []sessions.Event{}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"state": s.State, "events": events})
}

func (rt *runtime) handleSessionInference(w http.ResponseWriter, r *http.Request) {
	p, s, ok := rt.session(w, r)
	if !ok {
		return
	}
	// Planner input carries the opener's earlier requests from other conversations, so the session's other viewers do not get it.
	if s.Opener.ID != p.ID && !rt.access.HasRole(r.Context(), p, access.RoleStateViewer) {
		apiError(w, http.StatusForbidden, "only the person who opened the session and state viewers see how its requests were prepared")
		return
	}
	list, err := rt.ctrl.Inferences(r.Context(), s.ID)
	if err != nil {
		apiError(w, http.StatusBadGateway, "could not read how the session's requests were prepared")
		return
	}
	if list == nil {
		list = []sessions.Inference{}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"inference": list})
}

func consoleTitle(prompt string) string {
	const most = 80
	title := strings.Join(strings.Fields(prompt), " ")
	if len(title) <= most {
		return title
	}
	return strings.TrimRight(text.TruncatePlain(title, most-len(text.Ellipsis)), " ") + text.Ellipsis
}

func (rt *runtime) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := rt.caller(w, r); !ok {
		return
	}
	lineup := rt.models.Lineup()
	out := modelsAnswer{Models: make([]modelOption, len(lineup))}
	for i, m := range lineup {
		out.Models[i] = modelOption{ID: m.ID, Name: m.Name}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (rt *runtime) handleCompose(w http.ResponseWriter, r *http.Request) {
	p, ok := rt.writer(w, r)
	if !ok {
		return
	}
	var in composeRequest
	if !readJSON(w, r, maxComposerBytes, &in) {
		return
	}
	text, model := strings.TrimSpace(in.Text), strings.TrimSpace(in.Model)
	if text == "" {
		apiError(w, http.StatusBadRequest, "text is required")
		return
	}
	if _, offered := rt.models.Find(model); model != "" && !offered {
		apiError(w, http.StatusBadRequest, "no such model: pick one of /api/models, or leave it out")
		return
	}
	turn, err := store.NewID()
	if err != nil {
		apiError(w, http.StatusInternalServerError, "could not start the request")
		return
	}
	key, existing := "console:"+p.ID+":"+turn, false
	if id := r.PathValue("id"); id != "" {
		s, err := rt.ctrl.Get(r.Context(), id)
		if err != nil || s.Kind != sessions.KindConsole {
			apiError(w, http.StatusNotFound, "no such session")
			return
		}
		st := rt.standingOf(r.Context(), p, s)
		switch {
		case !st.see && grantEmpty(st.missing):
			apiError(w, http.StatusNotFound, "no such session")
			return
		case !st.mayAsk && !grantEmpty(st.missing):
			refuseMissing(w, "You cannot send this session a request", st.missing)
			return
		case !st.mayAsk:
			apiError(w, http.StatusForbidden, "you can watch this session, but only its opener and collaborators send it requests")
			return
		}
		if model != "" {
			apiError(w, http.StatusBadRequest, "a session keeps the model it started on")
			return
		}
		key, existing = s.Key, true
	}
	out, err := rt.entry.Submit(r.Context(), entry.Ask{
		Kind: sessions.KindConsole, Source: origin.Chat, Key: key, PromptKey: "console:" + turn, Speaker: p, Text: text,
		Title: consoleTitle(text), Model: model, Existing: existing,
	})
	switch {
	case errors.Is(err, sessions.ErrClosed):
		apiError(w, http.StatusConflict, "this session takes no more requests: start a new one")
	case errors.Is(err, sessions.ErrCapacity):
		apiError(w, http.StatusTooManyRequests, err.Error())
	case err != nil && out.Session == nil && strings.Contains(err.Error(), "not allowed"):
		apiError(w, http.StatusForbidden, err.Error())
	case err != nil:
		log.Printf("[api] compose for %s: %v", p.ID, err)
		apiError(w, http.StatusBadGateway, "could not start the request")
	default:
		rt.sessionLists.Invalidate("")
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"session": out.Session.ID, "prompt": "console:" + turn, "opened": out.Opened})
	}
}

func (rt *runtime) handleSessionStop(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, s, ok := rt.session(w, r)
	if !ok {
		return
	}
	if p.ID != s.Opener.ID && (s.Turn == nil || s.Turn.Speaker.ID != p.ID) {
		apiError(w, http.StatusForbidden, "only the person who asked can stop this")
		return
	}
	stopping, err := rt.ctrl.Stop(r.Context(), s.ID)
	if err != nil {
		apiError(w, http.StatusBadGateway, "could not stop the session")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"stopping": stopping})
}

func (rt *runtime) handleConfirmations(w http.ResponseWriter, r *http.Request) {
	_, s, ok := rt.session(w, r)
	if !ok {
		return
	}
	pending, err := rt.ctrl.Pending(r.Context(), s.ID)
	if err != nil {
		apiError(w, http.StatusBadGateway, "could not read the session's confirmations")
		return
	}
	if pending == nil {
		pending = []sessions.Confirmation{}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"confirmations": pending})
}

// askedOfMe is a write that waits for the caller's answer; the session's title and kind are given only to a caller who may open it.
type askedOfMe struct {
	sessions.Confirmation
	SessionTitle string        `json:"session_title,omitempty"`
	SessionKind  sessions.Kind `json:"session_kind,omitempty"`
}

type askedOfMeAnswer struct {
	Confirmations []askedOfMe `json:"confirmations"`
}

func (rt *runtime) handleAskedOfMe(w http.ResponseWriter, r *http.Request) {
	p, ok := rt.caller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	waiting, err := rt.ctrl.Waiting(ctx, p.ID)
	if err != nil {
		log.Printf("[api] confirmations waiting for %s: %v", p.ID, err)
		apiError(w, http.StatusBadGateway, "could not read the writes that wait for your answer")
		return
	}
	out := askedOfMeAnswer{Confirmations: []askedOfMe{}}
	for _, q := range waiting {
		s, err := rt.ctrl.Get(ctx, q.Session)
		if err != nil {
			if !errors.Is(err, sessions.ErrNotFound) {
				log.Printf("[api] session %s of a waiting confirmation: %v", q.Session, err)
			}
			continue
		}
		st := rt.standingOf(ctx, p, s)
		if s.Kind == sessions.KindConsole && !st.mayAsk {
			continue
		}
		asked := askedOfMe{Confirmation: q}
		if st.see {
			asked.SessionTitle, asked.SessionKind = s.Title, s.Kind
		}
		out.Confirmations = append(out.Confirmations, asked)
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (rt *runtime) handleConfirmation(w http.ResponseWriter, r *http.Request) {
	p, ok := rt.writer(w, r)
	if !ok {
		return
	}
	var in struct {
		Approve bool `json:"approve"`
	}
	if !readJSON(w, r, 1024, &in) {
		return
	}
	if s, err := rt.ctrl.Get(r.Context(), r.PathValue("id")); err == nil && s.Kind == sessions.KindConsole {
		if st := rt.standingOf(r.Context(), p, s); !st.mayAsk {
			if st.see {
				apiError(w, http.StatusForbidden, "you can watch this session, but only its opener and collaborators answer for their requests")
			} else {
				apiError(w, http.StatusNotFound, "no such confirmation")
			}
			return
		}
	}
	q, err := rt.ctrl.Answer(r.Context(), r.PathValue("id"), r.PathValue("confirmation"), p, in.Approve)
	switch {
	case errors.Is(err, sessions.ErrNotFound):
		apiError(w, http.StatusNotFound, "no such confirmation")
	case errors.Is(err, sessions.ErrNotYours):
		apiError(w, http.StatusForbidden, "only the person who asked may answer")
	case err != nil:
		apiError(w, http.StatusBadGateway, "could not record the answer")
	default:
		httpx.WriteJSON(w, http.StatusOK, q)
	}
}

type instructionBlock struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

type instructionsAnswer struct {
	Blocks []instructionBlock `json:"blocks"`
	Output map[string]string  `json:"output"`
}

func (rt *runtime) handleInstructions(w http.ResponseWriter, _ *http.Request) {
	out := instructionsAnswer{Output: map[string]string{}}
	for _, b := range instructions.Blocks() {
		out.Blocks = append(out.Blocks, instructionBlock{ID: b.ID, Title: b.Title, Body: b.Body})
	}
	for _, dest := range []origin.Source{origin.Slack, origin.Chat, origin.Workflow, origin.Dashboard, origin.Project} {
		out.Output[string(dest)] = instructions.Output(dest)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (rt *runtime) admin(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	p, ok := rt.caller(w, r)
	if ok && !rt.access.HasRole(r.Context(), p, access.RoleAccessAdmin) {
		apiError(w, http.StatusForbidden, "access admins only")
		return p, false
	}
	return p, ok
}

func (rt *runtime) handlePolicy(w http.ResponseWriter, r *http.Request) {
	if _, ok := rt.admin(w, r); ok {
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, rt.access.Policy())
	}
}

func (rt *runtime) handleSetPolicy(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, ok := rt.admin(w, r)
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
	saved, err := rt.access.SetPolicy(r.Context(), next, p)
	switch {
	case errors.Is(err, access.ErrConflict):
		apiError(w, http.StatusConflict, "the policy changed since you loaded it; reload and apply your edit again")
	case errors.Is(err, access.ErrInvalid):
		apiError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, access.ErrForbidden):
		apiError(w, http.StatusForbidden, "access admins only")
	case err != nil:
		log.Printf("[api] policy save by %s: %v", p.ID, err)
		apiError(w, http.StatusBadGateway, "could not save the policy")
	default:
		rt.auditDays.Invalidate(time.Now().UTC().Format(time.DateOnly))
		httpx.WriteJSON(w, http.StatusOK, saved)
	}
}

type catalogTool struct {
	Name        string `json:"name"`
	Integration string `json:"integration"`
	Write       bool   `json:"write,omitempty"`
	Confirm     bool   `json:"confirm,omitempty"`
}

func (rt *runtime) handlePolicyCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := rt.admin(w, r); !ok {
		return
	}
	tools := []catalogTool{}
	for _, t := range rt.catalog.box.Catalog() {
		tools = append(tools, catalogTool{Name: t.Name, Integration: t.Policy.Integration, Write: t.Policy.Write, Confirm: t.Policy.Confirm})
	}
	if rt.browser {
		tools = append(tools, catalogTool{Name: browser.Integration, Integration: browser.Integration, Write: true})
	}
	if rt.downloads {
		tools = append(tools, catalogTool{Name: downloads.Integration, Integration: downloads.Integration})
	}
	out := map[string]any{"tools": tools, "labels": commands.CapabilityLabels()}
	ctx, cancel := context.WithTimeout(r.Context(), groupListWait)
	defer cancel()
	if groups, err := rt.directory.Groups(ctx); err != nil {
		log.Printf("[api] policy catalog: %v", err)
	} else {
		out["groups"] = groups
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (rt *runtime) handleAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := rt.admin(w, r); !ok {
		return
	}
	day := r.URL.Query().Get("day")
	if day == "" {
		day = time.Now().UTC().Format(time.DateOnly)
	}
	list, err := rt.auditDays.Get(r.Context(), day)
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
