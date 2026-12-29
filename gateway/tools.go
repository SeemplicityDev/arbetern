package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/redact"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	slackIntegration   = "slack"
	defaultToolTimeout = 60 * time.Second
	maxToolTimeout     = 15 * time.Minute
	maxAuditArgs       = 2000
	maxSummary         = 12000
	maxSummaryArgs     = 24
	maxToolName        = 64

	sessionClosedText = "This session is not running, so its tools are closed."
	noTurnText        = "No request is in progress in this session, so no tool can be called."
	tooLargeToAskText = "A person has to confirm this call, and it has too many or too large arguments to show them whole, so it was not made. Make the call smaller, or tell the person what to do by hand."
	movedOnText       = "The session moved on while this call waited, so it was not made."
	notRecordedText   = "The session is ending, or this change could not be recorded before it ran, so it was not made."
	notConfirmedText  = "The person did not confirm this call, so it was not made. Do not repeat it unless they ask again."
	notMarkedText     = "This integration's data is marked sensitive, and that this session reads it could not be recorded, so the call was not made. Call it again."
	readOnlyText      = "This task is read-only, so tools that change anything are refused. Finish it with what you can read; a later task does the writing."
	otherItemText     = "This run works on one %s item, %s, and changes no other, so this call was not made."
)

func (g *gateway) handleMCP(w http.ResponseWriter, req *http.Request) {
	c := callerFrom(req)
	body, ok := readBody(w, req, maxBodyBytes)
	if !ok {
		return
	}
	srv := rpcServer{
		instructions: g.o.Instructions,
		tools:        func() []sessions.Tool { return g.toolset(c.s).list() },
		call: func(ctx context.Context, name string, args json.RawMessage) (string, bool) {
			return g.callTool(ctx, c.s.ID, name, args)
		},
	}
	code, resp := srv.serve(req.Context(), body)
	if code == http.StatusAccepted {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(resp)
}

type toolset struct {
	hook  []sessions.Tool
	specs []sessions.ToolSpec
	// onRequest are the tools the session's plan left out of its list; with any, the list gains the lookup tools.
	onRequest []sessions.ToolSpec
}

func action(spec sessions.ToolSpec) access.Action {
	if spec.Write {
		return access.Write
	}
	return access.Read
}

func (g *gateway) toolset(s *sessions.Session) toolset {
	var set toolset
	taken := map[string]bool{}
	if tools := g.c.Hooks(s.Kind).Tools; tools != nil {
		for _, t := range tools(s) {
			if t.Name != "" && !taken[t.Name] {
				taken[t.Name] = true
				set.hook = append(set.hook, t)
			}
		}
	}
	if g.o.Toolbox == nil || g.o.Access == nil || s.Harness == nil || len(s.Harness.Tools) == 0 {
		return set
	}
	if len(s.Harness.OnRequest) > 0 {
		taken[sessions.FindToolsTool], taken[sessions.CallToolTool] = true, true
	}
	for _, spec := range g.o.Toolbox.Tools() {
		listed := slices.Contains(s.Harness.Tools, spec.Name)
		if spec.Name == "" || taken[spec.Name] || (!listed && !slices.Contains(s.Harness.OnRequest, spec.Name)) || !s.Ceiling.Allows(spec.Integration, action(spec)) {
			continue
		}
		if spec.Sensitive && !s.MayReadSensitive() {
			continue
		}
		taken[spec.Name] = true
		if listed {
			set.specs = append(set.specs, spec)
		} else {
			set.onRequest = append(set.onRequest, spec)
		}
	}
	return set
}

func schemaOrEmpty(schema json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(schema)) == 0 || !json.Valid(schema) {
		return emptySchema
	}
	return schema
}

func (t toolset) list() []sessions.Tool {
	out := make([]sessions.Tool, 0, len(t.hook)+len(t.specs))
	for _, h := range t.hook {
		out = append(out, sessions.Tool{Name: h.Name, Description: h.Description, Schema: schemaOrEmpty(h.Schema)})
	}
	if len(t.onRequest) > 0 {
		out = append(out, lookupTools...)
	}
	for _, s := range t.specs {
		out = append(out, sessions.Tool{Name: s.Name, Description: s.Description, Schema: schemaOrEmpty(s.Schema)})
	}
	return out
}

func (t toolset) isHook(name string) bool {
	return slices.ContainsFunc(t.hook, func(h sessions.Tool) bool { return h.Name == name })
}

func (t toolset) spec(name string) (sessions.ToolSpec, bool) {
	i := slices.IndexFunc(t.specs, func(s sessions.ToolSpec) bool { return s.Name == name })
	if i < 0 {
		return sessions.ToolSpec{}, false
	}
	return t.specs[i], true
}

func (g *gateway) live(ctx context.Context, id string) *sessions.Session {
	s, err := g.c.Get(ctx, id)
	if err != nil || !s.Serving(time.Now()) {
		return nil
	}
	return s
}

// callTool reads the session afresh, so the speaker, the ceiling and the harness are the stored ones and not a cached copy.
func (g *gateway) callTool(ctx context.Context, id, name string, raw json.RawMessage) (string, bool) {
	if ctx.Err() != nil {
		return "The request ran out of time before this call started.", true
	}
	s := g.live(ctx, id)
	if s == nil {
		return sessionClosedText, true
	}
	if s.Turn == nil {
		return noTurnText, true
	}
	args, fields, ok := canonicalArgs(raw)
	if !ok {
		return "The arguments must be one JSON object that names each argument once.", true
	}
	set := g.toolset(s)
	switch {
	case set.isHook(name):
		return g.callHook(ctx, s, name, args)
	case set.isLookup(name):
		return g.callLookup(ctx, s, set, name, args)
	}
	spec, ok := set.spec(name)
	if !ok {
		return clean(name, maxToolName) + " is not available in this session.", true
	}
	return g.callIntegration(ctx, s, spec, args, fields)
}

func foldKey(k string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		low := r
		for c := unicode.SimpleFold(r); c != r; c = unicode.SimpleFold(c) {
			low = min(low, c)
		}
		return low
	}, k))
}

// canonicalArgs rewrites the arguments so the call that is authorised, confirmed and run is byte for byte the same,
// and refuses names that differ only in case, which a tool's decoder would read as one argument.
func canonicalArgs(raw json.RawMessage) (json.RawMessage, map[string]json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, nil, false
	}
	fields := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		f := foldKey(k)
		if _, twice := fields[f]; twice {
			return nil, nil, false
		}
		fields[f] = v
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, nil, false
	}
	return out, fields, true
}

func stringArg(fields map[string]json.RawMessage, names ...string) (value string, ok bool) {
	for _, name := range names {
		raw, present := fields[name]
		if !present || bytes.Equal(bytes.TrimSpace(raw), nullID) {
			continue
		}
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return "", false
		}
		v = strings.TrimSpace(v)
		switch {
		case v == "":
		case value != "" && v != value:
			return "", false
		default:
			value = v
		}
	}
	return value, true
}

// A call that names its channel or repository in two different ways is refused.
func resources(spec sessions.ToolSpec, s *sessions.Session, fields map[string]json.RawMessage, declared map[string]string) (map[string]string, bool) {
	res := map[string]string{}
	channel, ok := stringArg(fields, "channel", "channel_id")
	if !ok {
		return nil, false
	}
	switch linked := declared[access.ResourceChannel]; {
	case linked == "":
	case channel != "" && channel != linked:
		return nil, false
	default:
		channel = linked
	}
	if channel == "" && spec.Integration == slackIntegration {
		channel = s.Channel
	}
	if channel != "" {
		res[access.ResourceChannel] = channel
	}
	repo, ok := stringArg(fields, "repo", "repository")
	if !ok {
		return nil, false
	}
	owner, ok := stringArg(fields, "owner")
	if !ok {
		return nil, false
	}
	switch named, _, full := strings.Cut(repo, "/"); {
	case repo == "":
	case full && owner != "" && !strings.EqualFold(named, owner):
		return nil, false
	case !full && owner != "":
		res[access.ResourceRepo] = owner + "/" + repo
	default:
		res[access.ResourceRepo] = repo
	}
	return res, true
}

func namesOtherItem(s *sessions.Session, spec sessions.ToolSpec, declared map[string]string) bool {
	source := s.Ref[sessions.RefItemSource]
	if source == "" || action(spec) != access.Write {
		return false
	}
	named, ok := declared[sessions.ItemResource(source)]
	return ok && named != s.Ref[sessions.RefItem]
}

// Arguments can carry what a sensitive read returned, so a sensitive call, and any call after one, keeps them only
// in the shape a recorder gives them, such as a statement's fingerprint.
func (g *gateway) auditArgs(s *sessions.Session, tool string, sensitive bool, args json.RawMessage) string {
	shown := string(args)
	if r, ok := g.o.Toolbox.(sessions.ArgRecorder); ok {
		shown = r.RecordArgs(tool, args)
	}
	if (sensitive || s.Withholds()) && shown == string(args) {
		return fmt.Sprintf("<%d bytes withheld>", len(args))
	}
	return text.Truncate(redact.Text(shown), maxAuditArgs)
}

func (g *gateway) audit(e access.Entry) {
	if g.o.Audit != nil {
		g.o.Audit.Record(e)
	}
}

// authorize asks for the speaker and, when someone else opened the session, for the opener too: a session never reaches further than its opener.
func (g *gateway) authorize(ctx context.Context, s *sessions.Session, speaker access.Principal, r access.Request) (d access.Decision, denied access.Principal) {
	d = g.o.Access.Authorize(ctx, speaker, r)
	if !d.Allow || speaker.ID == s.Opener.ID {
		return d, speaker
	}
	od := g.o.Access.Authorize(ctx, s.Opener, r)
	if !od.Allow {
		return od, s.Opener
	}
	d.Confirm = d.Confirm || od.Confirm
	return d, speaker
}

func denialText(d access.Decision, denied, speaker access.Principal) string {
	switch {
	case denied.ID != speaker.ID:
		return "This session cannot do that: the person who opened it is not allowed to, and a session never reaches further than its opener."
	case strings.TrimSpace(d.Reason) == "":
		return "You are not allowed to do that."
	}
	return d.Reason
}

func (g *gateway) callIntegration(ctx context.Context, s *sessions.Session, spec sessions.ToolSpec, args json.RawMessage, fields map[string]json.RawMessage) (string, bool) {
	speaker := s.Speaker()
	if speaker.IsZero() {
		return "You are not allowed to do that.", true
	}
	var declared map[string]string
	if rs, ok := g.o.Toolbox.(sessions.Resourcer); ok {
		if declared, ok = rs.Resources(spec.Name, args); !ok {
			return "This call names what it reaches in a way that cannot be read, so it was not made.", true
		}
	}
	res, ok := resources(spec, s, fields, declared)
	if !ok {
		return "Name the channel and the repository once each, as text.", true
	}
	entry := access.Entry{Session: s.ID, Principal: speaker.ID, Tool: spec.Name, Integration: spec.Integration, Action: action(spec), Args: g.auditArgs(s, spec.Name, spec.Sensitive, args)}
	if s.Turn.ReadOnly && action(spec) == access.Write {
		e := entry
		e.Kind, e.Reason = access.AuditDeny, "read-only task"
		g.audit(e)
		return readOnlyText, true
	}
	if namesOtherItem(s, spec, declared) {
		e := entry
		e.Kind, e.Reason = access.AuditDeny, "not the run's item"
		g.audit(e)
		return fmt.Sprintf(otherItemText, clean(s.Ref[sessions.RefItemSource], maxToolName), clean(s.Ref[sessions.RefItem], maxToolName)), true
	}
	r := access.Request{Integration: spec.Integration, Action: action(spec), Tool: spec.Name, Resource: res}
	d, denied := g.authorize(ctx, s, speaker, r)
	if req, ok := g.o.Toolbox.(sessions.Requirer); ok && d.Allow {
		for _, extra := range req.Requires(spec.Name, args) {
			if !s.Ceiling.Allows(extra.Integration, extra.Action) {
				d, denied = access.Decision{Reason: "This call also needs " + clean(extra.Integration, maxToolName) + ", which this session may not use."}, speaker
				break
			}
			ed, who := g.authorize(ctx, s, speaker, extra)
			if !ed.Allow {
				d, denied = ed, who
				break
			}
			// A second write the call carries is confirmed like a tool that always asks: by a person, never by a service.
			d.Confirm = d.Confirm || ed.Confirm || (extra.Action == access.Write && speaker.Kind == access.Person)
		}
	}
	if !d.Allow {
		e := entry
		e.Kind, e.Principal, e.Reason = access.AuditDeny, denied.ID, d.Reason
		g.audit(e)
		return denialText(d, denied, speaker), true
	}
	if d.Confirm || (spec.Confirm && speaker.Kind == access.Person) {
		if problem := g.confirm(ctx, s, speaker, spec, args, fields, entry); problem != "" {
			return problem, true
		}
		// The wait can be long: what held when the person was asked must still hold when they answered.
		cur := g.live(context.WithoutCancel(ctx), s.ID)
		if cur == nil || cur.Turn == nil || cur.Speaker().ID != speaker.ID || !cur.Ceiling.Allows(spec.Integration, action(spec)) {
			return movedOnText, true
		}
		s = cur
		if again, who := g.authorize(context.WithoutCancel(ctx), s, speaker, r); !again.Allow {
			e := entry
			e.Kind, e.Principal, e.Reason = access.AuditDeny, who.ID, again.Reason
			g.audit(e)
			return denialText(again, who, speaker), true
		}
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = defaultToolTimeout
	}
	if action(spec) == access.Write {
		// Recorded before the write, not after: a run that is interrupted and started again must be able to tell.
		wctx, done := detached(ctx, requestTimeout)
		ok := g.c.BeginWrite(wctx, s, spec.Integration)
		done()
		if !ok {
			return notRecordedText, true
		}
	}
	if spec.Sensitive {
		// Recorded before the read, so every event that can carry its result is stored without text.
		sctx, done := detached(ctx, requestTimeout)
		ok := g.c.BeginSensitive(sctx, s, spec.Integration)
		done()
		if !ok {
			return notMarkedText, true
		}
	}
	tctx, cancel := detached(ctx, min(timeout, maxToolTimeout))
	defer cancel()
	start := time.Now()
	out, failed := g.o.Toolbox.Call(tctx, sessions.ToolCall{Session: s, Speaker: speaker, Name: spec.Name, Args: args, State: g.c.State(s.ID), Sensitive: spec.Sensitive})
	entry.Kind, entry.Allowed, entry.TookMS = access.AuditTool, true, time.Since(start).Milliseconds()
	if failed {
		entry.Detail = "failed"
	}
	g.audit(entry)
	nctx, done := detached(ctx, requestTimeout)
	defer done()
	g.c.NoteUse(nctx, s, spec.Integration, action(spec))
	return out, failed
}

func (g *gateway) confirm(ctx context.Context, s *sessions.Session, speaker access.Principal, spec sessions.ToolSpec, args json.RawMessage, fields map[string]json.RawMessage, entry access.Entry) string {
	if extra := undeclared(spec.Schema, fields); len(extra) > 0 {
		return "A person has to confirm this call, and it carries arguments the tool does not take (" + strings.Join(extra, ", ") + "), so it was not made. Send only the tool's own arguments."
	}
	summary, ok := summarize(spec.Name, fields)
	if !ok {
		return tooLargeToAskText
	}
	q, err := g.c.Ask(ctx, s, speaker, spec.Name, summary, args, g.o.ConfirmWait)
	if err != nil {
		logger.Error("confirmation not asked", logs.SessionAttr(s.ID), logs.ToolAttr(spec.Name), logs.ErrAttr(err))
		return "A person has to confirm this call and this session has no way to ask them, so it was not made."
	}
	wctx, cancel := context.WithDeadline(ctx, q.AnswerBy)
	approved, err := g.c.AwaitAnswer(wctx, q, args)
	cancel()
	if err != nil {
		logger.Warn("waiting for a confirmation failed", logs.SessionAttr(s.ID), logs.ToolAttr(spec.Name), logs.ErrAttr(err))
	}
	entry.Kind, entry.Allowed, entry.Detail = access.AuditConfirm, approved && err == nil, q.ID
	g.audit(entry)
	if err != nil || !approved {
		return notConfirmedText
	}
	return ""
}

func (g *gateway) callHook(ctx context.Context, s *sessions.Session, name string, args json.RawMessage) (string, bool) {
	call := g.c.Hooks(s.Kind).Call
	if call == nil {
		return name + " is not available in this session.", true
	}
	tctx, cancel := detached(ctx, maxToolTimeout)
	defer cancel()
	start := time.Now()
	out, failed, handled := call(tctx, s, name, args)
	if !handled {
		return name + " is not available in this session.", true
	}
	entry := access.Entry{Session: s.ID, Principal: s.Speaker().ID, Kind: access.AuditTool, Tool: name, Allowed: true, Args: g.auditArgs(s, name, false, args), TookMS: time.Since(start).Milliseconds()}
	if failed {
		entry.Detail = "failed"
	}
	g.audit(entry)
	return out, failed
}

// The approval text comes from the call itself, so the model cannot word its own request, and is never shortened: a call too large to show whole is not asked about.
func summarize(tool string, fields map[string]json.RawMessage) (string, bool) {
	if len(fields) > maxSummaryArgs {
		return "", false
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(clean(tool, maxToolName))
	for _, k := range keys {
		b.WriteString("\n" + visible(k) + " = " + summaryValue(fields[k]))
		if b.Len() > maxSummary {
			return "", false
		}
	}
	return b.String(), true
}

func summaryValue(raw json.RawMessage) string {
	var s string
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"`)) && json.Unmarshal(raw, &s) == nil {
		return strconv.QuoteToGraphic(s)
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return "?"
	}
	return visible(compact.String())
}

// visible spells out every character a reader would not see, so padding and direction marks cannot hide part of a value.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == unicode.ReplacementChar || !unicode.IsGraphic(r) || unicode.Is(unicode.Cf, r) || (unicode.IsSpace(r) && r != ' ') {
			fmt.Fprintf(&b, "\\u%04x", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func undeclared(schema json.RawMessage, fields map[string]json.RawMessage) []string {
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &doc) != nil || len(doc.Properties) == 0 {
		return nil
	}
	known := make(map[string]bool, len(doc.Properties))
	for name := range doc.Properties {
		known[foldKey(name)] = true
	}
	var extra []string
	for name := range fields {
		if !known[name] {
			extra = append(extra, visible(clean(name, maxToolName)))
		}
	}
	sort.Strings(extra)
	return extra
}
