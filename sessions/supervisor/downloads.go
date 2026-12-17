package supervisor

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/sessions"
)

const (
	downloadCertLife = 7 * 24 * time.Hour
	// Below what the gateway lets one session have open, so a burst waits here instead of being refused there.
	downloadsAtOnce   = 24
	maxLeafCerts      = 256
	onlyHTTPSText     = "This session's proxy fetches https addresses only."
	onlyDownloadsText = "Only downloads go through this session's proxy: it serves GET and HEAD, and refuses requests that send data."
)

var (
	systemBundles = []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/cert.pem"}
	// The gateway refuses requests that carry these, and a download needs none of them.
	downloadHeaderDrops = []string{"Authorization", "Cookie", "Origin", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Proxy-Authorization", "Proxy-Connection", "Connection", "Upgrade", "Te", "Trailer", "Transfer-Encoding", "Keep-Alive"}
)

// downloadProxy is the https proxy of a session's commands: it reads each request and fetches it through the gateway,
// which decides what may be downloaded. Clients trust it through a certificate authority made for this session alone.
type downloadProxy struct {
	gateway string
	token   string
	client  *http.Client
	note    string
	url     string
	caFile  string
	bundle  string

	ca      *x509.Certificate
	caKey   *ecdsa.PrivateKey
	leafKey *ecdsa.PrivateKey
	slots   chan struct{}
	inner   *connListener
	servers []*http.Server

	mu     sync.Mutex
	leaves map[string]*tls.Certificate
}

type proxiedConn struct {
	net.Conn
	target string
}

type proxyTargetKey struct{}

type connListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
	addr  net.Addr
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *connListener) Addr() net.Addr { return l.addr }

// setUpDownloads starts the proxy on a loopback port and writes the certificates its clients trust it by.
func setUpDownloads(cfg Config, d *sessions.Downloads) (*downloadProxy, error) {
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "arbetern session downloads"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(downloadCertLife),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(cfg.Home, ".config", "arbetern", "downloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	p := &downloadProxy{
		gateway: strings.TrimRight(cfg.Gateway, "/"), token: cfg.Token, note: d.Note,
		// A redirect goes back to the client, which asks for the new address through this proxy like any other.
		client: &http.Client{Transport: directTransport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		caFile: filepath.Join(dir, "ca.pem"), bundle: filepath.Join(dir, "bundle.pem"),
		ca: ca, caKey: caKey, leafKey: leafKey, slots: make(chan struct{}, downloadsAtOnce), leaves: map[string]*tls.Certificate{},
	}
	if err := writeReadOnly(p.caFile, caPEM); err != nil {
		return nil, err
	}
	if err := writeReadOnly(p.bundle, append(systemRoots(), caPEM...)); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p.url = "http://" + ln.Addr().String()
	p.inner = &connListener{conns: make(chan net.Conn), done: make(chan struct{}), addr: ln.Addr()}
	outer := &http.Server{Handler: http.HandlerFunc(p.accept), ReadHeaderTimeout: 30 * time.Second}
	inner := &http.Server{
		Handler: http.HandlerFunc(p.fetch), ReadHeaderTimeout: 30 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			pc, _ := c.(proxiedConn)
			return context.WithValue(ctx, proxyTargetKey{}, pc.target)
		},
	}
	p.servers = []*http.Server{outer, inner}
	go func() { _ = outer.Serve(ln) }()
	go func() { _ = inner.Serve(p.inner) }()
	return p, nil
}

func (p *downloadProxy) close() {
	for _, srv := range p.servers {
		_ = srv.Close()
	}
}

func systemRoots() []byte {
	for _, path := range append([]string{os.Getenv("SSL_CERT_FILE")}, systemBundles...) {
		if path == "" {
			continue
		}
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			if raw[len(raw)-1] != '\n' {
				raw = append(raw, '\n')
			}
			return raw
		}
	}
	return nil
}

// direct lists what is reached without the proxy: the pod itself and the gateway.
func (p *downloadProxy) direct() string {
	skip := "127.0.0.1,localhost,::1"
	if u, err := url.Parse(p.gateway); err == nil && u.Hostname() != "" {
		skip += "," + u.Hostname()
	}
	return skip
}

// env points the commands of the session at the proxy and at the certificates that vouch for it.
func (p *downloadProxy) env() []string {
	skip := p.direct()
	return []string{
		"HTTPS_PROXY=" + p.url, "https_proxy=" + p.url, "NO_PROXY=" + skip, "no_proxy=" + skip,
		"SSL_CERT_FILE=" + p.bundle, "REQUESTS_CA_BUNDLE=" + p.bundle, "CURL_CA_BUNDLE=" + p.bundle, "PIP_CERT=" + p.bundle,
		"CARGO_HTTP_CAINFO=" + p.bundle, "NODE_EXTRA_CA_CERTS=" + p.caFile,
	}
}

func (p *downloadProxy) accept(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodConnect {
		http.Error(w, onlyHTTPSText, http.StatusBadRequest)
		return
	}
	host, port, err := net.SplitHostPort(req.Host)
	n, perr := strconv.Atoi(port)
	if err != nil || perr != nil || host == "" || n < 1 || n > 65535 {
		http.Error(w, "the target must be a host name and a port", http.StatusBadRequest)
		return
	}
	target := strings.TrimSuffix(strings.ToLower(host), ".")
	if n != 443 {
		target = net.JoinHostPort(target, port)
	}
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "this connection cannot carry a tunnel", http.StatusInternalServerError)
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	secure := tls.Server(conn, &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			return p.leaf(orDefault(hello.ServerName, host))
		},
	})
	select {
	case p.inner.conns <- proxiedConn{Conn: secure, target: target}:
	case <-p.inner.done:
		_ = conn.Close()
	}
}

func (p *downloadProxy) leaf(name string) (*tls.Certificate, error) {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	p.mu.Lock()
	defer p.mu.Unlock()
	if cert := p.leaves[name]; cert != nil {
		return cert, nil
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name},
		NotBefore: p.ca.NotBefore, NotAfter: p.ca.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(name); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{name}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, p.ca, &p.leafKey.PublicKey, p.caKey)
	if err != nil {
		return nil, err
	}
	if len(p.leaves) >= maxLeafCerts {
		clear(p.leaves)
	}
	cert := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: p.leafKey}
	p.leaves[name] = cert
	return cert, nil
}

func (p *downloadProxy) fetch(w http.ResponseWriter, req *http.Request) {
	target, _ := req.Context().Value(proxyTargetKey{}).(string)
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		http.Error(w, onlyDownloadsText, http.StatusMethodNotAllowed)
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-req.Context().Done():
		return
	}
	resp, err := p.ask(req, target)
	if err != nil {
		if req.Context().Err() == nil {
			http.Error(w, "this session's gateway could not be reached: "+err.Error(), http.StatusBadGateway)
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	header := w.Header()
	for name, vals := range resp.Header {
		if !slices.Contains(downloadHeaderDrops, name) {
			header[name] = vals
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(flushing{w}, resp.Body)
}

// ask sends the request to the gateway; its own Authorization header names the session, so the client's travels beside it.
func (p *downloadProxy) ask(req *http.Request, target string) (*http.Response, error) {
	out, err := http.NewRequestWithContext(req.Context(), req.Method, p.gateway+sessions.PathDownload+"/"+target+req.URL.RequestURI(), nil)
	if err != nil {
		return nil, err
	}
	for name, vals := range req.Header {
		if !slices.Contains(downloadHeaderDrops, name) {
			out.Header[name] = vals
		}
	}
	if auth := req.Header.Get("Authorization"); auth != "" {
		out.Header.Set(sessions.HeaderUpstreamAuthorization, auth)
	}
	out.Header.Set("Authorization", "Bearer "+p.token)
	return p.client.Do(out)
}

type flushing struct{ w http.ResponseWriter }

func (f flushing) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
	return n, err
}

var errNoDownloads = errors.New("the session has no downloads")

// downloadsFile is what the session tells the container engine beside it about downloads; the engine waits for it.
type downloadsFile struct {
	Proxy   string `json:"proxy,omitempty"`
	Bundle  string `json:"bundle,omitempty"`
	NoProxy string `json:"no_proxy,omitempty"`
}

func (p *downloadProxy) file() downloadsFile {
	if p == nil {
		return downloadsFile{}
	}
	return downloadsFile{Proxy: p.url, Bundle: p.bundle, NoProxy: p.direct()}
}

func (f downloadsFile) check() error {
	if f.Proxy == "" {
		return errNoDownloads
	}
	if _, err := os.Stat(f.Bundle); err != nil {
		return fmt.Errorf("the certificates of the session's downloads are not readable here: %w", err)
	}
	return nil
}
