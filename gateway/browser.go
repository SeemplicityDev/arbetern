package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const (
	tunnelDialTimeout = 10 * time.Second
	tunnelIdle        = 10 * time.Minute
	maxTunnelTarget   = 260
	loginTool         = "browser_login"
	proxyChallenge    = `Basic realm="arbetern"`

	noBrowserText       = "This session has no browser: that takes the code pod size and access to the browser."
	browserNoTurnText   = "No request is in progress in this session, so its browser is closed."
	browserReadOnlyText = "This task is read-only, and a browser can change data, so the browser is closed."
)

// defaultTunnelCheck is how often the session behind open tunnels is read again; a tunnel ends within it once its request does.
const defaultTunnelCheck = 15 * time.Second

// Browser serves the browser of a code session: a proxy to the listed hosts and, with Login, its sign-in.
type Browser struct {
	Hosts browser.Hosts
	// Login signs the browser in; nil leaves it signed out.
	Login browser.Login
	// Sensitive marks a session that uses the browser as having read sensitive data.
	Sensitive bool
	// Note is added to the instructions of a session that gets the browser.
	Note string

	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (g *gateway) browserFor(s *sessions.Session) *sessions.Browser {
	b := g.o.Browser
	if b == nil || g.o.Access == nil || s.Harness == nil || s.Harness.Size != sessions.SizeCode || !s.Ceiling.Allows(browser.Integration, access.Write) {
		return nil
	}
	return &sessions.Browser{Login: b.Login != nil, Note: b.Note}
}

// browsing returns who the session's browser acts for right now, or the principal it was refused for and why.
func (g *gateway) browsing(ctx context.Context, s *sessions.Session) (access.Principal, string) {
	speaker := s.Speaker()
	switch {
	case g.browserFor(s) == nil:
		return speaker, noBrowserText
	case !s.Serving(time.Now()):
		return speaker, sessionClosedText
	case s.Turn == nil:
		return speaker, browserNoTurnText
	case s.Turn.ReadOnly:
		return speaker, browserReadOnlyText
	case speaker.IsZero():
		return speaker, "You are not allowed to do that."
	}
	d, denied := g.authorize(ctx, s, speaker, access.Request{Integration: browser.Integration, Action: access.Write})
	if !d.Allow {
		return denied, denialText(d, denied, speaker)
	}
	return speaker, ""
}

func (g *gateway) handleBrowserLogin(w http.ResponseWriter, req *http.Request) {
	c := callerFrom(req)
	b := g.o.Browser
	if b == nil || b.Login == nil {
		writeError(w, http.StatusNotFound, "no browser sign-in is set up")
		return
	}
	who, reason := g.browsing(req.Context(), c.s)
	entry := access.Entry{Session: c.s.ID, Principal: who.ID, Tool: loginTool, Integration: browser.Integration, Action: access.Write}
	if reason != "" {
		entry.Kind, entry.Reason = access.AuditDeny, reason
		g.audit(entry)
		writeError(w, http.StatusForbidden, reason)
		return
	}
	state, expires, err := b.Login.State(req.Context())
	if err != nil {
		logger.Error("browser sign-in failed", logs.SessionAttr(c.s.ID), logs.ErrAttr(err))
		writeError(w, http.StatusBadGateway, "the browser could not be signed in")
		return
	}
	raw, err := json.Marshal(state)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the sign-in could not be encoded")
		return
	}
	entry.Kind, entry.Allowed = access.AuditTool, true
	g.audit(entry)
	writeJSON(w, sessions.BrowserLogin{State: raw, ExpiresAt: expires})
}

func (g *gateway) handleConnect(w http.ResponseWriter, req *http.Request) {
	token, ok := proxyToken(req.Header)
	if !ok {
		w.Header().Set("Proxy-Authenticate", proxyChallenge)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	leave, ok := g.limits.enter(sessions.HashToken(token), classBrowser)
	if !ok {
		w.Header().Set("Retry-After", "2")
		http.Error(w, "too many browser connections are open for this session", http.StatusTooManyRequests)
		return
	}
	defer leave()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), requestTimeout)
	defer cancel()
	c, status := g.resolve(ctx, token)
	if c == nil {
		if status == http.StatusUnauthorized {
			status = http.StatusForbidden
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	s := c.s
	host, port, ok := connectTarget(req.Host)
	if !ok {
		http.Error(w, "the target must be a host name and a port", http.StatusBadRequest)
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))
	who, reason := g.browsing(ctx, s)
	dial, listed := g.o.Browser.Hosts.Route(host, port)
	if reason == "" && !listed {
		reason = "The browser may not reach " + target + ": it is not one of the browser's hosts."
	}
	entry := access.Entry{Session: s.ID, Principal: who.ID, Tool: browser.Integration, Integration: browser.Integration, Action: access.Write, Args: target}
	if reason != "" {
		entry.Kind, entry.Reason = access.AuditDeny, reason
		g.audit(entry)
		http.Error(w, reason, http.StatusForbidden)
		return
	}
	if !g.c.BeginWrite(ctx, s, browser.Integration) {
		http.Error(w, notRecordedText, http.StatusForbidden)
		return
	}
	if g.o.Browser.Sensitive && !g.c.BeginSensitive(ctx, s, browser.Integration) {
		http.Error(w, notMarkedText, http.StatusServiceUnavailable)
		return
	}
	up, err := g.dialTunnel(ctx, dial)
	if err != nil {
		logger.Warn("browser connection failed", logs.SessionAttr(s.ID), logs.TargetAttr(dial), logs.ErrAttr(err))
		http.Error(w, "the host could not be reached", http.StatusBadGateway)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = up.Close()
		http.Error(w, "this connection cannot carry a tunnel", http.StatusInternalServerError)
		return
	}
	defer func() { _ = conn.Close(); _ = up.Close() }()
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if n := rw.Reader.Buffered(); n > 0 {
		if _, err := io.CopyN(up, rw.Reader, int64(n)); err != nil {
			return
		}
	}
	release := g.tunnels.add(g, s.ID, s.Turn.Key, conn, up)
	defer release()
	start := time.Now()
	sent, received := pipe(conn, up, tunnelIdle)
	entry.Kind, entry.Allowed, entry.TookMS = access.AuditTool, true, time.Since(start).Milliseconds()
	entry.Detail = fmt.Sprintf("%d bytes sent, %d received", sent, received)
	if dial != target {
		entry.Detail += " through " + dial
	}
	g.audit(entry)
}

func proxyToken(h http.Header) (string, bool) {
	v, ok := oneHeader(h, "Proxy-Authorization")
	scheme, cred, cut := strings.Cut(v, " ")
	if !ok || !cut || !strings.EqualFold(scheme, "Basic") {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cred))
	if err != nil {
		return "", false
	}
	_, token, ok := strings.Cut(string(raw), ":")
	return token, ok && token != "" && len(token) <= maxTokenLength
}

func connectTarget(authority string) (host string, port int, ok bool) {
	if len(authority) > maxTunnelTarget {
		return "", 0, false
	}
	h, p, err := net.SplitHostPort(authority)
	if err != nil || h == "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return "", 0, false
	}
	return strings.TrimSuffix(strings.ToLower(h), "."), n, true
}

func (g *gateway) dialTunnel(ctx context.Context, addr string) (net.Conn, error) {
	if dial := g.o.Browser.dial; dial != nil {
		return dial(ctx, "tcp", addr)
	}
	d := net.Dialer{Timeout: tunnelDialTimeout, KeepAlive: 30 * time.Second, Control: tunnelControl}
	return d.DialContext(ctx, "tcp", addr)
}

// Listed hosts may resolve to private addresses (a PrivateLink endpoint), but never to this pod or the cloud's metadata service.
func tunnelControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return fmt.Errorf("refusing to connect to %s", host)
	}
	return nil
}

// pipe copies both ways until either side ends or neither has sent anything for idle.
func pipe(client, upstream net.Conn, idle time.Duration) (sent, received int64) {
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var wg sync.WaitGroup
	carry := func(dst, src net.Conn, n *int64) {
		defer wg.Done()
		defer func() { _ = client.Close(); _ = upstream.Close() }()
		buf := make([]byte, 32<<10)
		for {
			_ = src.SetReadDeadline(time.Now().Add(idle))
			r, err := src.Read(buf)
			if r > 0 {
				last.Store(time.Now().UnixNano())
				_ = dst.SetWriteDeadline(time.Now().Add(idle))
				w, werr := dst.Write(buf[:r])
				*n += int64(w)
				if werr != nil {
					return
				}
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < idle {
				continue
			}
			if err != nil {
				return
			}
		}
	}
	wg.Add(2)
	go carry(upstream, client, &sent)
	go carry(client, upstream, &received)
	wg.Wait()
	return sent, received
}

type tunnels struct {
	mu   sync.Mutex
	open map[string]*turnTunnels
}

type turnTunnels struct {
	turn  string
	conns map[net.Conn]bool
}

// add keeps conns open until release, and closes them once the turn they belong to is over.
func (t *tunnels) add(g *gateway, session, turn string, conns ...net.Conn) (release func()) {
	t.mu.Lock()
	grp := t.open[session]
	if grp != nil && grp.turn != turn {
		grp.closeAll()
		grp = nil
	}
	if grp == nil {
		grp = &turnTunnels{turn: turn, conns: map[net.Conn]bool{}}
		t.open[session] = grp
		go g.watchTunnels(session, grp)
	}
	for _, c := range conns {
		grp.conns[c] = true
	}
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		for _, c := range conns {
			delete(grp.conns, c)
		}
		if len(grp.conns) == 0 && t.open[session] == grp {
			delete(t.open, session)
		}
	}
}

func (t *tunnels) holds(session string, grp *turnTunnels) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.open[session] == grp
}

func (t *tunnels) end(session string, grp *turnTunnels) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open[session] == grp {
		delete(t.open, session)
	}
	grp.closeAll()
}

func (grp *turnTunnels) closeAll() {
	for c := range grp.conns {
		_ = c.Close()
	}
}

func (g *gateway) watchTunnels(session string, grp *turnTunnels) {
	tick := time.NewTicker(g.o.tunnelCheck)
	defer tick.Stop()
	for range tick.C {
		if !g.tunnels.holds(session, grp) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		s, err := g.c.Get(ctx, session)
		cancel()
		if err != nil && !errors.Is(err, sessions.ErrNotFound) {
			continue
		}
		if err != nil || !s.Serving(time.Now()) || s.Turn == nil || s.Turn.Key != grp.turn {
			g.tunnels.end(session, grp)
			return
		}
	}
}
