package main

import (
	"log"
	"net/http"
	"strings"

	"github.com/justmike1/arbetern/access"
)

const identityHeader = "X-Auth-Request-Email"

// The header is believed only from a trusted proxy, so without TRUSTED_PROXY_CIDRS every console request is anonymous.
func clientEmail(r *http.Request) string {
	if !fromTrustedProxy(r) {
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

func (rt *runtime) principalOf(r *http.Request) (access.Principal, bool) {
	email := clientEmail(r)
	if email == "" {
		return access.Principal{}, false
	}
	p, err := rt.access.PrincipalByEmail(r.Context(), email)
	if err != nil || p.IsZero() {
		return access.Principal{}, false
	}
	return p, true
}

func (rt *runtime) hasRole(role string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		p, ok := rt.principalOf(r)
		return ok && rt.access.HasRole(r.Context(), p, role)
	}
}

func (rt *runtime) requireRole(role string) func(*http.Request) bool {
	allowed := rt.hasRole(role)
	return func(r *http.Request) bool {
		if allowed(r) {
			return true
		}
		log.Printf("[access] DENIED email=%q role=%s %s %s", redactEmail(clientEmail(r)), role, r.Method, r.URL.Path)
		return false
	}
}

// startGate leaves changing workflows and dashboards to automation admins, and lets the people a service lists under trigger start its runs.
func (rt *runtime) startGate(serviceOf func(label, id string) (string, bool)) func(r *http.Request, label, id string) bool {
	admin := rt.requireRole(access.RoleAutomationAdmin)
	return func(r *http.Request, label, id string) bool {
		if r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/run") || strings.HasSuffix(r.URL.Path, "/render")) {
			if p, ok := rt.principalOf(r); ok {
				if service, found := serviceOf(label, id); found && rt.access.MayTrigger(r.Context(), p, service) {
					return true
				}
			}
		}
		return admin(r)
	}
}

// Who the caller is and what the console is called stay readable, so the shell can say why it is empty.
func (rt *runtime) consoleGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" && r.URL.Path != "/api/settings" {
			p, ok := rt.principalOf(r)
			if !ok {
				apiError(w, http.StatusUnauthorized, "sign in to use this")
				return
			}
			// An access admin gets in regardless, or nobody could install the first policy.
			if use := rt.access.MayUse(r.Context(), p); !use.Allow && !rt.access.HasRole(r.Context(), p, access.RoleAccessAdmin) {
				apiError(w, http.StatusForbidden, use.Reason)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
