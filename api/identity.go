package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/ipgate"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/mcpgateway"
)

const identityHeader = "X-Auth-Request-Email"

// The header is believed only from a trusted proxy, so without TRUSTED_PROXY_CIDRS every console request is anonymous.
func clientEmail(r *http.Request) string {
	if !ipgate.FromTrustedProxy(r) {
		return ""
	}
	vals := r.Header.Values(identityHeader)
	if len(vals) != 1 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(vals[0]))
}

func redactEmail(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return "<none>"
	}
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 {
		return "***"
	}
	return email[:1] + "***@" + email[at+1:]
}

// caller is who a console request authenticated as; refused says why the credential it presented was not accepted,
// and device names the desktop device a person signed in through.
type caller struct {
	principal access.Principal
	ok        bool
	refused   string
	device    string
	// busy says the credential could not be checked just now; nothing was decided about it.
	busy bool
}

type callerKey struct{}

func bearer(r *http.Request) string {
	vals := r.Header.Values("Authorization")
	if len(vals) != 1 {
		return ""
	}
	scheme, token, _ := strings.Cut(strings.TrimSpace(vals[0]), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func keyToken(r *http.Request) (string, bool) {
	token := bearer(r)
	return token, strings.HasPrefix(token, access.KeyTokenPrefix)
}

func deviceToken(r *http.Request) (string, bool) {
	token := bearer(r)
	return token, strings.HasPrefix(token, access.DeviceAccessPrefix)
}

// A request that presents an API key or a device token acts as that credential or as nobody: a refused one never falls back to the signed-in person.
func (a *API) authenticate(r *http.Request) caller {
	if token, ok := keyToken(r); ok {
		p, err := a.access.AuthenticateKey(r.Context(), token)
		switch {
		case errors.Is(err, access.ErrKeyDisabled):
			return caller{refused: "this API key is disabled"}
		case err != nil:
			return caller{refused: "this API key is not valid"}
		}
		return caller{principal: p, ok: true}
	}
	if token, ok := deviceToken(r); ok {
		p, d, err := a.access.AuthenticateDevice(r.Context(), token)
		switch {
		case errors.Is(err, access.ErrDeviceUnknown), errors.Is(err, access.ErrDeviceExpired), errors.Is(err, access.ErrDeviceOff):
			return caller{refused: "this device is not signed in"}
		case err != nil:
			return caller{busy: true}
		case p.IsZero():
			return caller{refused: "this device is not signed in"}
		}
		return caller{principal: p, ok: true, device: d.ID}
	}
	email := clientEmail(r)
	if email == "" {
		return caller{}
	}
	p, err := a.access.PrincipalByEmail(r.Context(), email)
	if err != nil || p.IsZero() {
		return caller{}
	}
	return caller{principal: p, ok: true}
}

func (a *API) callerOf(r *http.Request) caller {
	c, ok := r.Context().Value(callerKey{}).(caller)
	if !ok {
		c = a.authenticate(r)
	}
	return c
}

func (a *API) principalOf(r *http.Request) (access.Principal, bool) {
	c := a.callerOf(r)
	return c.principal, c.ok
}

// deviceOf names the desktop device a request signed in through, "" for a browser sign-in or an API key.
func (a *API) deviceOf(r *http.Request) string { return a.callerOf(r).device }

// actor names whoever a request acts for in the records it leaves: a person by address, an API key by its label.
func (a *API) actor(r *http.Request) string {
	p, ok := a.principalOf(r)
	switch {
	case !ok:
		return ""
	case p.Kind == access.Key:
		return p.Name
	}
	return cmp.Or(p.Email, p.ID)
}

func (a *API) hasRole(role string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		p, ok := a.principalOf(r)
		return ok && a.access.HasRole(r.Context(), p, role)
	}
}

func (a *API) RequireRole(role string) func(*http.Request) bool {
	allowed := a.hasRole(role)
	return func(r *http.Request) bool {
		if allowed(r) {
			return true
		}
		who := emailAttr(redactEmail(clientEmail(r)))
		if p, ok := a.principalOf(r); ok && p.Kind == access.Key {
			who = logs.PrincipalAttr(p.ID)
		}
		accessLogger.Warn("request denied: the role is missing", who, roleAttr(string(role)), logs.MethodAttr(r.Method), logs.PathAttr(r.URL.Path))
		return false
	}
}

func startsRun(method, path string) bool {
	return method == http.MethodPost && (strings.HasSuffix(path, "/run") || strings.HasSuffix(path, "/render") || strings.HasSuffix(path, "/refresh"))
}

// mayView reports whether p is shown an item that names viewers; state viewers can read every stored item anyway.
func (a *API) mayView(ctx context.Context, p access.Principal, viewers []string) bool {
	return len(viewers) == 0 || a.access.HasRole(ctx, p, access.RoleStateViewer) || a.access.InAudience(ctx, p, viewers)
}

func (a *API) callerMayView(r *http.Request, viewers []string) bool {
	p, ok := a.principalOf(r)
	return ok && a.mayView(r.Context(), p, viewers)
}

// PersonMayView answers mayView for the Slack user behind a tool call; nobody is behind an unattended one.
func (a *API) PersonMayView(ctx context.Context, slackID string, viewers []string) bool {
	if len(viewers) == 0 {
		return true
	}
	if slackID == "" {
		return false
	}
	p, err := a.access.Principal(ctx, slackID)
	return err == nil && a.mayView(ctx, p, viewers)
}

// startGate leaves changing an item to holders of role, and lets whoever may start its service start its runs.
func (a *API) startGate(role string, serviceOf func(label, id string) (string, bool)) func(r *http.Request, label, id string) bool {
	admin := a.RequireRole(role)
	return func(r *http.Request, label, id string) bool {
		if startsRun(r.Method, r.URL.Path) {
			if p, ok := a.principalOf(r); ok {
				if service, found := serviceOf(label, id); found && a.access.MayTrigger(r.Context(), p, service) {
					return true
				}
			}
		}
		return admin(r)
	}
}

// keyRoute is what one console API request takes from an API key: nothing more when open, a level on an area, or,
// with neither, a call no key may make.
type keyRoute struct {
	open  bool
	area  string
	level access.Action
	// start marks a run or render, which a key that may start services reaches without the area's write level.
	start bool
}

var keyOpenPaths = []string{"/api/me", "/api/settings", "/api/openapi.json"}

// openPaths answer without a signed-in identity: who the caller is, what the console is called, and the desktop
// app's token exchange, which authenticates by a one-time code or a refresh token.
var openPaths = []string{"/api/me", "/api/settings", "/api/desktop/token", "/api/desktop/revoke"}

// The first path segment after /api/ decides the area; a segment not listed here is closed to every key.
var keyRouteAreas = map[string]string{
	"integrations": access.AreaConsole,
	"instructions": access.AreaConsole,
	"changes":      access.AreaConsole,
	"sessions":     access.AreaSessions,
	"models":       access.AreaSessions,
	"workflows":    access.AreaWorkflows,
	"dashboards":   access.AreaDashboards,
	"projects":     access.AreaProjects,
	"skills":       access.AreaSkills,
	"mcp":          access.AreaConnectors,
	"pulls":        access.AreaActivity,
	"tickets":      access.AreaActivity,
	"billing":      access.AreaUsage,
	"metrics":      access.AreaUsage,
	"backend":      access.AreaState,
}

func readOnly(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func keyRouteOf(method, path string) keyRoute {
	if slices.Contains(keyOpenPaths, path) {
		return keyRoute{open: readOnly(method)}
	}
	segment, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/"), "/")
	area := keyRouteAreas[segment]
	switch {
	case area == "":
		return keyRoute{}
	case readOnly(method):
		return keyRoute{area: area, level: access.Read}
	}
	startable := area == access.AreaWorkflows || area == access.AreaDashboards
	return keyRoute{area: area, level: access.Write, start: startable && startsRun(method, path)}
}

func (a *API) keyRefusal(p access.Principal, r *http.Request) string {
	perms, ok := a.access.KeyPermissions(p)
	route := keyRouteOf(r.Method, r.URL.Path)
	switch {
	case !ok:
		return "this API key is disabled"
	case route.open, route.area != "" && perms.Allows(route.area, route.level), route.start && len(perms.Start) > 0:
		return ""
	case route.area == "":
		return "this part of the API is not open to API keys"
	}
	return fmt.Sprintf("this API key does not hold %s access to the %s area", route.level, route.area)
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *statusWriter) WriteHeader(code int) {
	if !s.wrote {
		s.status, s.wrote = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

// serveKey holds an API key to its permission set, then audits each change it made.
func (a *API) serveKey(w http.ResponseWriter, r *http.Request, p access.Principal, next http.Handler) {
	if reason := a.keyRefusal(p, r); reason != "" {
		accessLogger.Warn("request denied", logs.PrincipalAttr(p.ID), logs.MethodAttr(r.Method), logs.PathAttr(r.URL.EscapedPath()), logs.ReasonAttr(reason))
		a.refuse(w, r, http.StatusForbidden, reason)
		return
	}
	if readOnly(r.Method) {
		next.ServeHTTP(w, r)
		return
	}
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	started := time.Now()
	next.ServeHTTP(sw, r)
	if sw.status < http.StatusBadRequest {
		a.audit.Record(access.Entry{
			Kind: access.AuditAPI, Principal: p.ID, Allowed: true,
			Detail: r.Method + " " + r.URL.EscapedPath(), TookMS: time.Since(started).Milliseconds(),
		})
	}
}

const signInFirst = "sign in to use this"

// refuse turns a request away. An MCP client takes 401 and 403 for a call to sign in at an OAuth server, finds none and
// tells the person only that; any other error it shows as it is.
func (a *API) refuse(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if r.URL.Path != mcpPath {
		apiError(w, status, msg)
		return
	}
	if msg == signInFirst {
		msg = a.clientSignIn(r)
	}
	mcpgateway.Refuse(w, msg)
}

// Who the caller is and what the console is called stay readable, so the shell can say why it is empty.
func (a *API) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := a.authenticate(r)
		if c.busy {
			w.Header().Set("Retry-After", "2")
			apiError(w, http.StatusServiceUnavailable, "the sign-in could not be checked just now; try again in a moment")
			return
		}
		if c.refused != "" {
			a.refuse(w, r, http.StatusUnauthorized, c.refused)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
		if c.principal.Kind == access.Key {
			a.serveKey(w, r, c.principal, next)
			return
		}
		if !slices.Contains(openPaths, r.URL.Path) {
			if !c.ok {
				a.refuse(w, r, http.StatusUnauthorized, signInFirst)
				return
			}
			// An access admin gets in regardless, or nobody could install the first policy.
			if use := a.access.MayUse(r.Context(), c.principal); !use.Allow && !a.access.HasRole(r.Context(), c.principal, access.RoleAccessAdmin) {
				a.refuse(w, r, http.StatusForbidden, use.Reason)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
