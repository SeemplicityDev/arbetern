package gateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const (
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
	burst         burst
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
	requests := burst{
		session: s.ID, principal: who.ID, tool: downloads.Integration, integration: downloads.Integration,
		action: access.Read, target: upstream.Host, reason: reason,
	}
	if reason != "" {
		g.bursts.add(g, requests, 0)
		http.Error(w, reason, http.StatusForbidden)
		return
	}
	d := g.o.Downloads
	if d.Sensitive && !g.c.BeginSensitive(req.Context(), s, downloads.Integration) {
		http.Error(w, notMarkedText, http.StatusServiceUnavailable)
		return
	}
	dl := download{burst: requests, url: upstream, authorization: req.Header.Get(sessions.HeaderUpstreamAuthorization)}
	if cred := d.Credentials[upstream.Host]; cred != nil {
		auth, err := cred.Authorization(req.Context())
		if err != nil {
			logger.Error("no credential for a download host", logs.SessionAttr(s.ID), logs.TargetAttr(upstream.Host), logs.ErrAttr(err))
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
			resp.Body = &countedBody{ReadCloser: resp.Body, done: func(n int64) { g.bursts.add(g, dl.burst, n) }}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			dl, _ := req.Context().Value(downloadCtxKey{}).(download)
			if !errors.Is(err, context.Canceled) {
				logger.Warn("download failed", logs.SessionAttr(dl.burst.session), logs.TargetAttr(dl.burst.target), logs.ErrAttr(err))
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
