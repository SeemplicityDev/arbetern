package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/inbox"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxShareBytes       = 16 << 10
	maxDirectoryQuery   = 80
	maxDirectoryGroups  = 8
	maxDirectoryNames   = 100
	maxDirectoryLookups = 8
	userSubject         = "user:"
	groupSubject        = "group:"
	emailSubject        = "email:"
	canNothing          = "none"
)

var (
	slackUserRe  = regexp.MustCompile(`^[UW][A-Z0-9]{2,23}$`)
	slackGroupRe = regexp.MustCompile(`^S[A-Z0-9]{2,23}$`)
)

type standing struct {
	see    bool
	role   string
	mayAsk bool
	// whole is set for the opener and for state viewers, who see what the session was told about its opener.
	whole   bool
	missing access.Grant
}

type shareInput struct {
	Subject string `json:"subject"`
	Role    string `json:"role"`
}

type shareRequest struct {
	Share []shareInput `json:"share"`
}

type shareView struct {
	sessions.ShareEntry
	// Can is what the person's own access lets them be in this session right now; empty for a group.
	Can     string        `json:"can,omitempty"`
	Missing *access.Grant `json:"missing,omitempty"`
}

type shareAnswer struct {
	Share []shareView `json:"share"`
}

type directoryPerson struct {
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Email   string `json:"email,omitempty"`
}

type directoryGroup struct {
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Handle  string `json:"handle,omitempty"`
	Members int    `json:"members"`
}

type directoryAnswer struct {
	People []directoryPerson `json:"people"`
	Groups []directoryGroup  `json:"groups"`
}

type namesAnswer struct {
	Names map[string]string `json:"names"`
}

type withdrawAnswer struct {
	Withdrawn bool `json:"withdrawn"`
}

type shareRefusal string

func (e shareRefusal) Error() string { return string(e) }

func grantEmpty(g access.Grant) bool { return len(g.Read) == 0 && len(g.Write) == 0 }

// lacking lists what have does not cover of what a session used: watching takes read on all of it, asking takes all of it.
func lacking(have, used access.Grant, watching bool) access.Grant {
	var out access.Grant
	if !watching {
		for _, i := range used.Write {
			if !have.Allows(i, access.Write) {
				out.Write = append(out.Write, i)
			}
		}
	}
	for _, i := range append(slices.Clone(used.Read), used.Write...) {
		if !have.Allows(i, access.Read) && !slices.Contains(out.Read, i) && !slices.Contains(out.Write, i) {
			out.Read = append(out.Read, i)
		}
	}
	slices.Sort(out.Read)
	slices.Sort(out.Write)
	return out
}

func missingText(m access.Grant) string {
	var parts []string
	for _, i := range m.Read {
		parts = append(parts, i+" (read)")
	}
	for _, i := range m.Write {
		parts = append(parts, i+" (write)")
	}
	return strings.Join(parts, ", ")
}

func (a *API) shareRole(ctx context.Context, p access.Principal, share []sessions.ShareEntry) string {
	if len(share) == 0 || p.Kind != access.Person {
		return ""
	}
	return sessions.ShareRole(share, func(subject string) bool { return a.access.InAudience(ctx, p, []string{subject}) })
}

func (a *API) standingOf(ctx context.Context, p access.Principal, s *sessions.Session) standing {
	if s.Opener.ID == p.ID {
		return standing{see: true, whole: true, role: sessions.RoleOpener, mayAsk: s.Kind == sessions.KindConsole}
	}
	observer := a.access.HasRole(ctx, p, access.RoleStateViewer)
	if s.Kind == sessions.KindConsole {
		st := standing{see: observer, whole: observer}
		role := a.shareRole(ctx, p, s.Share)
		if role == "" {
			return st
		}
		have := a.access.Grant(ctx, p)
		if m := lacking(have, s.Used, true); !grantEmpty(m) {
			st.missing = m
			return st
		}
		st.see, st.role = true, sessions.RoleViewer
		if role == sessions.RoleCollaborator {
			if st.missing = lacking(have, s.Used, false); grantEmpty(st.missing) {
				st.role, st.mayAsk = sessions.RoleCollaborator, true
			}
		}
		return st
	}
	if observer {
		return standing{see: true, whole: true}
	}
	if !a.mayView(ctx, p, s.Viewers) || !a.access.Grant(ctx, p).Covers(s.Used) {
		return standing{}
	}
	switch s.Kind {
	case sessions.KindThread:
		return standing{see: !strings.HasPrefix(s.Channel, "D") && a.access.InChannel(ctx, p, s.Channel)}
	case sessions.KindWorkflow, sessions.KindDashboard, sessions.KindProject:
		return standing{see: true}
	}
	return standing{}
}

func refuseMissing(w http.ResponseWriter, what string, m access.Grant) {
	httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
		"error":   fmt.Sprintf("%s: this session has used %s, which your access does not include", what, missingText(m)),
		"missing": m,
	})
}

func (a *API) shareViews(ctx context.Context, s *sessions.Session) []shareView {
	out := make([]shareView, 0, len(s.Share))
	for _, e := range s.Share {
		v := shareView{ShareEntry: e}
		if id, ok := strings.CutPrefix(e.Subject, userSubject); ok {
			v.Can = canNothing
			if who, err := a.access.Principal(ctx, id); err == nil && !who.External {
				have := a.access.Grant(ctx, who)
				watch, ask := lacking(have, s.Used, true), lacking(have, s.Used, false)
				switch {
				case !grantEmpty(watch):
					v.Missing = &watch
				case e.Role == sessions.RoleCollaborator && grantEmpty(ask):
					v.Can = sessions.RoleCollaborator
				case e.Role == sessions.RoleCollaborator:
					v.Can, v.Missing = sessions.RoleViewer, &ask
				default:
					v.Can = sessions.RoleViewer
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func (a *API) sharedGroup(ctx context.Context, id string) (slack.Group, bool) {
	ctx, cancel := context.WithTimeout(ctx, groupListWait)
	defer cancel()
	groups, err := a.directory.Groups(ctx)
	if err != nil {
		logger.Warn("the groups a session may be shared with could not be read", logs.ErrAttr(err))
		return slack.Group{}, false
	}
	i := slices.IndexFunc(groups, func(g slack.Group) bool { return g.ID == id })
	if i < 0 {
		return slack.Group{}, false
	}
	return groups[i], true
}

func groupLabel(g slack.Group) string {
	if g.Handle != "" {
		return "@" + g.Handle
	}
	return g.Name
}

func (a *API) shareEntryFor(ctx context.Context, s *sessions.Session, in shareInput, by access.Principal) (sessions.ShareEntry, error) {
	subject := strings.TrimSpace(in.Subject)
	if in.Role != sessions.RoleCollaborator && in.Role != sessions.RoleViewer {
		return sessions.ShareEntry{}, shareRefusal(fmt.Sprintf("%s: the role must be %s or %s", subject, sessions.RoleCollaborator, sessions.RoleViewer))
	}
	entry := sessions.ShareEntry{Role: in.Role, AddedBy: by.ID}
	if id, ok := strings.CutPrefix(subject, groupSubject); ok {
		g, found := a.sharedGroup(ctx, id)
		if !found {
			return entry, shareRefusal(subject + ": no such Slack user group in this workspace")
		}
		entry.Subject, entry.Label = groupSubject+g.ID, groupLabel(g)
		return entry, nil
	}
	var (
		who access.Principal
		err error
	)
	switch {
	case strings.HasPrefix(subject, emailSubject):
		who, err = a.access.PrincipalByEmail(ctx, strings.TrimPrefix(subject, emailSubject))
	case strings.HasPrefix(subject, userSubject) && slackUserRe.MatchString(strings.TrimPrefix(subject, userSubject)):
		who, err = a.access.Principal(ctx, strings.TrimPrefix(subject, userSubject))
	default:
		return entry, shareRefusal(fmt.Sprintf("%q: name a person as user:<Slack id> or email:<address>, or a Slack user group as group:<id>", subject))
	}
	name := cmp.Or(who.Name, who.Email, subject)
	switch {
	case err != nil || who.IsZero():
		return entry, shareRefusal(subject + ": no member of this workspace matches")
	case who.External:
		return entry, shareRefusal(name + " cannot be added: guests, bots and people outside this workspace cannot join a session")
	case who.ID == s.Opener.ID:
		return entry, shareRefusal(name + " opened this session and is in it already")
	case !a.access.MayUse(ctx, who).Allow:
		return entry, shareRefusal(name + " cannot be added: the access policy does not let them use the assistant")
	}
	if m := lacking(a.access.Grant(ctx, who), s.Used, true); !grantEmpty(m) {
		return entry, shareRefusal(fmt.Sprintf("%s cannot be added: the session has used %s, which their access does not include", name, missingText(m)))
	}
	entry.Subject, entry.Label = userSubject+who.ID, name
	return entry, nil
}

func (a *API) handleShare(w http.ResponseWriter, r *http.Request) {
	_, s, st, ok := a.seat(w, r)
	if !ok {
		return
	}
	if st.role != sessions.RoleOpener {
		apiError(w, http.StatusForbidden, "only the person who opened a session manages who it is shared with")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, shareAnswer{Share: a.shareViews(r.Context(), s)})
}

func (a *API) handleSetShare(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, s, st, ok := a.seat(w, r)
	if !ok {
		return
	}
	if st.role != sessions.RoleOpener || p.Kind != access.Person {
		apiError(w, http.StatusForbidden, "only the person who opened a session manages who it is shared with")
		return
	}
	var in shareRequest
	if !readJSON(w, r, maxShareBytes, &in) {
		return
	}
	if len(in.Share) > sessions.MaxShare {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("a session is shared with at most %d people and groups", sessions.MaxShare))
		return
	}
	ctx := r.Context()
	entries := make([]sessions.ShareEntry, 0, len(in.Share))
	for _, item := range in.Share {
		e, err := a.shareEntryFor(ctx, s, item, p)
		if err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		entries = append(entries, e)
	}
	cur, err := a.ctrl.SetShare(ctx, s.ID, entries)
	switch {
	case errors.Is(err, sessions.ErrShare):
		apiError(w, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, sessions.ErrNotConsole):
		apiError(w, http.StatusBadRequest, "only sessions started in the console can be shared")
		return
	case errors.Is(err, sessions.ErrClosed):
		apiError(w, http.StatusConflict, "this session has ended")
		return
	case err != nil:
		logger.Error("session not shared", logs.SessionAttr(s.ID), logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not save who the session is shared with")
		return
	}
	a.sessionLists.Invalidate("")
	a.dropUnseated(ctx, cur)
	a.noteShare(r, p, cur, s.Share)
	httpx.WriteJSON(w, http.StatusOK, shareAnswer{Share: a.shareViews(ctx, cur)})
}

func (a *API) dropUnseated(ctx context.Context, s *sessions.Session) {
	seated := map[string]bool{s.Opener.ID: true}
	may := func(id string) bool {
		ok, known := seated[id]
		if !known {
			p, err := a.access.Principal(ctx, id)
			ok = err == nil && a.standingOf(ctx, p, s).mayAsk
			seated[id] = ok
		}
		return ok
	}
	for _, q := range s.Pending {
		if may(q.Speaker.ID) {
			continue
		}
		if _, err := a.ctrl.Withdraw(ctx, s.ID, q.Key, s.Opener.ID, true); err != nil {
			logger.Warn("a waiting request could not be withdrawn", logs.SessionAttr(s.ID), logs.PrincipalAttr(q.Speaker.ID), logs.ErrAttr(err))
		}
	}
	if t := s.Turn; t != nil && !may(t.Speaker.ID) {
		if _, err := a.ctrl.Stop(ctx, s.ID); err != nil {
			logger.Warn("a turn could not be stopped", logs.SessionAttr(s.ID), logs.PrincipalAttr(t.Speaker.ID), logs.ErrAttr(err))
		}
	}
}

func (a *API) noteShare(r *http.Request, by access.Principal, cur *sessions.Session, before []sessions.ShareEntry) {
	var now, added []string
	for _, e := range cur.Share {
		now = append(now, fmt.Sprintf("%s (%s)", cmp.Or(e.Label, e.Subject), e.Role))
		id, person := strings.CutPrefix(e.Subject, userSubject)
		if !person || slices.ContainsFunc(before, func(old sessions.ShareEntry) bool { return old.Subject == e.Subject }) {
			continue
		}
		added = append(added, id)
	}
	detail := "shared with nobody"
	if len(now) > 0 {
		detail = "shared with " + strings.Join(now, ", ")
	}
	a.audit.Record(access.Entry{Kind: access.AuditShare, Session: cur.ID, Principal: by.ID, Device: a.deviceOf(r), Allowed: true, Detail: detail})
	ctx := context.WithoutCancel(r.Context())
	for _, id := range added {
		a.notify(ctx, id, inbox.Notice{Kind: inbox.KindShared, Session: cur.ID, Title: cur.Title, By: cmp.Or(by.Name, by.Email, by.ID)})
		if a.shareDM != nil {
			a.shareDM(id, cur, by)
		}
	}
}

func (a *API) handleWithdraw(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, s, st, ok := a.seat(w, r)
	if !ok {
		return
	}
	if s.Kind != sessions.KindConsole {
		apiError(w, http.StatusBadRequest, "only requests sent from the console are withdrawn here; a Slack thread's requests stay with the thread")
		return
	}
	removed, err := a.ctrl.Withdraw(r.Context(), s.ID, r.PathValue("key"), p.ID, st.role == sessions.RoleOpener)
	if err != nil {
		logger.Error("withdrawing from a shared session failed", logs.SessionAttr(s.ID), logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not withdraw the request")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, withdrawAnswer{Withdrawn: removed})
}

func (a *API) handleDirectory(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok {
		return
	}
	if p.Kind != access.Person {
		apiError(w, http.StatusForbidden, "the directory answers people")
		return
	}
	out := directoryAnswer{People: []directoryPerson{}, Groups: []directoryGroup{}}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > maxDirectoryQuery {
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), groupListWait)
	defer cancel()
	var who access.Principal
	var err error
	switch {
	case strings.Contains(q, "@") && !strings.HasPrefix(q, "@"):
		who, err = a.access.PrincipalByEmail(ctx, q)
	case slackUserRe.MatchString(q):
		who, err = a.access.Principal(ctx, q)
	default:
		err = errors.New("not a person")
	}
	if err == nil && !who.IsZero() && !who.External {
		out.People = append(out.People, directoryPerson{Subject: userSubject + who.ID, Name: cmp.Or(who.Name, who.Email, who.ID), Email: who.Email})
	}
	groups, err := a.directory.Groups(ctx)
	if err != nil {
		logger.Warn("the directory could not be read", logs.ErrAttr(err))
	}
	needle := strings.ToLower(strings.TrimPrefix(q, "@"))
	for _, g := range groups {
		if len(out.Groups) == maxDirectoryGroups {
			break
		}
		if strings.Contains(strings.ToLower(g.Name), needle) || strings.Contains(strings.ToLower(g.Handle), needle) {
			out.Groups = append(out.Groups, directoryGroup{Subject: groupSubject + g.ID, Name: g.Name, Handle: g.Handle, Members: g.Members})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) handleDirectoryNames(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok {
		return
	}
	if p.Kind != access.Person {
		apiError(w, http.StatusForbidden, "the directory answers people")
		return
	}
	ids, err := directoryIDs(r.URL.Query().Get("ids"))
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), groupListWait)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, namesAnswer{Names: a.directoryNames(ctx, ids)})
}

func directoryIDs(list string) ([]string, error) {
	var ids []string
	for id := range strings.SplitSeq(list, ",") {
		switch {
		case id == "" || slices.Contains(ids, id):
			continue
		case !slackUserRe.MatchString(id) && !slackGroupRe.MatchString(id):
			return nil, errors.New("ids are Slack user or user group ids, separated by commas")
		case len(ids) == maxDirectoryNames:
			return nil, fmt.Errorf("ask for at most %d ids at a time", maxDirectoryNames)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (a *API) directoryNames(ctx context.Context, ids []string) map[string]string {
	names := make(map[string]string, len(ids))
	var mu sync.Mutex
	name := func(id, label string) {
		mu.Lock()
		defer mu.Unlock()
		names[id] = label
	}
	var people errgroup.Group
	people.SetLimit(maxDirectoryLookups)
	for _, id := range ids {
		if !slackUserRe.MatchString(id) {
			continue
		}
		people.Go(func() error {
			if who, err := a.access.Principal(ctx, id); err == nil && who.Name != "" {
				name(id, who.Name)
			}
			return nil
		})
	}
	if slices.ContainsFunc(ids, slackGroupRe.MatchString) {
		groups, err := a.directory.Groups(ctx)
		if err != nil {
			logger.Warn("names could not be read from the directory", logs.ErrAttr(err))
		}
		for _, g := range groups {
			if slices.Contains(ids, g.ID) {
				name(g.ID, groupLabel(g))
			}
		}
	}
	_ = people.Wait()
	return names
}
