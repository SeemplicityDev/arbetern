package api

import (
	"net/http"
	"strings"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/mcpgateway"
)

type gatewayAnswer struct {
	mcpgateway.Offer
	mcpgateway.View
}

type everyGatewayAnswer struct {
	People []mcpgateway.Person `json:"people"`
}

type signInHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

const (
	mcpPath        = "/api/gateway/mcp"
	noGateway      = "MCP clients are turned off in this deployment"
	unknownPerson  = "the sign-in is valid, but its address was not found in the Slack workspace, or Slack could not be asked just now; try again in a minute"
	onlyBrowsers   = "only the OAuth header of a browser that is signed in to the console connects a client"
	noSignInCookie = "This browser is not signed in through the bundled auth proxy, so there is no header to copy here."
)

func (a *API) registerGateway(mux httpx.Router) {
	mux.HandleFunc("GET /api/gateway", a.handleGateway)
	mux.HandleFunc("GET /api/gateway/people", a.handleEveryGateway)
	mux.HandleFunc("POST /api/gateway/header", a.handleSignInHeader)
	mux.HandleFunc("POST "+mcpPath, a.handleMCPClient)
}

func (a *API) offersGateway(w http.ResponseWriter) bool {
	if a.o.Gateway == nil {
		apiError(w, http.StatusServiceUnavailable, noGateway)
	}
	return a.o.Gateway != nil
}

func (a *API) connects(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	p, ok := a.writer(w, r)
	if !ok || !a.offersGateway(w) {
		return p, false
	}
	if p.Kind != access.Person || a.deviceOf(r) != "" {
		a.refuse(w, r, http.StatusForbidden, onlyBrowsers)
		return p, false
	}
	return p, true
}

func (a *API) clientSignIn(r *http.Request) string {
	switch {
	case a.o.Gateway == nil:
		return noGateway
	case clientEmail(r) != "":
		return unknownPerson
	}
	// Claude Code blanks the parts of its server's address in what it shows, so the page's name would not arrive.
	where := "the console"
	if console := strings.TrimRight(a.o.Config.AppURL, "/"); console != "" {
		where = console
	}
	return "The sign-in this client sends is missing or has expired. Open " + where + " in a browser and, under Setup, connect the client again."
}

func (a *API) handleGateway(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok || !a.offersGateway(w) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, gatewayAnswer{Offer: a.o.Gateway.Offered(r.Context(), p), View: a.o.Gateway.Used(p.ID)})
}

func (a *API) handleEveryGateway(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admin(w, r); !ok || !a.offersGateway(w) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, everyGatewayAnswer{People: a.o.Gateway.Everyone()})
}

func (a *API) handleMCPClient(w http.ResponseWriter, r *http.Request) {
	if p, ok := a.connects(w, r); ok {
		a.o.Gateway.Serve(w, r, p)
	}
}

func (a *API) handleSignInHeader(w http.ResponseWriter, r *http.Request) {
	p, ok := a.connects(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	value := signInCookies(r)
	if value == "" {
		apiError(w, http.StatusConflict, noSignInCookie)
		return
	}
	if a.o.Gateway.RecordCopy(r.Context(), p) != nil {
		return // the browser is gone
	}
	httpx.WriteJSON(w, http.StatusOK, signInHeader{Name: "Cookie", Value: value})
}

// The auth proxy splits a cookie that is too long for a browser into numbered ones. No other cookie is handed out.
func signInCookies(r *http.Request) string {
	var pairs []string
	for _, c := range r.Cookies() {
		part, numbered := strings.CutPrefix(c.Name, sessionCookie+"_")
		if c.Name == sessionCookie || numbered && part != "" && strings.Trim(part, "0123456789") == "" {
			pairs = append(pairs, c.Name+"="+c.Value)
		}
	}
	return strings.Join(pairs, "; ")
}
