package api

import (
	"errors"
	"net/http"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/subscriptions"
)

const maxSubscriptionBytes = 4 << 10

type subscriptionsAnswer struct {
	Providers     []subscriptions.Info `json:"providers"`
	Subscriptions []subscriptions.View `json:"subscriptions"`
}

type everySubscriptionAnswer struct {
	Max           int                  `json:"max"`
	Providers     []subscriptions.Info `json:"providers"`
	Subscriptions []subscriptions.Held `json:"subscriptions"`
}

type subscriptionRequest struct {
	Token string `json:"token"`
}

func (a *API) registerSubscriptions(mux httpx.Router) {
	mux.HandleFunc("GET /api/subscriptions", a.handleSubscriptions)
	mux.HandleFunc("PUT /api/subscriptions/{provider}", a.handleConnectSubscription)
	mux.HandleFunc("DELETE /api/subscriptions/{provider}", a.handleDisconnectSubscription)
	mux.HandleFunc("GET /api/subscriptions/people", a.handleEverySubscription)
	mux.HandleFunc("DELETE /api/subscriptions/people/{person}/{provider}", a.handleRemoveSubscription)
}

func (a *API) offersSubscriptions(w http.ResponseWriter) bool {
	if a.o.Subscriptions == nil {
		apiError(w, http.StatusServiceUnavailable, "this deployment does not offer subscriptions")
	}
	return a.o.Subscriptions != nil
}

func (a *API) maySubscribe(w http.ResponseWriter, p access.Principal) bool {
	if !a.offersSubscriptions(w) {
		return false
	}
	if p.Kind != access.Person || !slackUserRe.MatchString(p.ID) {
		apiError(w, http.StatusForbidden, "only people have subscriptions")
		return false
	}
	return true
}

func (a *API) handleSubscriptions(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok || !a.maySubscribe(w, p) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, subscriptionsAnswer{Providers: a.o.Subscriptions.Providers(), Subscriptions: a.o.Subscriptions.List(r.Context(), p.ID)})
}

func (a *API) handleConnectSubscription(w http.ResponseWriter, r *http.Request) {
	p, ok := a.writer(w, r)
	if !ok || !a.maySubscribe(w, p) {
		return
	}
	var in subscriptionRequest
	if !readJSON(w, r, maxSubscriptionBytes, &in) {
		return
	}
	provider := r.PathValue("provider")
	view, err := a.o.Subscriptions.Connect(r.Context(), p.ID, provider, in.Token)
	var bad *subscriptions.TokenError
	switch {
	case errors.As(err, &bad):
		apiError(w, http.StatusBadRequest, bad.Reason)
	case errors.Is(err, subscriptions.ErrProvider):
		apiError(w, http.StatusNotFound, "this deployment has no such provider")
	case errors.Is(err, subscriptions.ErrTaken):
		apiError(w, http.StatusConflict, "Someone else has connected this token here. A token serves one person only: make one from your own plan.")
	case errors.Is(err, subscriptions.ErrFull):
		apiError(w, http.StatusTooManyRequests, "This deployment holds as many subscriptions as it may. Ask its administrators for more room.")
	case err != nil:
		logger.Error("subscription not connected", logs.PrincipalAttr(p.ID), logs.ProviderAttr(provider), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "The subscription could not be connected, and nothing was changed. Try again in a moment.")
	default:
		a.recordSubscription(r, p, "connected a subscription at "+provider)
		httpx.WriteJSON(w, http.StatusOK, view)
	}
}

func (a *API) handleDisconnectSubscription(w http.ResponseWriter, r *http.Request) {
	if p, ok := a.writer(w, r); ok && a.maySubscribe(w, p) {
		provider := r.PathValue("provider")
		a.disconnectSubscription(w, r, p, p.ID, provider, "disconnected the subscription at "+provider)
	}
}

func (a *API) handleEverySubscription(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok || !a.offersSubscriptions(w) {
		return
	}
	if !a.access.HasRole(r.Context(), p, access.RoleStateViewer) {
		apiError(w, http.StatusForbidden, "state viewers only")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, everySubscriptionAnswer{Max: a.o.Subscriptions.Max(), Providers: a.o.Subscriptions.Providers(), Subscriptions: a.o.Subscriptions.Everyone(r.Context())})
}

func (a *API) handleRemoveSubscription(w http.ResponseWriter, r *http.Request) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return
	}
	if p, ok := a.admin(w, r); ok && a.offersSubscriptions(w) {
		person, provider := r.PathValue("person"), r.PathValue("provider")
		a.disconnectSubscription(w, r, p, person, provider, "removed the subscription of "+person+" at "+provider)
	}
}

func (a *API) disconnectSubscription(w http.ResponseWriter, r *http.Request, by access.Principal, person, provider, detail string) {
	switch err := a.o.Subscriptions.Disconnect(r.Context(), person, provider); {
	case errors.Is(err, subscriptions.ErrNotConnected):
		apiError(w, http.StatusNotFound, "there is no such subscription")
	case err != nil:
		logger.Error("subscription not disconnected", logs.PrincipalAttr(by.ID), logs.UserAttr(person), logs.ProviderAttr(provider), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "The subscription could not be disconnected. Try again in a moment.")
	default:
		a.recordSubscription(r, by, detail)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *API) recordSubscription(r *http.Request, p access.Principal, detail string) {
	a.audit.Record(access.Entry{Kind: access.AuditSubscription, Principal: p.ID, Device: a.deviceOf(r), Allowed: true, Detail: detail})
}
