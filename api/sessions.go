package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/instructions"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxComposerBytes = 64 << 10
	groupListWait    = 5 * time.Second
)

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

func (a *API) session(w http.ResponseWriter, r *http.Request) (access.Principal, *sessions.Session, bool) {
	p, s, _, ok := a.seat(w, r)
	return p, s, ok
}

// seat reads the session a request names and what its caller may do there; it answers the request itself when they may not see it.
func (a *API) seat(w http.ResponseWriter, r *http.Request) (access.Principal, *sessions.Session, sessions.Standing, bool) {
	p, ok := a.caller(w, r)
	if !ok {
		return p, nil, sessions.Standing{}, false
	}
	s, err := a.ctrl.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, sessions.ErrNotFound) {
		apiError(w, http.StatusNotFound, "no such session")
		return p, nil, sessions.Standing{}, false
	}
	if err != nil {
		logger.Error("session not read", logs.SessionAttr(r.PathValue("id")), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read the session")
		return p, nil, sessions.Standing{}, false
	}
	st := a.standingOf(r.Context(), p, s)
	switch {
	case st.See:
		return p, s, st, true
	case !st.Missing.Empty():
		refuseMissing(w, "You cannot open this session", st.Missing)
	default:
		apiError(w, http.StatusNotFound, "no such session")
	}
	return p, nil, sessions.Standing{}, false
}

func (a *API) registerRoutes(mux httpx.Router) {
	a.sessionLists = newDayCache(sessionListTTL, a.listSessions)
	a.auditDays = newDayCache(auditTodayTTL, func(ctx context.Context, day string) ([]access.Entry, error) {
		return a.audit.Read(ctx, day, auditPageSize)
	})
	mux.HandleFunc("GET /api/me", a.handleMe)
	mux.HandleFunc("GET /api/me/confirmations", a.handleAskedOfMe)
	mux.HandleFunc("GET /api/sessions", a.handleSessions)
	mux.HandleFunc("POST /api/sessions", a.handleCompose)
	mux.HandleFunc("GET /api/models", a.handleModels)
	mux.HandleFunc("GET /api/sessions/{id}", a.handleSession)
	mux.HandleFunc("GET /api/sessions/{id}/events", a.handleSessionEvents)
	mux.HandleFunc("GET /api/sessions/{id}/inference", a.handleSessionInference)
	mux.HandleFunc("GET /api/sessions/{id}/attachments/{name}", a.handleAttachment)
	mux.HandleFunc("POST /api/sessions/{id}/prompts", a.handleCompose)
	mux.HandleFunc("DELETE /api/sessions/{id}/prompts/{key}", a.handleWithdraw)
	mux.HandleFunc("GET /api/sessions/{id}/share", a.handleShare)
	mux.HandleFunc("PUT /api/sessions/{id}/share", a.handleSetShare)
	mux.HandleFunc("GET /api/directory", a.handleDirectory)
	mux.HandleFunc("GET /api/directory/names", a.handleDirectoryNames)
	mux.HandleFunc("POST /api/sessions/{id}/stop", a.handleSessionStop)
	mux.HandleFunc("GET /api/sessions/{id}/confirmations", a.handleConfirmations)
	mux.HandleFunc("POST /api/sessions/{id}/confirmations/{confirmation}", a.handleConfirmation)
	mux.HandleFunc("GET /api/instructions", a.handleInstructions)
	mux.HandleFunc("GET /api/access/policy", a.handlePolicy)
	mux.HandleFunc("PUT /api/access/policy", a.handleSetPolicy)
	mux.HandleFunc("GET /api/access/catalog", a.handlePolicyCatalog)
	mux.HandleFunc("GET /api/access/audit", a.handleAudit)
	a.registerKeys(mux)
	a.registerLive(mux)
	a.registerPreferences(mux)
	a.registerContext(mux)
	a.registerSubscriptions(mux)
	a.registerGateway(mux)
}

func (a *API) handleSessions(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok {
		return
	}
	list, err := a.sessionLists.Get(r.Context(), r.URL.Query().Get("day"))
	if err != nil {
		apiError(w, http.StatusBadRequest, "could not list sessions")
		return
	}
	ctx := r.Context()
	all := a.access.HasRole(ctx, p, access.RoleStateViewer)
	out, shared := []sessions.Summary{}, []sessions.Summary{}
	for _, s := range list {
		mine := s.Opener == p.ID
		switch {
		case !mine && s.Kind == sessions.KindConsole && sessions.SharedAs(ctx, a.access, p, s.Share) != "":
			shared = append(shared, s)
		case all || mine:
			out = append(out, s)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, sessionsAnswer{Sessions: out, Shared: shared})
}

func (a *API) listSessions(ctx context.Context, day string) ([]sessions.Summary, error) {
	if day == "" {
		return a.ctrl.ListOpen(ctx)
	}
	return a.ctrl.ListEnded(ctx, day)
}

func (a *API) handleSession(w http.ResponseWriter, r *http.Request) {
	if _, s, st, ok := a.seat(w, r); ok {
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, a.viewOf(s, st))
	}
}

func (a *API) handleSessionEvents(w http.ResponseWriter, r *http.Request) {
	_, s, ok := a.session(w, r)
	if !ok {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	events, err := a.ctrl.Events(r.Context(), s.ID, max(after, 0))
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

func (a *API) handleSessionInference(w http.ResponseWriter, r *http.Request) {
	p, s, ok := a.session(w, r)
	if !ok {
		return
	}
	// Planner input carries the opener's earlier requests from other conversations, so the session's other viewers do not get it.
	if s.Opener.ID != p.ID && !a.access.HasRole(r.Context(), p, access.RoleStateViewer) {
		apiError(w, http.StatusForbidden, "only the person who opened the session and state viewers see how its requests were prepared")
		return
	}
	list, err := a.ctrl.Inferences(r.Context(), s.ID)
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

func (a *API) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.caller(w, r); !ok {
		return
	}
	lineup := a.models.Lineup()
	out := modelsAnswer{Models: make([]modelOption, len(lineup))}
	for i, m := range lineup {
		out.Models[i] = modelOption{ID: m.ID, Name: m.Name}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) handleCompose(w http.ResponseWriter, r *http.Request) {
	p, ok := a.writer(w, r)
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
	if _, offered := a.models.Find(model); model != "" && !offered {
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
		s, err := a.ctrl.Get(r.Context(), id)
		if err != nil || s.Kind != sessions.KindConsole {
			apiError(w, http.StatusNotFound, "no such session")
			return
		}
		st := a.standingOf(r.Context(), p, s)
		switch {
		case !st.See && st.Missing.Empty():
			apiError(w, http.StatusNotFound, "no such session")
			return
		case !st.MayAsk && !st.Missing.Empty():
			refuseMissing(w, "You cannot send this session a request", st.Missing)
			return
		case !st.MayAsk:
			apiError(w, http.StatusForbidden, "you can watch this session, but only its opener and collaborators send it requests")
			return
		}
		if model != "" || len(in.Skills) > 0 {
			apiError(w, http.StatusBadRequest, "a session keeps the model and the skills it started with")
			return
		}
		key, existing = s.Key, true
	}
	out, err := a.entry.Submit(r.Context(), entry.Ask{
		Kind: sessions.KindConsole, Source: origin.Chat, Key: key, PromptKey: "console:" + turn, Speaker: p, Text: text,
		Title: consoleTitle(text), Model: model, Skills: in.Skills, Existing: existing,
	})
	switch {
	case errors.Is(err, entry.ErrSkills):
		apiError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, sessions.ErrClosed):
		apiError(w, http.StatusConflict, "this session takes no more requests: start a new one")
	case errors.Is(err, sessions.ErrCapacity):
		apiError(w, http.StatusTooManyRequests, err.Error())
	case err != nil && out.Session == nil && strings.Contains(err.Error(), "not allowed"):
		apiError(w, http.StatusForbidden, err.Error())
	case err != nil:
		logger.Error("a console request could not be submitted", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not start the request")
	default:
		a.sessionLists.Invalidate("")
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"session": out.Session.ID, "prompt": "console:" + turn, "opened": out.Opened})
	}
}

func (a *API) handleSessionStop(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, s, ok := a.session(w, r)
	if !ok {
		return
	}
	if p.ID != s.Opener.ID && (s.Turn == nil || s.Turn.Speaker.ID != p.ID) {
		apiError(w, http.StatusForbidden, "only the person who asked can stop this")
		return
	}
	stopping, err := a.ctrl.Stop(r.Context(), s.ID)
	if err != nil {
		apiError(w, http.StatusBadGateway, "could not stop the session")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"stopping": stopping})
}

func (a *API) handleConfirmations(w http.ResponseWriter, r *http.Request) {
	_, s, ok := a.session(w, r)
	if !ok {
		return
	}
	pending, err := a.ctrl.Pending(r.Context(), s.ID)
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

func (a *API) handleAskedOfMe(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	waiting, err := a.ctrl.Waiting(ctx, p.ID)
	if err != nil {
		logger.Warn("waiting confirmations could not be listed", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read the writes that wait for your answer")
		return
	}
	out := askedOfMeAnswer{Confirmations: []askedOfMe{}}
	for _, q := range waiting {
		s, err := a.ctrl.Get(ctx, q.Session)
		if err != nil {
			if !errors.Is(err, sessions.ErrNotFound) {
				logger.Warn("the session of a waiting confirmation could not be read", logs.SessionAttr(q.Session), logs.ErrAttr(err))
			}
			continue
		}
		st := a.standingOf(ctx, p, s)
		if s.Kind == sessions.KindConsole && !st.MayAsk {
			continue
		}
		asked := askedOfMe{Confirmation: q}
		if st.See {
			asked.SessionTitle, asked.SessionKind = s.Title, s.Kind
		}
		out.Confirmations = append(out.Confirmations, asked)
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) handleConfirmation(w http.ResponseWriter, r *http.Request) {
	p, ok := a.writer(w, r)
	if !ok {
		return
	}
	var in struct {
		Approve bool `json:"approve"`
	}
	if !readJSON(w, r, 1024, &in) {
		return
	}
	if s, err := a.ctrl.Get(r.Context(), r.PathValue("id")); err == nil && s.Kind == sessions.KindConsole {
		if st := a.standingOf(r.Context(), p, s); !st.MayAsk {
			if st.See {
				apiError(w, http.StatusForbidden, "you can watch this session, but only its opener and collaborators answer for their requests")
			} else {
				apiError(w, http.StatusNotFound, "no such confirmation")
			}
			return
		}
	}
	q, err := a.ctrl.Answer(r.Context(), r.PathValue("id"), r.PathValue("confirmation"), p, in.Approve)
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

func (a *API) handleInstructions(w http.ResponseWriter, _ *http.Request) {
	out := instructionsAnswer{Output: map[string]string{}}
	for _, b := range instructions.Blocks() {
		out.Blocks = append(out.Blocks, instructionBlock{ID: b.ID, Title: b.Title, Body: b.Body})
	}
	for _, dest := range []origin.Source{origin.Slack, origin.Chat, origin.Workflow, origin.Dashboard, origin.Project} {
		out.Output[string(dest)] = instructions.Output(dest)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
