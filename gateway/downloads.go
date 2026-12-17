package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/sessions"
)

const (
	// A burst of requests to one host is one audit entry, written once the host has been quiet for this long.
	defaultDownloadQuiet = 10 * time.Second
	maxDownloadBurst     = 2 * time.Minute

	noDownloadsText     = "This session has no downloads: that takes the code pod size and access to downloads."
	downloadsNoTurnText = "No request is in progress in this session, so nothing can be downloaded."
	downloadUsage       = "name the host and the path to download: " + sessions.PathDownload + "/<host>/<path>"
)

var (
	downloadRequestHeaders = []string{"Accept", "Accept-Encoding", "Accept-Language", "Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Range", "User-Agent"}
	downloadResponseDrops  = []string{"Set-Cookie", "Alt-Svc", "Strict-Transport-Security"}
)

// Downloads lets code sessions fetch from the listed hosts through the gateway, with GET and HEAD only.
type Downloads struct {
	Hosts downloads.Hosts
	// Credentials are sent to their host in place of what the pod sent, keyed as downloads.Target names a host.
	Credentials map[string]downloads.Credential
	// Sensitive marks a session that downloads as having read sensitive data.
	Sensitive bool
	// Note is added to the instructions of a session that gets downloads.
	Note string

	transport http.RoundTripper
}

type download struct {
	key           downloadKey
	url           *url.URL
	authorization string
}

type downloadCtxKey struct{}

func (g *gateway) downloadsFor(s *sessions.Session) *sessions.Downloads {
	d := g.o.Downloads
	if d == nil || g.o.Access == nil || s.Harness == nil || s.Harness.Size != sessions.SizeCode || !s.Ceiling.Allows(downloads.Integration, access.Read) {
		return nil
	}
	return &sessions.Downloads{Note: d.Note}
}

// downloading returns who the session downloads for right now, or the principal it was refused for and why.
func (g *gateway) downloading(ctx context.Context, s *sessions.Session) (access.Principal, string) {
	speaker := s.Speaker()
	switch {
	case g.downloadsFor(s) == nil:
		return speaker, noDownloadsText
	case !s.Serving(time.Now()):
		return speaker, sessionClosedText
	case s.Turn == nil:
		return speaker, downloadsNoTurnText
	case speaker.IsZero():
		return speaker, "You are not allowed to do that."
	}
	d, denied := g.authorize(ctx, s, speaker, access.Request{Integration: downloads.Integration, Action: access.Read})
	if !d.Allow {
		return denied, denialText(d, denied, speaker)
	}
	return speaker, ""
}

// downloadTarget splits PathDownload/<host[:port]>/<path>, keeping the path as the pod escaped it.
func downloadTarget(u *url.URL) (host string, port int, upstream *url.URL, ok bool) {
	rest, found := strings.CutPrefix(u.EscapedPath(), sessions.PathDownload+"/")
	authority, escaped, _ := strings.Cut(rest, "/")
	if !found || authority == "" {
		return "", 0, nil, false
	}
	if !strings.Contains(authority, ":") {
		authority += ":443"
	}
	host, port, ok = connectTarget(authority)
	path, err := url.PathUnescape("/" + escaped)
	if !ok || err != nil {
		return "", 0, nil, false
	}
	return host, port, &url.URL{Scheme: "https", Host: downloads.Target(host, port), Path: path, RawPath: "/" + escaped, RawQuery: u.RawQuery}, true
}

func (g *gateway) handleDownload(w http.ResponseWriter, req *http.Request) {
	s := callerFrom(req).s
	host, port, upstream, ok := downloadTarget(req.URL)
	if !ok {
		http.Error(w, downloadUsage, http.StatusBadRequest)
		return
	}
	who, reason := g.downloading(req.Context(), s)
	listed := false
	if d := g.o.Downloads; d != nil {
		_, listed = d.Hosts.Route(host, port)
	}
	if reason == "" && !listed {
		reason = "Nothing can be downloaded from " + upstream.Host + ": it is not one of the download hosts."
	}
	key := downloadKey{session: s.ID, principal: who.ID, target: upstream.Host, reason: reason}
	if reason != "" {
		g.downloads.add(g, key, 0)
		http.Error(w, reason, http.StatusForbidden)
		return
	}
	d := g.o.Downloads
	if d.Sensitive && !g.c.BeginSensitive(req.Context(), s, downloads.Integration) {
		http.Error(w, notMarkedText, http.StatusServiceUnavailable)
		return
	}
	dl := download{key: key, url: upstream, authorization: req.Header.Get(sessions.HeaderUpstreamAuthorization)}
	if cred := d.Credentials[upstream.Host]; cred != nil {
		auth, err := cred.Authorization(req.Context())
		if err != nil {
			log.Printf("[gateway] %s: the credential for downloads from %s: %v", s.ID, upstream.Host, err)
			http.Error(w, "arbetern could not sign in to "+upstream.Host, http.StatusBadGateway)
			return
		}
		dl.authorization = auth
	}
	g.fetch.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), downloadCtxKey{}, dl)))
}

func (g *gateway) newDownloadProxy(d *Downloads) *httputil.ReverseProxy {
	transport := d.transport
	if transport == nil {
		transport = downloadTransport(d.Hosts)
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			dl, _ := pr.In.Context().Value(downloadCtxKey{}).(download)
			pr.Out.URL, pr.Out.Host = dl.url, dl.url.Host
			pr.Out.Body, pr.Out.ContentLength = http.NoBody, 0
			out := http.Header{}
			for _, name := range downloadRequestHeaders {
				if vals := pr.In.Header.Values(name); len(vals) > 0 {
					out[name] = vals
				}
			}
			if dl.authorization != "" {
				out.Set("Authorization", dl.authorization)
			}
			pr.Out.Header = out
		},
		FlushInterval: -1,
		Transport:     transport,
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusSwitchingProtocols {
				return errors.New("the host tried to switch protocols")
			}
			for _, name := range downloadResponseDrops {
				resp.Header.Del(name)
			}
			dl, _ := resp.Request.Context().Value(downloadCtxKey{}).(download)
			resp.Body = &countedBody{ReadCloser: resp.Body, done: func(n int64) { g.downloads.add(g, dl.key, n) }}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			dl, _ := req.Context().Value(downloadCtxKey{}).(download)
			if !errors.Is(err, context.Canceled) {
				log.Printf("[gateway] %s: download from %s: %v", dl.key.session, dl.key.target, err)
			}
			http.Error(w, "the host could not be reached", http.StatusBadGateway)
		},
	}
}

// The pod's own client checks lengths and digests, so a body goes through exactly as the host sent it.
func downloadTransport(hosts downloads.Hosts) *http.Transport {
	t := upstreamTransport()
	t.DisableCompression = true
	dialer := &net.Dialer{Timeout: tunnelDialTimeout, KeepAlive: 30 * time.Second, Control: tunnelControl}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, port, ok := connectTarget(addr); ok {
			if via, listed := hosts.Route(host, port); listed {
				addr = via
			}
		}
		return dialer.DialContext(ctx, network, addr)
	}
	return t
}

type countedBody struct {
	io.ReadCloser
	n    int64
	once sync.Once
	done func(int64)
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n += int64(n)
	return n, err
}

func (b *countedBody) Close() error {
	b.once.Do(func() { b.done(b.n) })
	return b.ReadCloser.Close()
}

type downloadKey struct {
	session, principal, target, reason string
}

type downloadTally struct {
	requests    int
	bytes       int64
	first, last time.Time
}

// downloadLog turns the many requests of one install or pull into one audit entry per host.
type downloadLog struct {
	mu   sync.Mutex
	open map[downloadKey]*downloadTally
}

func (l *downloadLog) add(g *gateway, k downloadKey, bytes int64) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.open[k]
	if t == nil {
		if len(l.open) == 0 {
			go l.flush(g)
		}
		t = &downloadTally{first: now}
		l.open[k] = t
	}
	t.requests++
	t.bytes += bytes
	t.last = now
}

func (l *downloadLog) flush(g *gateway) {
	quiet := g.o.downloadQuiet
	tick := time.NewTicker(quiet / 2)
	defer tick.Stop()
	for now := range tick.C {
		var due []access.Entry
		l.mu.Lock()
		for k, t := range l.open {
			if now.Sub(t.last) >= quiet || now.Sub(t.first) >= maxDownloadBurst {
				due = append(due, k.entry(t))
				delete(l.open, k)
			}
		}
		done := len(l.open) == 0
		l.mu.Unlock()
		for _, e := range due {
			g.audit(e)
		}
		if done {
			return
		}
	}
}

func (k downloadKey) entry(t *downloadTally) access.Entry {
	e := access.Entry{
		At: t.first, Session: k.session, Principal: k.principal, Tool: downloads.Integration, Integration: downloads.Integration,
		Action: access.Read, Args: k.target, TookMS: t.last.Sub(t.first).Milliseconds(),
	}
	if k.reason != "" {
		e.Kind, e.Reason, e.Detail = access.AuditDeny, k.reason, fmt.Sprintf("%d requests refused", t.requests)
		return e
	}
	e.Kind, e.Allowed, e.Detail = access.AuditTool, true, fmt.Sprintf("%d requests, %d bytes received", t.requests, t.bytes)
	return e
}
