package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

// The organization's context changes once an hour, so every reader on a replica shares one read of it for this long.
const organizationContextTTL = 30 * time.Second

const maxAboutBytes = 64 << 10

// organizationSummary is what arbetern holds about the organization as a whole.
type organizationSummary struct {
	Askers    int                         `json:"askers"`
	Metrics   commands.UserContextMetrics `json:"metrics"`
	Places    commands.PlaceCounts        `json:"places"`
	Updated   time.Time                   `json:"updated"`
	Summary   string                      `json:"summary,omitempty"`
	SummaryAt time.Time                   `json:"summary_at,omitempty"`
	// Stale says the prose is older than what it would be written from now.
	Stale bool `json:"stale,omitempty"`
	// About is what an admin wrote about the organization, which every session is told; absent when nobody has.
	About        *commands.OrganizationAbout  `json:"about,omitempty"`
	Repositories []commands.ContextRepository `json:"repositories"`
}

type organizationAboutRequest struct {
	Text string `json:"text"`
	// Replaces is the edited_at of the text this one was written from; left out when there was none.
	Replaces time.Time `json:"replaces,omitzero"`
}

const aboutChanged = "someone else changed what is written about the organization since you loaded it; reload the page and apply your change again"

type contextPerson struct {
	ID       string    `json:"id"`
	Name     string    `json:"name,omitempty"`
	Title    string    `json:"title,omitempty"`
	Turns    int       `json:"turns"`
	LastSeen time.Time `json:"last_seen"`
	Written  bool      `json:"written"`
	// Open says the caller may read the person's profile; You that it is the caller's own.
	Open bool `json:"open"`
	You  bool `json:"you,omitempty"`
}

type contextAnswer struct {
	// Built is false until the first pass over what is remembered has run.
	Built        bool                      `json:"built"`
	Organization organizationSummary       `json:"organization"`
	Channels     []commands.ContextChannel `json:"channels"`
	// HiddenChannels counts the channels left out because the caller may not read them.
	HiddenChannels int             `json:"hidden_channels"`
	People         []contextPerson `json:"people"`
	RetentionDays  int             `json:"retention_days"`
	// AboutMax is how many characters what an admin writes about the organization may have.
	AboutMax int `json:"about_max"`
}

type contextRequestsAnswer struct {
	Requests []commands.UserContextTurn `json:"requests"`
	// Whole says every remembered request is listed, not only the caller's own and those asked in public channels.
	Whole bool `json:"whole"`
}

func (a *API) registerContext(mux httpx.Router) {
	a.organization = ttlcache.New(organizationContextTTL, func(ctx context.Context) (*commands.OrganizationContext, error) {
		org, _, err := a.o.UserContext.Organization(ctx)
		return org, err
	})
	a.about = ttlcache.New(organizationContextTTL, func(ctx context.Context) (*commands.OrganizationAbout, error) {
		about, _, err := a.o.UserContext.OrganizationAbout(ctx)
		return about, err
	})
	mux.HandleFunc("GET /api/context", a.handleContextOverview)
	mux.HandleFunc("PUT /api/context/organization", a.handleSetOrganizationAbout)
	mux.HandleFunc("DELETE /api/context/organization", a.handleClearOrganizationAbout)
	mux.HandleFunc("GET /api/context/requests", a.handleContextRequests)
	mux.HandleFunc("GET /api/context/channels/{id}", a.handleChannelContext)
	mux.HandleFunc("GET /api/context/people/{id}", a.handlePersonContext)
}

func (a *API) readerOf(w http.ResponseWriter, r *http.Request) (commands.ContextReader, bool) {
	p, ok := a.caller(w, r)
	if !ok {
		return commands.ContextReader{}, false
	}
	w.Header().Set("Cache-Control", "no-store")
	return commands.NewContextReader(a.access.HasRole(r.Context(), p, access.RoleStateViewer), p.ID, p.Email), true
}

// organizationContext answers the request itself when the organization's context cannot be read; nil means no pass has built it yet.
func (a *API) organizationContext(w http.ResponseWriter, r *http.Request) (*commands.OrganizationContext, bool) {
	org, err := a.organization.Get(r.Context())
	if err != nil {
		logger.Error("organization context not read", logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read what is remembered")
		return nil, false
	}
	return org, true
}

// contextCatchUp drops this replica's copies, so that a read that follows a change sees it.
func (a *API) contextCatchUp(context.Context) error {
	a.organization.Invalidate()
	a.about.Invalidate()
	return nil
}

// aboutFor is what an admin wrote about the organization as rd may read it: the text is for everyone, the id of who wrote it as far as shown tells it.
func (a *API) aboutFor(ctx context.Context, rd commands.ContextReader) (*commands.OrganizationAbout, error) {
	about, err := a.about.Get(ctx)
	if err != nil || about == nil {
		return nil, err
	}
	out := *about
	out.EditedBy = rd.Shown(out.EditedBy)
	return &out, nil
}

func (a *API) handleContextOverview(w http.ResponseWriter, r *http.Request) {
	rd, ok := a.readerOf(w, r)
	if !ok {
		return
	}
	org, ok := a.organizationContext(w, r)
	if !ok {
		return
	}
	about, err := a.aboutFor(r.Context(), rd)
	if err != nil {
		logger.Error("what is written about the organization was not read", logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read what is remembered")
		return
	}
	out := contextAnswer{
		Channels: []commands.ContextChannel{}, People: []contextPerson{},
		RetentionDays: int(commands.UserContextTTL / (24 * time.Hour)), AboutMax: commands.OrganizationAboutMax,
	}
	out.Organization = organizationSummary{About: about, Repositories: []commands.ContextRepository{}}
	if org == nil {
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	out.Built = true
	var edited time.Time
	if about != nil {
		edited = about.EditedAt
	}
	out.Organization = organizationSummary{
		Askers: org.Askers, Metrics: org.Metrics, Places: org.Places, Updated: org.Updated,
		Summary: org.Summary, SummaryAt: org.SummaryAt,
		Stale: org.Summary != "" && (org.SummaryFor != org.Fingerprint || org.AboutChanged(edited)),
		About: about, Repositories: org.Repositories,
	}
	if out.Organization.Repositories == nil {
		out.Organization.Repositories = []commands.ContextRepository{}
	}
	for _, c := range org.Channels {
		if rd.MayOpen(c.ChannelFacts) {
			out.Channels = append(out.Channels, c)
		} else {
			out.HiddenChannels++
		}
	}
	for _, p := range org.People {
		you := rd.Is(p)
		id := p.ID
		if !you {
			id = rd.Shown(id)
		}
		out.People = append(out.People, contextPerson{
			ID: id, Name: p.Name, Title: p.Title, Turns: p.Turns, LastSeen: p.LastSeen, Written: p.Written,
			Open: rd.Whole || you, You: you,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) handleContextRequests(w http.ResponseWriter, r *http.Request) {
	rd, ok := a.readerOf(w, r)
	if !ok {
		return
	}
	org, ok := a.organizationContext(w, r)
	if !ok {
		return
	}
	out := contextRequestsAnswer{Requests: []commands.UserContextTurn{}, Whole: rd.Whole}
	if org != nil {
		public := org.PublicChannels()
		out.Requests = rd.Turns(org.Turns, func(t commands.UserContextTurn) bool { return rd.Whole || rd.Owns(t.Identity) || public[t.Channel] })
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) handleChannelContext(w http.ResponseWriter, r *http.Request) {
	rd, ok := a.readerOf(w, r)
	if !ok {
		return
	}
	c, found, err := a.o.UserContext.ChannelContext(r.Context(), r.PathValue("id"))
	switch {
	case err != nil:
		logger.Error("channel context not read", logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read what is remembered of the channel")
	case !found:
		apiError(w, http.StatusNotFound, "nothing is remembered of this channel")
	case !rd.MayOpen(c.ChannelFacts):
		apiError(w, http.StatusForbidden, "only state viewers read what was asked in a channel that is not public")
	default:
		c.Turns = rd.Turns(c.Turns, func(commands.UserContextTurn) bool { return true })
		httpx.WriteJSON(w, http.StatusOK, c)
	}
}

func (a *API) handlePersonContext(w http.ResponseWriter, r *http.Request) {
	rd, ok := a.readerOf(w, r)
	if !ok {
		return
	}
	id := commands.UserContextID(r.PathValue("id"))
	if id == "" || !rd.Whole && !rd.Owns(id) {
		apiError(w, http.StatusForbidden, "only state viewers read another person's profile")
		return
	}
	profile, err := a.o.UserContext.Profile(r.Context(), []string{id})
	switch {
	case err != nil:
		logger.Error("person context not read", logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read what is remembered of the person")
	case len(profile.Turns) == 0:
		apiError(w, http.StatusNotFound, "nothing is remembered of this person")
	default:
		httpx.WriteJSON(w, http.StatusOK, profile)
	}
}

func (a *API) handleSetOrganizationAbout(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, ok := a.admin(w, r)
	if !ok {
		return
	}
	var body organizationAboutRequest
	if !readJSON(w, r, maxAboutBytes, &body) {
		return
	}
	about, err := a.o.UserContext.SetOrganizationAbout(r.Context(), commands.OrganizationAbout{Text: body.Text, EditedBy: p.ID, EditorName: p.Name}, body.Replaces)
	switch {
	case errors.Is(err, commands.ErrOrganizationAbout):
		apiError(w, http.StatusBadRequest, fmt.Sprintf("write between 1 and %d characters about the organization", commands.OrganizationAboutMax))
	case errors.Is(err, commands.ErrOrganizationAboutChanged):
		a.about.Invalidate()
		apiError(w, http.StatusConflict, aboutChanged)
	case err != nil:
		logger.Error("what is written about the organization was not saved", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not save what you wrote")
	default:
		a.about.Set(about)
		a.audit.Record(access.Entry{Kind: access.AuditContext, Principal: p.ID, Allowed: true, Detail: fmt.Sprintf("wrote what every session is told about the organization (%d characters)", len([]rune(about.Text)))})
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, about)
	}
}

func (a *API) handleClearOrganizationAbout(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	p, ok := a.admin(w, r)
	if !ok {
		return
	}
	var replaces time.Time
	if v := r.URL.Query().Get("replaces"); v != "" {
		var err error
		if replaces, err = time.Parse(time.RFC3339Nano, v); err != nil {
			apiError(w, http.StatusBadRequest, "replaces is not the edited_at of a text")
			return
		}
	}
	switch err := a.o.UserContext.ClearOrganizationAbout(r.Context(), replaces); {
	case errors.Is(err, commands.ErrOrganizationAboutChanged):
		a.about.Invalidate()
		apiError(w, http.StatusConflict, aboutChanged)
		return
	case err != nil:
		logger.Error("what is written about the organization was not removed", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not remove what is written")
		return
	}
	a.about.Set(nil)
	a.audit.Record(access.Entry{Kind: access.AuditContext, Principal: p.ID, Allowed: true, Detail: "removed what every session was told about the organization"})
	w.WriteHeader(http.StatusNoContent)
}
