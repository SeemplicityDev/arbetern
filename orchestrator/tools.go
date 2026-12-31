package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/instructions"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/sensitive"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/skills"
)

type sessionTools struct {
	box       *commands.Toolbox
	ctrl      *sessions.Controller
	sensitive sensitive.Classifier
	// console is the console's address, for the links to the files a session handed over.
	console string
	history *history
}

func (t sessionTools) Tools() []sessions.ToolSpec {
	catalog := t.box.Catalog()
	out := make([]sessions.ToolSpec, 0, len(catalog))
	for _, info := range catalog {
		out = append(out, sessions.ToolSpec{
			Name: info.Name, Description: info.Description, Schema: info.Schema,
			Integration: info.Policy.Integration, Write: info.Policy.Write, Confirm: info.Policy.Confirm, Timeout: info.Policy.Timeout,
			Sensitive: t.sensitive != nil && t.sensitive.Sensitive(info.Policy.Integration),
		})
	}
	return out
}

func callContext(call sessions.ToolCall) commands.CallContext {
	s := call.Session
	cc := commands.CallContext{
		SessionID: s.ID, Channel: s.Channel, ThreadTS: s.ThreadTS, Source: s.Source, Label: "session:" + s.ID, State: call.State,
		WorkflowID: firstOf(s.Ref, sessions.RefWorkflow, sessions.RefProject), WorkflowName: firstOf(s.Ref, sessions.RefWorkflowName, sessions.RefProjectName),
		TaskID: s.Ref[sessions.RefTask], Sensitive: call.Sensitive,
	}
	if s.Kind == sessions.KindWorkflow || s.Kind == sessions.KindDashboard {
		cc.ItemLabel = s.Ref[sessions.RefLabel]
	}
	if call.Speaker.Kind == access.Person {
		cc.UserID, cc.Name = call.Speaker.ID, call.Speaker.Name
	}
	return cc
}

func (t sessionTools) Call(ctx context.Context, call sessions.ToolCall) (string, bool) {
	s := call.Session
	cc := callContext(call)
	if t.ctrl != nil {
		cc.Branches = t.branches(ctx, s)
		cc.Files = sessionFiles{ctrl: t.ctrl, id: s.ID, console: t.console}
	}
	if t.history != nil {
		cc.Posts, cc.History = sessionPosts{h: t.history, s: s}, t.history.of(s, call.Speaker)
	}
	text, failed := t.box.Call(ctx, cc, call.Name, string(call.Args))
	if !failed && s.Turn != nil && answersOwnThread(s, call) {
		if err := t.ctrl.Mark(ctx, s.ID, entry.MarkPosted, s.Turn.Key); err != nil {
			logger.Warn("that the answer was already posted could not be noted", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		}
	}
	return text, failed
}

func (t sessionTools) Requires(name string, args json.RawMessage) []access.Request {
	var out []access.Request
	for _, r := range commands.Requirements(name, string(args)) {
		action := access.Read
		if r.Write {
			action = access.Write
		}
		out = append(out, access.Request{Integration: r.Integration, Action: action, Tool: name})
	}
	return out
}

func (t sessionTools) Resources(name string, args json.RawMessage) (map[string]string, bool) {
	res, ok := commands.Resources(name, string(args))
	if !ok {
		return nil, false
	}
	out := map[string]string{}
	if res.Channel != "" {
		out[access.ResourceChannel] = res.Channel
	}
	if res.Item != "" {
		out[sessions.ItemResource(res.ItemSource)] = res.Item
	}
	return out, true
}

func (t sessionTools) RecordArgs(name string, args json.RawMessage) string {
	return commands.RecordArgs(name, string(args))
}

// A project session writes to the branches its work order names, which earlier rounds created; its git rule decides for the file tools too.
func (t sessionTools) branches(ctx context.Context, s *sessions.Session) commands.BranchOwnership {
	if git := t.ctrl.Hooks(s.Kind).Git; git != nil && s.Kind == sessions.KindProject {
		return workOrderBranches{scope: sync.OnceValue(func() sessions.GitScope { return git(ctx, s) })}
	}
	return conversationBranches{ctrl: t.ctrl, conversation: s.Conversation()}
}

// The scope costs a read of the project's ledger, so it is read only once a tool asks about a branch.
type workOrderBranches struct{ scope func() sessions.GitScope }

func (b workOrderBranches) Owns(_ context.Context, owner, repo, branch string) (bool, error) {
	scope := b.scope()
	return !scope.Disabled && scope.Push != nil && scope.Push(owner, repo, branch, false) == nil, nil
}

func (workOrderBranches) MayOpen() error {
	return errors.New("a project session's pull requests are opened by report_outcome, so commit and push with git, then report")
}

func (workOrderBranches) Record(context.Context, string, string, string) error { return nil }

type conversationBranches struct {
	ctrl         *sessions.Controller
	conversation string
}

func (b conversationBranches) Owns(ctx context.Context, owner, repo, branch string) (bool, error) {
	return b.ctrl.OwnsBranch(ctx, b.conversation, owner, repo, branch)
}

func (conversationBranches) MayOpen() error { return nil }

func (b conversationBranches) Record(ctx context.Context, owner, repo, branch string) error {
	return b.ctrl.RecordBranch(ctx, b.conversation, owner, repo, branch)
}

// sessionFiles reads the session's record at each call, so a file handed over a moment ago is there.
type sessionFiles struct {
	ctrl    *sessions.Controller
	id      string
	console string
}

func (f sessionFiles) List(ctx context.Context) ([]commands.SessionFile, error) {
	s, err := f.ctrl.Get(ctx, f.id)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var out []commands.SessionFile
	for _, a := range s.Attachments {
		if !a.Kept(now) {
			continue
		}
		file := commands.SessionFile{Name: a.Name, Size: a.Size, ContentType: a.ContentType, ExpiresAt: a.ExpiresAt, Posted: a.PostedIn != ""}
		if f.console != "" {
			file.URL = f.console + sessions.AttachmentPath(s.ID, a.Name)
		}
		out = append(out, file)
	}
	return out, nil
}

func (f sessionFiles) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	s, err := f.ctrl.Get(ctx, f.id)
	if err != nil {
		return nil, err
	}
	_, blob, err := f.ctrl.OpenAttachment(ctx, s, name, "")
	if err != nil {
		return nil, err
	}
	return blob.Body, nil
}

func firstOf(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := m[k]; v != "" {
			return v
		}
	}
	return ""
}

// answersOwnThread reports whether a Slack post went to the thread the session answers in, so the final text is not posted there again.
func answersOwnThread(s *sessions.Session, call sessions.ToolCall) bool {
	if s.Kind != sessions.KindThread {
		return false
	}
	switch call.Name {
	case commands.ToolReplyInThread:
		return true
	case commands.ToolPostSlackMessage:
		channel, thread, ok := commands.SlackPostTarget(string(call.Args))
		return ok && channel == s.Channel && thread == s.ThreadTS
	}
	return false
}

type sessionCatalog struct {
	box    *commands.Toolbox
	skills *skills.Registry
}

func (c sessionCatalog) Tools() []harness.Tool {
	catalog := c.box.Catalog()
	out := make([]harness.Tool, 0, len(catalog))
	for _, info := range catalog {
		out = append(out, harness.Tool{
			Name: info.Name, Description: info.Description, Integration: info.Policy.Integration, Write: info.Policy.Write,
			Size: len(info.Name) + len(info.Description) + len(info.Schema),
		})
	}
	return out
}

func (c sessionCatalog) Skills() []harness.Skill {
	entries := c.skills.Catalog()
	out := make([]harness.Skill, 0, len(entries))
	for _, e := range entries {
		out = append(out, harness.Skill{ID: e.ID, Name: e.Name, Description: e.Description, Integrations: e.Integrations, Audience: e.Audience, Body: e.Body})
	}
	return out
}

func (c sessionCatalog) Instructions(dest origin.Source) string { return instructions.Text(dest) }
