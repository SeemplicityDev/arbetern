package api

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/ipgate"
	"github.com/justmike1/arbetern/internal/logs"
)

const (
	maxDesktopBytes   = 8 << 10
	desktopBridge     = 1
	tokenWindow       = time.Minute
	tokenAttempts     = 30
	maxLimiterClients = 4096
)

type desktopSettings struct {
	SignIn     bool   `json:"signin"`
	MinVersion string `json:"min_version"`
	Bridge     int    `json:"bridge"`
	// How long a device stays signed in without use, and at most.
	RefreshIdleHours int `json:"refresh_idle_hours"`
	RefreshMaxHours  int `json:"refresh_max_hours"`
}

type authorizationRequest struct {
	Challenge  string `json:"challenge"`
	Port       int    `json:"port"`
	State      string `json:"state"`
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	AppVersion string `json:"app_version"`
}

type authorizationAnswer struct {
	Redirect string `json:"redirect"`
}

type deviceTokenRequest struct {
	Grant        string `json:"grant"`
	Code         string `json:"code,omitempty"`
	Verifier     string `json:"verifier,omitempty"`
	Port         int    `json:"port,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

type devicePerson struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
}

type deviceView struct {
	access.Device
	Current bool `json:"current"`
}

type deviceTokenAnswer struct {
	AccessToken      string       `json:"access_token"`
	ExpiresIn        int64        `json:"expires_in"`
	RefreshToken     string       `json:"refresh_token"`
	RefreshExpiresIn int64        `json:"refresh_expires_in"`
	Device           deviceView   `json:"device"`
	Person           devicePerson `json:"person"`
}

type deviceRevokeRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type devicesAnswer struct {
	Devices []deviceView `json:"devices"`
}

func buildVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return s.Value[:7]
			}
		}
	}
	return ""
}

type attemptLimiter struct {
	mu     sync.Mutex
	since  time.Time
	counts map[string]int
	full   bool
}

func (l *attemptLimiter) allow(addr string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts == nil || now.Sub(l.since) >= tokenWindow {
		l.since, l.counts, l.full = now, map[string]int{}, false
	}
	if _, known := l.counts[addr]; !known && len(l.counts) >= maxLimiterClients {
		// Codes and refresh tokens cannot be guessed, so the limit only spares work; refusing new addresses would let one
		// flood shut every app out.
		if !l.full {
			l.full = true
			logger.Warn("desktop sign-in: more client addresses this minute than are tracked, so the rest are not limited", logs.LimitAttr(maxLimiterClients))
		}
		return true
	}
	l.counts[addr]++
	return l.counts[addr] <= tokenAttempts
}

func attemptAddress(r *http.Request) string {
	addr := ipgate.ClientIP(r)
	// Without a trusted proxy X-Forwarded-For is whatever the caller wrote, and one IPv6 client holds a whole /64.
	if !ipgate.BehindProxy() {
		addr = ipgate.DirectPeer(r)
	}
	if ip := net.ParseIP(addr); ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String()
	}
	return addr
}

func (a *API) desktopSettings() desktopSettings {
	return desktopSettings{
		SignIn: a.access.DevicesEnabled(), MinVersion: a.desktop.minVersion, Bridge: desktopBridge,
		RefreshIdleHours: int(a.desktop.refreshIdle.Hours()), RefreshMaxHours: int(a.desktop.refreshMax.Hours()),
	}
}

func (a *API) registerDesktop(mux httpx.Router, console http.Handler) {
	mux.HandleFunc("POST /api/desktop/authorizations", a.handleAuthorizeDevice)
	mux.HandleFunc("POST /api/desktop/token", a.handleDeviceToken)
	mux.HandleFunc("POST /api/desktop/revoke", a.handleDeviceRevoke)
	mux.HandleFunc("GET /api/desktop/devices", a.handleDevices)
	mux.HandleFunc("DELETE /api/desktop/devices/{id}", a.handleDeleteDevice)
	files := a.deviceFiles(console)
	mux.HandleFunc("GET /api/desktop/ui/{path...}", files)
	mux.HandleFunc("GET /api/desktop/favicon.svg", files)
}

func (a *API) deviceFiles(console http.Handler) http.HandlerFunc {
	served := http.StripPrefix("/api/desktop", console)
	return func(w http.ResponseWriter, r *http.Request) {
		if a.deviceOf(r) == "" {
			apiError(w, http.StatusForbidden, "the console's files are served here to the desktop app only")
			return
		}
		served.ServeHTTP(w, r)
	}
}

func (a *API) handleAuthorizeDevice(w http.ResponseWriter, r *http.Request) {
	p, ok := a.writer(w, r)
	if !ok {
		return
	}
	// A device or a key must not be able to mint another device: only a browser sign-in links one.
	if p.Kind != access.Person || a.deviceOf(r) != "" {
		apiError(w, http.StatusForbidden, "link the desktop app from a browser you are signed in to")
		return
	}
	var in authorizationRequest
	if !readJSON(w, r, maxDesktopBytes, &in) {
		return
	}
	code, err := a.access.AuthorizeDevice(r.Context(), p, access.DeviceRequest{
		Challenge: in.Challenge, Port: in.Port, State: in.State, Name: in.Name, Platform: in.Platform, AppVersion: in.AppVersion,
	})
	switch {
	case errors.Is(err, access.ErrDeviceOff):
		apiError(w, http.StatusForbidden, "the desktop app is turned off for this deployment")
	case errors.Is(err, access.ErrDeviceRequest):
		apiError(w, http.StatusBadRequest, "this sign-in link is not valid; start again from the app")
	case errors.Is(err, access.ErrDeviceLimit):
		apiError(w, http.StatusConflict, "you have as many linked devices or sign-ins in progress as are allowed; remove one under Profile and start again from the app")
	case err != nil:
		logger.Error("device sign-in failed", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not start the sign-in")
	default:
		w.Header().Set("Cache-Control", "no-store")
		query := url.Values{"code": {code}, "state": {in.State}}
		httpx.WriteJSON(w, http.StatusOK, authorizationAnswer{Redirect: "http://127.0.0.1:" + strconv.Itoa(in.Port) + "/callback?" + query.Encode()})
	}
}

func (a *API) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	if !a.desktop.attempts.allow(attemptAddress(r), time.Now()) {
		apiError(w, http.StatusTooManyRequests, "too many attempts; wait a minute")
		return
	}
	var in deviceTokenRequest
	if !readJSON(w, r, maxDesktopBytes, &in) {
		return
	}
	var (
		d      access.Device
		tokens access.DeviceTokens
		err    error
	)
	switch in.Grant {
	case "code":
		d, tokens, err = a.access.RedeemDevice(r.Context(), in.Code, in.Verifier, in.Port)
	case "refresh":
		d, tokens, err = a.access.RefreshDevice(r.Context(), in.RefreshToken)
	default:
		apiError(w, http.StatusBadRequest, "grant must be code or refresh")
		return
	}
	switch {
	case errors.Is(err, access.ErrDeviceOff):
		apiError(w, http.StatusForbidden, "the desktop app is turned off for this deployment")
		return
	case errors.Is(err, access.ErrDeviceCode), errors.Is(err, access.ErrDeviceRequest):
		apiError(w, http.StatusBadRequest, "the sign-in did not complete; start again from the app")
		return
	case errors.Is(err, access.ErrDeviceUnknown), errors.Is(err, access.ErrDeviceExpired):
		apiError(w, http.StatusUnauthorized, "sign in again")
		return
	case err != nil:
		logger.Warn("device token exchange failed", logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not complete the sign-in")
		return
	}
	person := devicePerson{ID: d.Person, Email: d.Email}
	if p, perr := a.access.Principal(r.Context(), d.Person); perr == nil {
		person.Name, person.Email = p.Name, p.Email
	}
	now := time.Now()
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, deviceTokenAnswer{
		AccessToken: tokens.Access, ExpiresIn: int64(tokens.AccessExpires.Sub(now).Seconds()),
		RefreshToken: tokens.Refresh, RefreshExpiresIn: int64(tokens.RefreshExpires.Sub(now).Seconds()),
		Device: deviceView{Device: d, Current: true}, Person: person,
	})
}

func (a *API) handleDeviceRevoke(w http.ResponseWriter, r *http.Request) {
	if !a.desktop.attempts.allow(attemptAddress(r), time.Now()) {
		apiError(w, http.StatusTooManyRequests, "too many attempts; wait a minute")
		return
	}
	var in deviceRevokeRequest
	if !readJSON(w, r, maxDesktopBytes, &in) {
		return
	}
	if err := a.access.SignOutDevice(r.Context(), in.RefreshToken); err != nil && !errors.Is(err, access.ErrDeviceUnknown) {
		logger.Warn("device sign-out failed", logs.ErrAttr(err))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleDevices(w http.ResponseWriter, r *http.Request) {
	p, ok := a.caller(w, r)
	if !ok {
		return
	}
	if p.Kind != access.Person {
		apiError(w, http.StatusForbidden, "devices belong to people")
		return
	}
	owner := p.ID
	if r.URL.Query().Get("all") == "1" {
		if !a.access.HasRole(r.Context(), p, access.RoleAccessAdmin) {
			apiError(w, http.StatusForbidden, "access admins only")
			return
		}
		owner = ""
	}
	current := a.deviceOf(r)
	out := devicesAnswer{Devices: []deviceView{}}
	for _, d := range a.access.Devices(owner) {
		out.Devices = append(out.Devices, deviceView{Device: d, Current: d.ID == current})
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	p, ok := a.writer(w, r)
	if !ok {
		return
	}
	err := a.access.RevokeDevice(r.Context(), r.PathValue("id"), p)
	switch {
	case errors.Is(err, access.ErrDeviceNotFound), errors.Is(err, access.ErrDeviceForbidden):
		apiError(w, http.StatusNotFound, "no such device")
	case err != nil:
		logger.Error("device not revoked", logs.PrincipalAttr(p.ID), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not remove the device")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
