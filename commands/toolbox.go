package commands

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/datadog"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/metrics"
)

// CallContext says on whose behalf, and from where, one tool call runs.
type CallContext struct {
	SessionID    string
	UserID       string
	Name         string
	Channel      string
	ThreadTS     string
	Source       origin.Source
	WorkflowID   string
	WorkflowName string
	// ItemLabel is the label the workflow or dashboard is filed under; TaskID is the project task a session works on.
	ItemLabel string
	TaskID    string
	Label     string
	State     StateStore
	// Branches answers which branches the session's conversation created; without it only those this session created count.
	Branches BranchOwnership
	// Files reads the files the session handed over; without it no tool takes attachments.
	Files SessionFiles
	// Posts keeps which Slack threads the session wrote in; without it none are kept.
	Posts PostRecorder
	// History reads other sessions for this one; without it the call can read none.
	History SessionHistory
	// Sensitive keeps the results the call caches for later calls in this process, out of State.
	Sensitive bool
}

// StateStore keeps the values later calls of the same session need; with a nil store they last for one call.
type StateStore interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Put(ctx context.Context, key string, value []byte)
}

type locker interface {
	Hold(ctx context.Context, name string) (release func(), err error)
}

const (
	stateKeyBranches  = "tools.branches"
	lockBranches      = "tools.branches.lock"
	stateKeyAggregate = "tools.aggregate."
	stateKeyPosted    = "tools.posted."
	lockPosting       = "tools.posting."

	// postGuardWindow matches the longest unattended run, the span one run's repeated post can fall in.
	postGuardWindow = 30 * time.Minute
)

// ToolInfo describes one tool a session may be offered.
type ToolInfo struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Policy      ToolPolicy
}

// Toolbox lists and runs the router's tools; it authorises nothing.
type Toolbox struct {
	r *Router
}

// Toolbox exposes the router's tools with their policies.
func (r *Router) Toolbox() *Toolbox { return &Toolbox{r: r} }

func (cc CallContext) unattended() bool {
	return cc.UserID == "" || cc.Source == origin.Workflow
}

func (cc CallContext) caller() string {
	for _, v := range []string{cc.UserID, cc.Label, cc.SessionID} {
		if v != "" {
			return v
		}
	}
	return "session"
}

func (t *Toolbox) handler(cc CallContext) *GeneralHandler {
	h := t.r.newGeneralHandler()
	h.currentChannelID, h.currentThreadTS = cc.Channel, cc.ThreadTS
	if cc.Name != "" {
		h.requesterName, h.requesterNameLookedUp = cc.Name, true
	}
	if cc.Source != "" {
		h.entrySource = cc.Source
	}
	h.workflowID, h.workflowName = cc.WorkflowID, cc.WorkflowName
	h.sessionID = cc.SessionID
	h.itemLabel, h.taskID = cc.ItemLabel, cc.TaskID
	h.files, h.posts, h.history = cc.Files, cc.Posts, cc.History
	return h
}

func (t *Toolbox) policy(h *GeneralHandler, name string) (ToolPolicy, bool) {
	if p, ok := PolicyFor(name); ok {
		return p, true
	}
	if tool, ok := h.mcpTools[name]; ok {
		return ConnectorPolicy(tool.ConnectorID, tool.Tool.ReadOnly), true
	}
	return ToolPolicy{}, false
}

func (t *Toolbox) configured(integration string) bool {
	switch integration {
	case integrationGitHub:
		return t.r.c.GitHub != nil
	case integrationSlack:
		return t.r.c.Slack != nil
	}
	return true
}

// Catalog lists every tool this deployment has configured that a session may be offered, sorted by name.
func (t *Toolbox) Catalog() []ToolInfo {
	h := t.handler(CallContext{})
	var out []ToolInfo
	for _, tool := range h.buildTools() {
		p, ok := t.policy(h, tool.Function.Name)
		if !ok || !t.configured(p.Integration) {
			continue
		}
		out = append(out, ToolInfo{
			Name:        tool.Function.Name,
			Description: tool.Function.Description,
			Schema:      tool.Function.Parameters,
			Policy:      p,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Call runs one tool for cc within the tool's own deadline; failed reports an error result or a timeout.
func (t *Toolbox) Call(ctx context.Context, cc CallContext, name, args string) (result string, failed bool) {
	if ctx.Err() != nil {
		return fmt.Sprintf("Error: %s was not started: the call was already cancelled or out of time. Nothing was changed.", name), true
	}
	h := t.handler(cc)
	offered := slices.ContainsFunc(h.buildTools(), func(tool llm.Tool) bool { return tool.Function.Name == name })
	policy, known := t.policy(h, name)
	if !known {
		return fmt.Sprintf("Error: unknown tool %s.", name), true
	}
	if !offered || !t.configured(policy.Integration) {
		return fmt.Sprintf("Error: %s is not configured in this deployment.", name), true
	}
	args, errMsg := bindSlackTurn(cc, name, args)
	if errMsg != "" {
		return errMsg, true
	}
	h.unattended = cc.unattended()

	timeout := policy.Timeout
	if timeout <= 0 {
		timeout = DefaultToolTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()
	defer func() { h.recordTool(name, time.Since(started), result) }()
	done := make(chan string, 1)
	go func() { done <- t.run(ctx, h, cc, name, args) }()
	select {
	case result = <-done:
		return result, toolFailed(result)
	case <-ctx.Done():
	}
	select {
	case result = <-done:
		return result, toolFailed(result)
	default:
	}
	toolboxLogger.Warn("a tool call was given up on", logs.SessionAttr(cc.SessionID), callerAttr(cc.caller()), logs.ToolAttr(name), logs.DurationAttr(timeout), logs.ErrAttr(ctx.Err()))
	return stoppedResult(name, policy, timeout, ctx.Err()), true
}

func stoppedResult(name string, policy ToolPolicy, timeout time.Duration, cause error) string {
	msg := fmt.Sprintf("Error: %s was cancelled before it finished.", name)
	if errors.Is(cause, context.DeadlineExceeded) {
		msg = fmt.Sprintf("Error: %s timed out after %s.", name, timeout)
	}
	if policy.Write {
		msg += " It may still have taken effect: check before trying again."
	}
	return msg
}

func (t *Toolbox) run(ctx context.Context, h *GeneralHandler, cc CallContext, name, args string) (result string) {
	defer func() {
		if p := recover(); p != nil {
			toolboxLogger.Error("a tool call panicked", logs.SessionAttr(cc.SessionID), logs.ToolAttr(name), logs.PanicAttr(p), logs.StackAttr(debug.Stack()))
			result = fmt.Sprintf("Error: %s failed unexpectedly.", name)
		}
	}()
	h.branchMgr = NewBranchManager(h.ghClient)
	h.branchMgr.ownership = cc.Branches
	if cc.State == nil {
		return h.executeTool(ctx, cc.Channel, cc.caller(), name, args)
	}
	// State is written with a context that outlives the deadline, so a write that lands late is still remembered.
	keep := context.WithoutCancel(ctx)
	h.state = &sessionState{ctx: keep, store: cc.State, content: t.content(cc)}
	if !branchTools[name] {
		return h.executeTool(ctx, cc.Channel, cc.caller(), name, args)
	}
	// Calls a model issues together arrive together; one at a time, each sees the pull request the one before it opened.
	if l, ok := cc.State.(locker); ok {
		release, err := l.Hold(ctx, lockBranches)
		if err != nil {
			return fmt.Sprintf("Error: %s was not started: another change of this session was still being written. Nothing was changed; call it again.", name)
		}
		defer release()
	}
	before := loadBranches(keep, cc.State, h.branchMgr)
	result = h.executeTool(ctx, cc.Channel, cc.caller(), name, args)
	saveBranches(keep, cc.State, before, h.branchMgr)
	return result
}

func (t *Toolbox) content(cc CallContext) StateStore {
	if cc.Sensitive {
		return t.r.volatile.scope(cc.SessionID)
	}
	return cc.State
}

// NeedsThread reports whether a tool works only in a session that was started in Slack.
func NeedsThread(name string) bool {
	return name == ToolFetchChannelContext || name == ToolReplyInThread
}

func bindSlackTurn(cc CallContext, name, args string) (string, string) {
	switch name {
	case ToolFetchChannelContext:
		if cc.Channel == "" {
			return args, "Error: fetch_channel_context reads the Slack channel a session was started from, and this session has none. Use slack_conversations_history with a channel_id instead."
		}
	case ToolReplyInThread:
		if cc.Channel == "" {
			return args, "Error: reply_in_thread answers in the Slack channel a session was started from, and this session has none. Use post_slack_message with a channel_id and thread_ts instead."
		}
		return defaultThread(args, cc.ThreadTS)
	}
	return args, ""
}

func defaultThread(args, threadTS string) (string, string) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, ""
	}
	var given string
	_ = json.Unmarshal(fields["thread_ts"], &given)
	if strings.TrimSpace(given) != "" {
		return args, ""
	}
	if threadTS == "" {
		return args, "Error: thread_ts is required: this session was not started from a thread."
	}
	fields["thread_ts"], _ = json.Marshal(threadTS)
	bound, err := json.Marshal(fields)
	if err != nil {
		return args, ""
	}
	return string(bound), ""
}

type callState interface {
	aggregate(id string) (cachedAggregate, bool)
	saveAggregate(a cachedAggregate) string
	holdPost(ctx context.Context, sig string) (release func(), err error)
	postedTS(sig string) (string, bool)
	notePosted(sig, ts string)
}

func (h *GeneralHandler) lookupAggregate(id string) (cachedAggregate, bool) {
	if h.state != nil {
		return h.state.aggregate(id)
	}
	a, ok := h.aggregateCache[id]
	return a, ok
}

func (h *GeneralHandler) guardsDuplicatePosts() bool { return h.unattended || h.state != nil }

func (h *GeneralHandler) holdPost(ctx context.Context, sig string) (func(), error) {
	if h.state != nil {
		return h.state.holdPost(ctx, sig)
	}
	return func() {}, nil
}

func (h *GeneralHandler) postedTS(sig string) (string, bool) {
	if h.state != nil {
		return h.state.postedTS(sig)
	}
	ts, ok := h.postedSlackSigs[sig]
	return ts, ok
}

func (h *GeneralHandler) notePosted(sig, ts string) {
	if h.state != nil {
		h.state.notePosted(sig, ts)
		return
	}
	if h.postedSlackSigs == nil {
		h.postedSlackSigs = make(map[string]string)
	}
	h.postedSlackSigs[sig] = ts
}

type sessionState struct {
	ctx   context.Context
	store StateStore
	// content holds cached results, apart from store's bookkeeping, so a sensitive call's results can stay in memory.
	content StateStore
}

type storedAggregate struct {
	Query   string                     `json:"query"`
	Results []datadog.PercentileResult `json:"results"`
}

type storedPost struct {
	TS string    `json:"ts"`
	At time.Time `json:"at"`
}

type storedBranches struct {
	Active  map[string]*ActiveBranchInfo `json:"active,omitempty"`
	Created []string                     `json:"created,omitempty"`
}

func (s *sessionState) aggregate(id string) (cachedAggregate, bool) {
	raw, ok := s.content.Get(s.ctx, stateKeyAggregate+id)
	if !ok {
		return cachedAggregate{}, false
	}
	var a storedAggregate
	if err := json.Unmarshal(raw, &a); err != nil {
		toolboxLogger.Warn("a stored aggregate is unreadable", aggregateAttr(id), logs.ErrAttr(err))
		return cachedAggregate{}, false
	}
	return cachedAggregate{query: a.Query, results: a.Results}, true
}

// Ids are random, not counted: calls of one session run in parallel on different replicas, and a counter would hand two of them the same id.
func (s *sessionState) saveAggregate(a cachedAggregate) string {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	id := "agg_" + hex.EncodeToString(suffix)
	raw, err := json.Marshal(storedAggregate{Query: a.query, Results: a.results})
	if err != nil {
		toolboxLogger.Warn("an aggregate could not be stored", aggregateAttr(id), logs.ErrAttr(err))
		return id
	}
	s.content.Put(s.ctx, stateKeyAggregate+id, raw)
	return id
}

func postedKey(sig string) string { return stateKeyPosted + digest(sig) }

func digest(sig string) string {
	sum := sha256.Sum256([]byte(sig))
	return hex.EncodeToString(sum[:])
}

func (s *sessionState) holdPost(ctx context.Context, sig string) (func(), error) {
	if l, ok := s.store.(locker); ok {
		return l.Hold(ctx, lockPosting+digest(sig))
	}
	return func() {}, nil
}

func (s *sessionState) postedTS(sig string) (string, bool) {
	raw, ok := s.store.Get(s.ctx, postedKey(sig))
	if !ok {
		return "", false
	}
	var p storedPost
	if err := json.Unmarshal(raw, &p); err != nil || p.TS == "" || time.Since(p.At) > postGuardWindow {
		return "", false
	}
	return p.TS, true
}

func (s *sessionState) notePosted(sig, ts string) {
	raw, err := json.Marshal(storedPost{TS: ts, At: time.Now().UTC()})
	if err != nil {
		return
	}
	s.store.Put(s.ctx, postedKey(sig), raw)
}

var branchTools = map[string]bool{
	ToolCommitFiles: true, ToolModifyFile: true, ToolCreateFile: true, ToolDeleteFile: true, ToolMoveFile: true, ToolRegexReplaceFile: true,
	ToolClosePullRequest: true, ToolDeleteBranch: true,
}

func readBranches(ctx context.Context, store StateStore) storedBranches {
	var s storedBranches
	if raw, ok := store.Get(ctx, stateKeyBranches); ok {
		if err := json.Unmarshal(raw, &s); err != nil {
			toolboxLogger.Warn("the stored branches are unreadable", logs.ErrAttr(err))
		}
	}
	if s.Active == nil {
		s.Active = map[string]*ActiveBranchInfo{}
	}
	return s
}

func loadBranches(ctx context.Context, store StateStore, bm *BranchManager) storedBranches {
	before := readBranches(ctx, store)
	for repo, info := range before.Active {
		if info == nil {
			delete(before.Active, repo)
			continue
		}
		cp := *info
		bm.activeBranches[repo] = &cp
	}
	for _, key := range before.Created {
		bm.created[key] = true
	}
	return before
}

// saveBranches applies only what this call changed onto the stored value, so a parallel call's change to another repository survives.
func saveBranches(ctx context.Context, store StateStore, before storedBranches, bm *BranchManager) {
	changed := map[string]*ActiveBranchInfo{}
	for repo, info := range bm.activeBranches {
		if old, ok := before.Active[repo]; !ok || *old != *info {
			changed[repo] = info
		}
	}
	var dropped []string
	for repo := range before.Active {
		if _, ok := bm.activeBranches[repo]; !ok {
			dropped = append(dropped, repo)
		}
	}
	var created []string
	for key := range bm.created {
		if !slices.Contains(before.Created, key) {
			created = append(created, key)
		}
	}
	if len(changed) == 0 && len(dropped) == 0 && len(created) == 0 {
		return
	}
	now := readBranches(ctx, store)
	for repo, info := range changed {
		now.Active[repo] = info
	}
	for _, repo := range dropped {
		delete(now.Active, repo)
	}
	now.Created = append(now.Created, created...)
	sort.Strings(now.Created)
	now.Created = slices.Compact(now.Created)
	raw, err := json.Marshal(now)
	if err != nil {
		toolboxLogger.Warn("the branches could not be stored", logs.ErrAttr(err))
		return
	}
	store.Put(ctx, stateKeyBranches, raw)
}

func toolFailed(result string) bool { return strings.HasPrefix(result, "Error") }

func (h *GeneralHandler) recordTool(name string, took time.Duration, result string) {
	if h.perf == nil {
		return
	}
	h.perf.RecordTool(metrics.ToolRun{
		Name:      name,
		LatencyMS: took.Milliseconds(),
		Failed:    toolFailed(result),
	})
}
