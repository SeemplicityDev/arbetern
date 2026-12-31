package gateway

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/redact"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxFetchRequest  = 64 << 20
	maxPushRequest   = 512 << 20
	maxPushCommands  = 32
	maxPushHead      = 1 << 20
	maxPushHeadLines = 256
	maxPktLineLength = 65520
	maxSideBandLine  = 1000
	maxAdvertisement = 64 << 20
	maxPushRefusal   = 400
	maxPushAnswer    = 1 << 20
	refsTimeout      = 30 * time.Second
	pktFlush         = "0000"
	uploadPack       = "git-upload-pack"
	receivePack      = "git-receive-pack"
)

var (
	ownerRe    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	repoNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	branchRe   = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	objectIDRe = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	// refUpdateRe is the one shape git itself accepts: old id, new id and ref name, single spaces between.
	refUpdateRe = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64}) ([0-9a-f]{40}|[0-9a-f]{64}) (\S+)$`)

	errPktEnded     = errors.New("ended early")
	errPktMalformed = errors.New("has a malformed pkt-line")

	gitRequestHeaders  = []string{"Accept", "Content-Type", "Content-Encoding", "User-Agent", "Git-Protocol"}
	gitResponseHeaders = map[string]bool{"Content-Type": true, "Content-Length": true, "Cache-Control": true, "Expires": true, "Pragma": true, "Date": true}
)

type gitTarget struct {
	owner, name, op, query string
}

type (
	gitTargetKey struct{}
	gitAnswerKey struct{}
)

func newGitProxy(up *url.URL, transport http.RoundTripper) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			t, _ := pr.In.Context().Value(gitTargetKey{}).(gitTarget)
			pr.Out.URL = &url.URL{Scheme: up.Scheme, Host: up.Host, Path: up.Path + "/" + t.owner + "/" + t.name + ".git" + t.op, RawQuery: t.query}
			pr.Out.Host = up.Host
			out := http.Header{}
			for _, name := range gitRequestHeaders {
				if vals := pr.In.Header.Values(name); len(vals) > 0 {
					out[name] = vals
				}
			}
			pr.Out.Header = out
		},
		FlushInterval: -1,
		Transport:     transport,
		ModifyResponse: func(resp *http.Response) error {
			for name := range resp.Header {
				if !gitResponseHeaders[name] {
					delete(resp.Header, name)
				}
			}
			if resp.StatusCode == http.StatusSwitchingProtocols {
				return errors.New("the git host tried to switch protocols")
			}
			if answer, ok := resp.Request.Context().Value(gitAnswerKey{}).(*countedResponse); ok {
				answer.status, answer.ReadCloser = resp.StatusCode, resp.Body
				resp.Body = answer
			}
			// Without a length the client sees the end of a push only when its handler returns, after the branches it created are recorded.
			if strings.HasSuffix(resp.Request.URL.Path, "/"+receivePack) {
				resp.Header.Del("Content-Length")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				logger.Warn("git request failed", logs.ErrAttr(err))
			}
			http.Error(w, "the git host could not be reached", http.StatusBadGateway)
		},
	}
}

// gitAuth adds the upstream credential as each request leaves, since an app's token changes every hour.
type gitAuth struct {
	token func(context.Context) (string, error)
	next  http.RoundTripper
}

func (t gitAuth) RoundTrip(req *http.Request) (*http.Response, error) {
	token, err := t.token(req.Context())
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token)))
	return t.next.RoundTrip(req)
}

func (g *gateway) gitScope(ctx context.Context, s *sessions.Session) (sessions.GitScope, bool) {
	hook := g.c.Hooks(s.Kind).Git
	if hook == nil {
		return sessions.GitScope{}, false
	}
	scope := hook(ctx, s)
	return scope, !scope.Disabled && scope.Read != nil
}

func pushRefusal(s *sessions.Session, scope sessions.GitScope) string {
	switch {
	case scope.Push == nil:
		return "this session may not push"
	case s.Turn == nil:
		return "no request is in progress in this session, so nothing can be pushed"
	case s.Turn.ReadOnly:
		return "this task is read-only, so nothing can be pushed: a later task does the writing"
	}
	return ""
}

type gitCall struct {
	s      *sessions.Session
	target gitTarget
	push   bool
}

func (c gitCall) repo() string { return c.target.owner + "/" + c.target.name }

func (c gitCall) fetches(reason string) burst {
	return burst{
		session: c.s.ID, principal: c.s.Speaker().ID, tool: sessions.GitFetchTool, integration: sessions.GitIntegration,
		action: access.Read, target: c.repo(), reason: reason, detailPrefix: "clone or fetch: ",
	}
}

func (c gitCall) pushEntry(updates []refUpdate, declined map[string]string, reason string) access.Entry {
	e := access.Entry{
		Session: c.s.ID, Principal: c.s.Speaker().ID, Tool: sessions.GitPushTool, Integration: sessions.GitIntegration,
		Action: access.Write, Args: c.repo(), Detail: pushedBranches(updates, declined),
	}
	if reason != "" {
		e.Kind, e.Reason = access.AuditDeny, reason
		return e
	}
	e.Kind, e.Allowed = access.AuditTool, true
	return e
}

func pushedBranches(updates []refUpdate, declined map[string]string) string {
	names := make([]string, len(updates))
	for i, u := range updates {
		var notes []string
		if u.created {
			notes = append(notes, "new branch")
		}
		if why, refused := declined[u.ref]; refused {
			notes = append(notes, "refused by the git host: "+cmp.Or(why, "no reason given"))
		}
		names[i] = u.branch()
		if len(notes) > 0 {
			names[i] += " (" + strings.Join(notes, ", ") + ")"
		}
	}
	return text.Truncate(redact.Text(text.OneLine(strings.Join(names, ", "), maxAuditArgs)), maxAuditArgs)
}

type countedResponse struct {
	io.ReadCloser
	status int
	bytes  int64
	keep   int
	body   []byte
}

func (r *countedResponse) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.bytes += int64(n)
	if room := r.keep - len(r.body); room > 0 {
		r.body = append(r.body, p[:min(n, room)]...)
	}
	return n, err
}

func (r *countedResponse) ok() bool { return r.status/100 == 2 }

// A git host turns a ref update down inside an answer of status 200, so only its report says whether a push landed.
func (r *countedResponse) pushOutcome(caps []string) (declined map[string]string, unknown string) {
	switch {
	case !r.ok():
		return nil, fmt.Sprintf("the git host answered %d", r.status)
	case r.bytes > int64(len(r.body)):
		return nil, "the git host's answer was too long to read"
	}
	declined, err := declinedByHost(r.body, caps)
	if err != nil {
		return nil, "the git host's answer could not be read"
	}
	return declined, ""
}

func declinedByHost(answer []byte, caps []string) (map[string]string, error) {
	if !slices.Contains(caps, "report-status") && !slices.Contains(caps, "report-status-v2") {
		return nil, nil
	}
	report := answer
	if slices.Contains(caps, "side-band-64k") || slices.Contains(caps, "side-band") {
		report = nil
		err := eachPkt(answer, func(payload []byte) {
			if len(payload) > 0 && payload[0] == 1 {
				report = append(report, payload[1:]...)
			}
		})
		if err != nil {
			return nil, err
		}
	}
	declined := map[string]string{}
	err := eachPkt(report, func(payload []byte) {
		if update, ok := strings.CutPrefix(strings.TrimSuffix(string(payload), "\n"), "ng "); ok {
			ref, why, _ := strings.Cut(update, " ")
			declined[ref] = text.OneLine(why, maxPushRefusal)
		}
	})
	return declined, err
}

func eachPkt(data []byte, each func(payload []byte)) error {
	br := bufio.NewReader(bytes.NewReader(data))
	for {
		payload, flush, err := readPkt(br, nil)
		if err != nil || flush {
			return err
		}
		each(payload)
	}
}

func (g *gateway) refuseGit(w http.ResponseWriter, c gitCall, reason string) {
	g.noteGitRefusal(c, nil, reason)
	http.Error(w, reason, http.StatusForbidden)
}

// A refused read joins the tally of its repository, since git asks more than once; a refused push is an entry of its own.
func (g *gateway) noteGitRefusal(c gitCall, updates []refUpdate, reason string) {
	if c.push {
		logger.Warn("push refused", logs.SessionAttr(c.s.ID), logs.RepoAttr(c.target.owner, c.target.name), logs.ReasonAttr(reason))
		g.audit(c.pushEntry(updates, nil, reason))
		return
	}
	logger.Warn("clone or fetch refused", logs.SessionAttr(c.s.ID), logs.RepoAttr(c.target.owner, c.target.name), logs.ReasonAttr(reason))
	g.bursts.add(g, c.fetches(reason), 0)
}

func (g *gateway) noteGitUse(c gitCall, push pushHead, answer *countedResponse, took time.Duration) {
	switch {
	case !c.push:
		if answer.ok() {
			g.bursts.add(g, c.fetches(""), answer.bytes)
		}
	case len(push.updates) > 0:
		declined, unknown := answer.pushOutcome(push.caps)
		for _, u := range push.updates {
			if why, refused := declined[u.ref]; refused {
				logger.Warn("the git host refused a push", logs.SessionAttr(c.s.ID), logs.RepoAttr(c.target.owner, c.target.name), logs.BranchAttr(u.branch()), logs.ReasonAttr(why))
			}
		}
		e := c.pushEntry(push.updates, declined, "")
		e.TookMS = took.Milliseconds()
		if unknown != "" {
			e.Detail += "; " + unknown
		}
		g.audit(e)
	}
}

func (g *gateway) handleGit(w http.ResponseWriter, req *http.Request) {
	s := callerFrom(req).s
	// A session that is closing works out what it had not pushed, for which it may still ask what a repository has.
	asks := strings.HasSuffix(req.URL.Path, "/info/refs") && req.URL.Query().Get("service") == uploadPack && g.c.KeepsUnpushed(s)
	if !s.Serving(time.Now()) && (!asks || !s.State.Open()) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	target := gitTarget{owner: req.PathValue("owner"), name: strings.TrimSuffix(req.PathValue("repo"), ".git")}
	if !validRepo(target.owner, target.name) {
		http.Error(w, "not a repository path", http.StatusBadRequest)
		return
	}
	call := gitCall{s: s, target: target, push: strings.HasSuffix(req.URL.Path, "/"+receivePack) || req.URL.Query().Get("service") == receivePack}
	scope, ok := g.gitScope(req.Context(), s)
	if !ok {
		g.refuseGit(w, call, "this session has no git access")
		return
	}
	if g.git == nil {
		http.Error(w, "git access is not configured", http.StatusServiceUnavailable)
		return
	}
	if (scope.Owner != "" && !strings.EqualFold(target.owner, scope.Owner)) || !scope.Read(target.owner, target.name) {
		g.refuseGit(w, call, fmt.Sprintf("this session may not reach %s/%s", target.owner, target.name))
		return
	}
	if reason := pushRefusal(s, scope); call.push && reason != "" {
		g.refuseGit(w, call, reason)
		return
	}
	// The ref updates are read from the body as sent, so the host must not be told to decode it any other way.
	gzipped := false
	switch enc := strings.ToLower(strings.TrimSpace(strings.Join(req.Header.Values("Content-Encoding"), ","))); enc {
	case "", "identity":
	case "gzip":
		gzipped = true
	default:
		http.Error(w, "only gzip request bodies are supported", http.StatusUnsupportedMediaType)
		return
	}
	var push pushHead
	switch {
	case strings.HasSuffix(req.URL.Path, "/info/refs"):
		svc := req.URL.Query().Get("service")
		if svc != uploadPack && svc != receivePack {
			http.Error(w, "only smart HTTP is supported", http.StatusForbidden)
			return
		}
		target.op, target.query = "/info/refs", "service="+svc
		req.Body, req.ContentLength = http.NoBody, 0
	case strings.HasSuffix(req.URL.Path, "/"+receivePack):
		raw := http.MaxBytesReader(w, req.Body, maxPushRequest)
		head, body, err := readPush(raw, gzipped)
		if err != nil {
			g.refuseGit(w, call, text.OneLine(err.Error(), maxEndDetail))
			return
		}
		reason := g.judgePush(req.Context(), scope, target, head.updates)
		if reason == "" && !g.beginPush(req.Context(), s, scope, head) {
			reason = notRecordedText
		}
		if reason != "" {
			g.noteGitRefusal(call, head.updates, reason)
			_, _ = io.Copy(io.Discard, raw)
			if !refusePush(w, head, reason) {
				http.Error(w, reason, http.StatusForbidden)
			}
			return
		}
		push = head
		req.Body = body
		if gzipped {
			req.ContentLength = -1
			req.Header.Del("Content-Length")
		}
		target.op = "/" + receivePack
	default:
		req.Body = http.MaxBytesReader(w, req.Body, maxFetchRequest)
		target.op = "/" + uploadPack
	}
	if target.op != "/"+uploadPack || !gzipped {
		req.Header.Del("Content-Encoding")
	}
	g.c.NoteUse(req.Context(), s, sessions.GitIntegration, access.Read)
	// The client is told 502 unless the git host answers, and then its status replaces this one.
	answer := &countedResponse{status: http.StatusBadGateway}
	if len(push.updates) > 0 {
		answer.keep = maxPushAnswer
	}
	start := time.Now()
	ctx := context.WithValue(req.Context(), gitTargetKey{}, target)
	g.git.ServeHTTP(w, req.WithContext(context.WithValue(ctx, gitAnswerKey{}, answer)))
	g.noteGitUse(call, push, answer, time.Since(start))
	// Recorded before the handler returns, so the pod's next push already finds the branches this one created.
	if created := push.created(); scope.Created != nil && len(created) > 0 {
		g.recordCreated(req.Context(), s.ID, scope, target, created)
	}
}

func validRepo(owner, name string) bool {
	return ownerRe.MatchString(owner) && repoNameRe.MatchString(name) && name != "." && name != ".."
}

func validBranchName(b string) bool {
	return branchRe.MatchString(b) &&
		!strings.Contains(b, "..") && !strings.Contains(b, "//") &&
		!strings.HasPrefix(b, "/") && !strings.HasSuffix(b, "/") &&
		!strings.HasSuffix(b, ".") && !strings.HasSuffix(b, ".lock")
}

func isZeroID(id string) bool { return strings.Trim(id, "0") == "" }

type refUpdate struct {
	old, new, ref string
	created       bool
	refused       string
}

func (u refUpdate) branch() string { return strings.TrimPrefix(u.ref, "refs/heads/") }

type pushHead struct {
	updates []refUpdate
	caps    []string
}

func (p pushHead) created() []refUpdate {
	var out []refUpdate
	for _, u := range p.updates {
		if u.created {
			out = append(out, u)
		}
	}
	return out
}

func readPkt(br *bufio.Reader, raw *bytes.Buffer) (payload []byte, flush bool, err error) {
	size := make([]byte, 4)
	if _, err := io.ReadFull(br, size); err != nil {
		return nil, false, errPktEnded
	}
	if raw != nil {
		raw.Write(size)
	}
	if string(size) == pktFlush {
		return nil, true, nil
	}
	n, err := strconv.ParseUint(string(size), 16, 16)
	if err != nil || n < 4 || n > maxPktLineLength {
		return nil, false, errPktMalformed
	}
	payload = make([]byte, n-4)
	if _, err := io.ReadFull(br, payload); err != nil {
		return nil, false, errPktEnded
	}
	if raw != nil {
		raw.Write(payload)
	}
	return payload, false, nil
}

func readPush(body io.ReadCloser, gzipped bool) (pushHead, io.ReadCloser, error) {
	var r io.Reader = body
	if gzipped {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return pushHead{}, nil, fmt.Errorf("the push is not valid gzip: %w", err)
		}
		r = io.LimitReader(zr, maxPushRequest)
	}
	br := bufio.NewReader(r)
	var raw bytes.Buffer
	var p pushHead
	for lines := 1; ; lines++ {
		line, flush, err := readPkt(br, &raw)
		if err != nil {
			return pushHead{}, nil, fmt.Errorf("the push %w", err)
		}
		if flush {
			break
		}
		if lines > maxPushHeadLines || raw.Len() > maxPushHead {
			return pushHead{}, nil, errors.New("the push lists too many refs")
		}
		cmd, caps, _ := strings.Cut(strings.TrimSuffix(string(line), "\n"), "\x00")
		switch {
		case strings.HasPrefix(cmd, "shallow "):
			continue
		case strings.HasPrefix(cmd, "push-cert"):
			return pushHead{}, nil, errors.New("signed pushes are not supported")
		case len(p.updates) == maxPushCommands:
			return pushHead{}, nil, fmt.Errorf("a push may update at most %d refs", maxPushCommands)
		}
		m := refUpdateRe.FindStringSubmatch(cmd)
		if m == nil {
			return pushHead{}, nil, errors.New("the push has a malformed ref update")
		}
		if len(p.updates) == 0 {
			p.caps = strings.Fields(caps)
		}
		p.updates = append(p.updates, refUpdate{old: m[1], new: m[2], ref: m[3]})
	}
	if len(p.updates) == 0 {
		// git probes with a lone flush packet before it streams a push larger than its post buffer.
		if _, err := br.Peek(1); err != io.EOF {
			return pushHead{}, nil, errors.New("the push updates no ref")
		}
	}
	return p, readCloser{io.MultiReader(&raw, br), body}, nil
}

// judgePush stops at the first refusal: a scope's Push may act, as a project's binds its repository on its first push.
func (g *gateway) judgePush(ctx context.Context, scope sessions.GitScope, t gitTarget, updates []refUpdate) string {
	var tips map[string]string
	var tipsErr error
	if scope.Created != nil {
		var creates []string
		for _, u := range updates {
			if isZeroID(u.old) && !isZeroID(u.new) && strings.HasPrefix(u.ref, "refs/heads/") {
				creates = append(creates, u.ref)
			}
		}
		if len(creates) > 0 {
			tips, tipsErr = g.branchTips(ctx, t, creates)
		}
	}
	for i := range updates {
		u := &updates[i]
		reason := judgeUpdate(scope, t, u, tips, tipsErr)
		if reason == "" {
			continue
		}
		u.refused = text.OneLine(reason, maxPushRefusal)
		for j := i + 1; j < len(updates); j++ {
			updates[j].refused = "not pushed: another ref in this push was refused"
		}
		return u.refused
	}
	return ""
}

func (g *gateway) beginPush(ctx context.Context, s *sessions.Session, scope sessions.GitScope, p pushHead) bool {
	return scope.UnrecordedPush || len(p.updates) == 0 || g.c.BeginWrite(ctx, s, sessions.GitIntegration)
}

func judgeUpdate(scope sessions.GitScope, t gitTarget, u *refUpdate, tips map[string]string, tipsErr error) string {
	switch {
	case isZeroID(u.new):
		return "deleting " + u.ref + " is not allowed"
	case !strings.HasPrefix(u.ref, "refs/heads/") || !validBranchName(u.branch()):
		return "sessions may push only branches, not " + u.ref
	}
	u.created = isZeroID(u.old)
	if u.created && scope.Created != nil {
		if tipsErr != nil {
			logger.Warn("the branches of a repository could not be read before a push", logs.RepoAttr(t.owner, t.name), logs.ErrAttr(tipsErr))
			return "the git host could not be asked whether " + u.branch() + " exists; push again shortly"
		}
		// A branch the client did not know about still belongs to whoever created it.
		_, exists := tips[u.ref]
		u.created = !exists
	}
	if err := scope.Push(t.owner, t.name, u.branch(), u.created); err != nil {
		return err.Error()
	}
	return ""
}

func (g *gateway) recordCreated(ctx context.Context, id string, scope sessions.GitScope, t gitTarget, created []refUpdate) {
	ctx = context.WithoutCancel(ctx)
	refs := make([]string, len(created))
	for i, u := range created {
		refs[i] = u.ref
	}
	tips, err := g.branchTips(ctx, t, refs)
	if err != nil {
		logger.Error("the branches a push created could not be read, so they are not recorded", logs.SessionAttr(id), logs.RepoAttr(t.owner, t.name), logs.ErrAttr(err))
		return
	}
	for _, u := range created {
		// The git host refuses to create a branch that already exists, and such a branch must never become this conversation's.
		if tips[u.ref] != u.new {
			logger.Warn("a branch is not at the pushed commit, so it is not recorded", logs.SessionAttr(id), logs.RepoAttr(t.owner, t.name), logs.BranchAttr(u.branch()))
			continue
		}
		if err := scope.Created(ctx, t.owner, t.name, u.branch()); err != nil {
			logger.Error("a created branch could not be recorded", logs.SessionAttr(id), logs.RepoAttr(t.owner, t.name), logs.BranchAttr(u.branch()), logs.ErrAttr(err))
		}
	}
}

func (g *gateway) branchTips(ctx context.Context, t gitTarget, refs []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, refsTimeout)
	defer cancel()
	u := *g.gitUp
	u.Path += "/" + t.owner + "/" + t.name + ".git/info/refs"
	u.RawQuery = "service=" + uploadPack
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := g.gitRefs.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || ct != "application/x-"+uploadPack+"-advertisement" {
		return nil, fmt.Errorf("the git host answered %d with %q", resp.StatusCode, ct)
	}
	return readTips(io.LimitReader(resp.Body, maxAdvertisement), refs)
}

func readTips(r io.Reader, refs []string) (map[string]string, error) {
	br := bufio.NewReader(r)
	tips := map[string]string{}
	service := false
	for first := true; ; first = false {
		line, flush, err := readPkt(br, nil)
		switch {
		case err != nil:
			return nil, fmt.Errorf("the advertised refs %w", err)
		case flush && service:
			service = false
			continue
		case flush:
			return tips, nil
		}
		text := strings.TrimSuffix(string(line), "\n")
		if first && strings.HasPrefix(text, "# service=") {
			service = true
			continue
		}
		text, _, _ = strings.Cut(text, "\x00")
		id, ref, ok := strings.Cut(text, " ")
		if !ok || !objectIDRe.MatchString(id) {
			return nil, errors.New("the advertised refs have a malformed line")
		}
		if slices.Contains(refs, ref) {
			if tips[ref] = id; len(tips) == len(refs) {
				return tips, nil
			}
		}
	}
}

// git shows a push's refusal only in its own protocol: the body of an HTTP error never reaches the person or the model.
func refusePush(w http.ResponseWriter, p pushHead, reason string) bool {
	if !slices.Contains(p.caps, "report-status") && !slices.Contains(p.caps, "report-status-v2") {
		return false
	}
	report := []byte(pktLine("unpack ok\n"))
	for _, u := range p.updates {
		line := "ng " + u.ref + " " + cmp.Or(u.refused, reason) + "\n"
		if len(line)+4 > maxPktLineLength {
			return false
		}
		report = append(report, pktLine(line)...)
	}
	report = append(report, pktFlush...)
	limit := 0
	switch {
	case slices.Contains(p.caps, "side-band-64k"):
		limit = maxPktLineLength
	case slices.Contains(p.caps, "side-band"):
		limit = maxSideBandLine
	}
	out := report
	if limit > 0 {
		out = sideBand(nil, 2, []byte(reason+"\n"), limit)
		out = sideBand(out, 1, report, limit)
		out = append(out, pktFlush...)
	}
	w.Header().Set("Content-Type", "application/x-"+receivePack+"-result")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(out)
	return true
}

func pktLine(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

func sideBand(out []byte, band byte, data []byte, limit int) []byte {
	for len(data) > 0 {
		n := min(len(data), limit-5)
		out = fmt.Appendf(out, "%04x", n+5)
		out = append(out, band)
		out = append(out, data[:n]...)
		data = data[n:]
	}
	return out
}

type readCloser struct {
	io.Reader
	io.Closer
}
