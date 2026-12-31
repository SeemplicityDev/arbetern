package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/inbox"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/live"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxPresenceBytes = 512
	maxNoticeText    = 140
	maxJoinsKept     = 4096
	stateSpeaking    = "speaking"
	stateApproving   = "approving"
)

type presenceRequest struct {
	State string `json:"state"`
}

type rosterPerson struct {
	ID     string    `json:"id"`
	Name   string    `json:"name,omitempty"`
	Role   string    `json:"role"`
	Client string    `json:"client"`
	State  string    `json:"state"`
	Since  time.Time `json:"since"`
}

type rosterAnswer struct {
	People []rosterPerson `json:"people"`
}

// liveSession is a session as its stream sends it: the record without the harness, which a page reads once.
type liveSession struct {
	sessionView
	Harness    *sessions.Harness `json:"harness,omitempty"`
	HasHarness bool              `json:"has_harness"`
}

// joinLog remembers who was already recorded as having joined a session, so a reconnect is not a second join.
type joinLog struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

func (j *joinLog) first(key string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.seen[key]; ok {
		return false
	}
	if j.seen == nil || len(j.seen) >= maxJoinsKept {
		j.seen = map[string]struct{}{}
	}
	j.seen[key] = struct{}{}
	return true
}

func (a *API) registerLive(mux httpx.Router) {
	mux.HandleFunc("GET /api/sessions/{id}/stream", a.handleSessionStream)
	mux.HandleFunc("POST /api/sessions/{id}/presence", a.handlePresence)
	mux.HandleFunc("GET /api/me/stream", a.handleInboxStream)
}

// othersHarness drops what the planner wrote about the opener and the text of skills, whose audience a viewer may not be in.
func othersHarness(h *sessions.Harness) *sessions.Harness {
	if h == nil {
		return nil
	}
	out := *h
	out.Context, out.Brief = "", ""
	out.Skills = make([]sessions.Skill, len(h.Skills))
	for i, k := range h.Skills {
		out.Skills[i] = sessions.Skill{ID: k.ID, Name: k.Name, Description: k.Description}
	}
	return &out
}

func (a *API) viewOf(s *sessions.Session, st sessions.Standing) sessionView {
	open := s.State.Open() && s.ClosingAt.IsZero()
	if !st.Whole {
		shown := *s
		shown.Harness = othersHarness(s.Harness)
		s = &shown
	}
	v := sessionView{
		Session: s, Role: st.Role, MayAsk: st.MayAsk && open && !a.ctrl.Spent(s),
		MayShare: open && st.Role == sessions.RoleOpener && s.Kind == sessions.KindConsole && s.Opener.Kind == access.Person && !s.NoShare,
	}
	if st.See && !st.Missing.Empty() {
		v.Missing = &st.Missing
	}
	return v
}

func (a *API) roster(ctx context.Context, s *sessions.Session, people []live.Presence, pending []sessions.Confirmation) rosterAnswer {
	out := rosterAnswer{People: make([]rosterPerson, 0, len(people))}
	for _, who := range people {
		row := rosterPerson{ID: who.ID, Name: who.Name, Role: sessions.RoleViewer, Client: who.Client, State: who.State, Since: who.Since}
		if who.ID == s.Opener.ID {
			row.Role = sessions.RoleOpener
		} else if p, err := a.access.Principal(ctx, who.ID); err == nil {
			if role := a.standingOf(ctx, p, s).Role; role != "" {
				row.Role = role
			}
		}
		for _, q := range pending {
			if q.Speaker == who.ID {
				row.State = stateApproving
			}
		}
		if row.State != stateApproving && s.Turn != nil && s.Turn.Speaker.ID == who.ID {
			row.State = stateSpeaking
		}
		out.People = append(out.People, row)
	}
	return out
}

func (a *API) handleSessionStream(w http.ResponseWriter, r *http.Request) {
	p, s, st, ok := a.seat(w, r)
	if !ok {
		return
	}
	client := live.ClientBrowser
	if a.deviceOf(r) != "" {
		client = live.ClientDesktop
	}
	stream, err := live.Open(w, r)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "this connection cannot stream")
		return
	}
	if s.Kind == sessions.KindConsole && st.Role != sessions.RoleOpener && a.joins.first(s.ID+"\x00"+p.ID) {
		a.audit.Record(access.Entry{Kind: access.AuditJoin, Session: s.ID, Principal: p.ID, Device: a.deviceOf(r), Allowed: true, Detail: "joined as " + roleName(st.Role)})
	}
	ctx := r.Context()
	err = a.rooms.Serve(ctx, stream, s.ID, live.Viewer{
		Person: p, Client: client, After: max(live.Cursor(r, 0), 0),
		Allowed: func(ctx context.Context, cur *sessions.Session) bool { return a.standingOf(ctx, p, cur).See },
		View: func(cur *sessions.Session) any {
			return liveSession{sessionView: a.viewOf(cur, a.standingOf(ctx, p, cur)), HasHarness: cur.Harness != nil}
		},
		Roster: func(cur *sessions.Session, people []live.Presence, pending []sessions.Confirmation) any {
			return a.roster(ctx, cur, people, pending)
		},
	})
	if errors.Is(err, live.ErrFull) {
		_ = stream.Send(live.Bye(live.ByeFull))
	}
}

func roleName(role string) string {
	if role == "" {
		return "state viewer"
	}
	return role
}

func (a *API) handlePresence(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, s, _, ok := a.seat(w, r)
	if !ok {
		return
	}
	var in presenceRequest
	if !readJSON(w, r, maxPresenceBytes, &in) {
		return
	}
	switch in.State {
	case live.PresenceHere, live.PresenceAway, live.PresenceDrafting:
	default:
		apiError(w, http.StatusBadRequest, "state must be here, away or drafting")
		return
	}
	client := live.ClientBrowser
	if a.deviceOf(r) != "" {
		client = live.ClientDesktop
	}
	a.rooms.SetPresence(s.ID, p, client, in.State)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleInboxStream(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok {
		return
	}
	if p.Kind != access.Person || !slackUserRe.MatchString(p.ID) {
		apiError(w, http.StatusForbidden, "only people have notices")
		return
	}
	stream, err := live.Open(w, r)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "this connection cannot stream")
		return
	}
	if err := live.ServeInbox(r.Context(), stream, a.inbox, p.ID, live.Cursor(r, -1), live.Config{Stop: a.ctrl.Draining()}); err != nil && r.Context().Err() == nil {
		logger.Warn("a person's notices could not be read", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
	}
}

func (a *API) notify(ctx context.Context, person string, n inbox.Notice) {
	if a.inbox == nil || !slackUserRe.MatchString(person) {
		return
	}
	if _, err := a.inbox.Add(ctx, person, n); err != nil {
		logger.Warn("a notice could not be stored", logs.UserAttr(person), logs.ErrAttr(err))
	}
}

func noticeText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > maxNoticeText {
		return string(r[:maxNoticeText]) + "…"
	}
	return text
}

func (a *API) watchConsole() {
	h := a.ctrl.Hooks(sessions.KindConsole)
	event := h.Event
	h.Event = func(ctx context.Context, s *sessions.Session, e sessions.Event) {
		if event != nil {
			event(ctx, s, e)
		}
		if e.Type == sessions.EventTurnStarted {
			a.dropUnseated(ctx, s)
			return
		}
		if e.Type != sessions.EventTurnEnded {
			return
		}
		text := ""
		if !e.Withheld {
			text = noticeText(e.Text)
		}
		a.notify(ctx, s.Speaker().ID, inbox.Notice{Kind: inbox.KindAnswered, Session: s.ID, Title: s.Title, Text: text})
	}
	h.Ask = func(ctx context.Context, s *sessions.Session, q sessions.Confirmation) {
		a.notify(ctx, q.Speaker, inbox.Notice{Kind: inbox.KindApproval, Session: s.ID, Title: s.Title, Text: q.Tool})
	}
	a.ctrl.Register(sessions.KindConsole, h)
}
