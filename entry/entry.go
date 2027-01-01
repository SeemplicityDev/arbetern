// Package entry turns a Slack mention or a console request into a session and relays what the session answers.
package entry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	slacklib "github.com/slack-go/slack"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/sessions"
)

// Slack is what the entry needs from the Slack API.
type Slack interface {
	PostMessageInThread(channelID, threadTS, text string) (string, error)
	PostMessageFooter(channelID, threadTS, text, footer string) (string, error)
	PostMessageBlocks(channelID, threadTS, text string, blocks []json.RawMessage, footer string) (string, error)
	UpdateMessage(channelID, ts, text string) error
	DeleteMessage(channelID, ts string) error
	PostEphemeral(channelID, userID, text string) error
	FetchThreadReplies(channelID, threadTS string, limit int) ([]slacklib.Message, error)
	AddReaction(channelID, ts, name string) error
}

// Access is the part of the access engine the entry asks.
type Access interface {
	Principal(ctx context.Context, slackID string) (access.Principal, error)
	MayUse(ctx context.Context, p access.Principal) access.Decision
	Grant(ctx context.Context, p access.Principal) access.Grant
	Authorize(ctx context.Context, p access.Principal, r access.Request) access.Decision
}

// Compiler builds harnesses; *harness.Compiler is one.
type Compiler interface {
	Start(ctx context.Context, r harness.Request) (harness.Harness, *harness.Inference)
	Compile(ctx context.Context, r harness.Request, started harness.Harness) (harness.Harness, harness.Prompt, *harness.Inference)
	Static(r harness.Request) (harness.Harness, harness.Prompt)
}

// Catalog lists what this deployment can offer a session.
type Catalog interface {
	Tools() []harness.Tool
	Skills() []harness.Skill
	Instructions(dest origin.Source) string
}

// Memory is what arbetern remembers about a person between sessions.
type Memory interface {
	Recall(ctx context.Context, userID, question string) (profile string, recent []string)
	Profile(ctx context.Context, userID string) string
	Remember(ctx context.Context, userID, channelID, question, answer string)
}

// Options wires an Entry.
type Options struct {
	BotUserID string
	Slack     Slack
	Sessions  *sessions.Controller
	Access    Access
	Compiler  Compiler
	Catalog   Catalog
	Memory    Memory
	Person    func(ctx context.Context, slackID string) harness.Person
	// Organization returns what an admin wrote about the organization, for every session to be told.
	Organization func(ctx context.Context) string
	// Deployment is how this deployment of arbetern is set up, for every session to be told.
	Deployment string
	// Behind tells a new session of a Slack thread about the work the thread is about; nil tells it nothing.
	Behind func(ctx context.Context, s *sessions.Session) string
	// CompileWait is how long a started pod is held back for its plan.
	CompileWait time.Duration
	// Covered reports whether a person's own subscription serves a model right now; nil means that nobody has one.
	Covered func(person, model string) bool
}

// Entry opens sessions for people and feeds their follow-ups to the session of the thread.
type Entry struct {
	o Options

	starting atomic.Int64

	mu       sync.Mutex
	progress map[string]progressState
}

// New returns an entry and registers its hooks for thread and console sessions.
func New(o Options) *Entry {
	if o.CompileWait <= 0 {
		o.CompileWait = 60 * time.Second
	}
	e := &Entry{o: o, progress: map[string]progressState{}}
	git := o.Sessions.ConversationGit(o.Access)
	o.Sessions.Register(sessions.KindThread, sessions.Hooks{Event: e.relayEvent, Ended: e.relayEnded, Ask: e.askInThread, Attached: e.shareFile, Git: git, WrapUp: wrapUpAsk, KeepUnpushed: true})
	o.Sessions.Register(sessions.KindConsole, sessions.Hooks{
		Event: func(ctx context.Context, s *sessions.Session, ev sessions.Event) { e.settleTurn(ctx, s, ev) },
		Git:   git,
		// A console session's confirmations are shown by the console itself, which lists what is pending.
		Ask:    func(context.Context, *sessions.Session, sessions.Confirmation) {},
		WrapUp: wrapUpAsk, KeepUnpushed: true,
	})
	return e
}

// Ask is one request from a person: where it came from, who asked, and their words.
type Ask struct {
	Kind      sessions.Kind
	Source    origin.Source
	Key       string
	PromptKey string
	Speaker   access.Principal
	Text      string
	Channel   string
	ThreadTS  string
	MessageTS string
	Title     string
	// Model is the model the person picked for a new session; empty leaves the choice to the planner.
	Model string
	// Skills are the ids of the only skills a new session gets; empty leaves the choice to the planner.
	Skills []string
	// Existing keeps the request to the open session that holds Key: none is opened, and none is started beside it.
	Existing bool
}

// Outcome says what happened to a request.
type Outcome struct {
	Session *sessions.Session
	Opened  bool
	Queued  bool
	Busy    bool
}

var errDenied = errors.New("not allowed")

// ErrSkills refuses a request that names more skills than a session takes, or one its speaker may not use.
var ErrSkills = errors.New("cannot use these skills")

const wrapUpAsk = `This session has reached its token limit. Only a few steps are left, too few for more of the work, so wrap up now. This message is from arbetern, not from a person.

1. Save your work. Commit the files you changed and push them to their branch, finished or not: the workspace goes with this session. Open the pull request of a branch that is complete, and of no other.
2. Then end with your answer: what is done, with links to its branches and pull requests, what is left to do, and what whoever continues would otherwise have to find out again. A new session has your answer to go by, not this conversation.`

// Submit routes a request to the session that holds its key, or opens one. It returns once the request is stored.
func (e *Entry) Submit(ctx context.Context, a Ask) (Outcome, error) {
	if d := e.o.Access.MayUse(ctx, a.Speaker); !d.Allow {
		return Outcome{}, fmt.Errorf("%w: %s", errDenied, d.Reason)
	}
	grant := e.o.Access.Grant(ctx, a.Speaker)
	out, err := e.route(ctx, a, grant)
	switch {
	case !errors.Is(err, sessions.ErrUncovered):
		return out, err
	case a.Existing:
		return Outcome{}, fmt.Errorf("%w: your access does not cover what this session has used", errDenied)
	}
	a.Key += "#" + a.Speaker.ID
	return e.route(ctx, a, grant)
}

func (e *Entry) route(ctx context.Context, a Ask, grant access.Grant) (Outcome, error) {
	s, err := e.o.Sessions.Find(ctx, a.Key)
	switch {
	case err != nil:
		return Outcome{}, err
	case s == nil && a.Existing, s != nil && a.Existing && e.o.Sessions.Spent(s):
		return Outcome{}, sessions.ErrClosed
	case s == nil:
		return e.open(ctx, a, grant)
	}
	out, err := e.followUp(ctx, s, a, grant)
	if errors.Is(err, sessions.ErrClosed) && !a.Existing {
		return e.open(ctx, a, grant)
	}
	return out, err
}

func (e *Entry) request(ctx context.Context, a Ask, grant access.Grant) harness.Request {
	r := harness.Request{
		Dest: a.Source, Grant: grant, Subjects: a.Speaker.Subjects(), Text: a.Text, Model: a.Model, Now: time.Now(),
		Person:       harness.Person{ID: a.Speaker.ID, Name: a.Speaker.Name, Email: a.Speaker.Email},
		Instructions: e.o.Catalog.Instructions(a.Source), Tools: e.o.Catalog.Tools(), Skills: e.o.Catalog.Skills(),
		Pin: &harness.Pin{Skills: a.Skills}, Deployment: e.o.Deployment,
	}
	if e.o.Person != nil && a.Speaker.Kind == access.Person {
		if p := e.o.Person(ctx, a.Speaker.ID); p.ID != "" {
			r.Person = p
		}
	}
	if e.o.Organization != nil {
		r.Organization = e.o.Organization(ctx)
	}
	if e.o.Covered != nil && a.Speaker.Kind == access.Person {
		r.Covered = func(model string) bool { return e.o.Covered(a.Speaker.ID, model) }
	}
	return r
}

func (e *Entry) checkSkills(a Ask, grant access.Grant) error {
	if len(a.Skills) > harness.MaxSkills {
		return fmt.Errorf("%w: a session takes %d at most", ErrSkills, harness.MaxSkills)
	}
	left := harness.UnusableSkills(harness.Request{
		Grant: grant, Subjects: a.Speaker.Subjects(), Skills: e.o.Catalog.Skills(), Pin: &harness.Pin{Skills: a.Skills},
	})
	if len(left) > 0 {
		return fmt.Errorf("%w: %q do not exist or are not offered to you", ErrSkills, left)
	}
	return nil
}

// SessionHarness turns a compiled harness into the form a session carries.
func SessionHarness(h harness.Harness) sessions.Harness {
	out := sessions.Harness{
		Instructions: h.Instructions, Context: h.Context, Brief: h.Brief, Tools: h.Tools, OnRequest: h.OnRequest,
		Model: h.Model, ModelName: h.ModelName, ModelSource: h.ModelSource, API: h.API, Level: h.Level, Effort: h.Effort,
		MaxContext: h.MaxContext, MaxOutput: h.MaxOutput, LongPrompt: h.LongPrompt,
		Size: sessions.Size(h.Size), Source: h.Source, Notes: h.Notes,
	}
	for _, s := range h.Skills {
		out.Skills = append(out.Skills, sessions.Skill{ID: s.ID, Name: s.Name, Description: s.Description, Body: s.Body})
	}
	return out
}

func previous(s *sessions.Session) *harness.Previous {
	if s == nil || s.Harness == nil {
		return nil
	}
	p := &harness.Previous{Size: harness.Size(s.Harness.Size), Level: s.Harness.Level, Effort: s.Harness.Effort, Integrations: s.Used.Read}
	// Without a plan or a pin a session is offered every skill, which says nothing about the ones it needed.
	if s.Harness.Source != harness.SourceDefault {
		for _, skill := range s.Harness.Skills {
			p.Skills = append(p.Skills, skill.ID)
		}
	}
	return p
}

// recallWait bounds what is fetched about the person and the thread, so that it never eats into the time the plan has.
const recallWait = 5 * time.Second

// open stores the request before anything slow is done for it; the pod starts once the route has sized it.
func (e *Entry) open(ctx context.Context, a Ask, grant access.Grant) (Outcome, error) {
	if err := e.checkSkills(a, grant); err != nil {
		return Outcome{}, err
	}
	prompt := sessions.Prompt{Key: a.PromptKey, Text: a.Text, Original: a.Text, Speaker: a.Speaker, MessageTS: a.MessageTS}
	s, created, err := e.o.Sessions.Open(ctx, sessions.Spec{
		Kind: a.Kind, Key: a.Key, Source: a.Source, Opener: a.Speaker, Ceiling: grant,
		Channel: a.Channel, ThreadTS: a.ThreadTS, Title: a.Title,
		First: &prompt, Reserve: true,
	})
	if err != nil {
		return Outcome{}, err
	}
	if !created {
		return e.followUp(ctx, s, a, grant)
	}
	e.starting.Add(1)
	safego.Go("entry: start session", func() {
		defer e.starting.Add(-1)
		e.start(context.WithoutCancel(ctx), s, a, grant)
	})
	return Outcome{Session: s, Opened: true, Queued: true}, nil
}

// Drain returns once every session that was being started has its pod and its plan, or when ctx ends.
func (e *Entry) Drain(ctx context.Context) {
	for e.starting.Load() > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (e *Entry) start(ctx context.Context, s *sessions.Session, a Ask, grant access.Grant) {
	req := e.request(ctx, a, grant)
	quotesUs := false
	if a.Channel != "" && a.ThreadTS != "" && a.ThreadTS != a.MessageTS {
		req.Thread, quotesUs = e.threadSoFar(a.Channel, a.ThreadTS, a.MessageTS)
		last, offPlans, err := e.o.Sessions.InheritThread(ctx, s)
		if err != nil {
			logger.Error("session not started", logs.SessionAttr(s.ID), logs.ErrAttr(err))
			return
		}
		req.Previous = previous(last)
		if offPlans {
			req.Covered = nil
		}
	}
	started, routed := e.o.Compiler.Start(ctx, req)
	first := SessionHarness(started)
	if _, err := e.o.Sessions.Launch(ctx, s.ID, first, e.o.CompileWait); err != nil {
		if !errors.Is(err, sessions.ErrClosed) {
			logger.Error("session not started", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		}
		return
	}
	// Our earlier answers in the thread may carry what a sensitive session read, so the record keeps none of their text.
	e.keepInference(ctx, s.ID, a.PromptKey, routed, seatText(first), true, quotesUs)
	e.compile(ctx, s, a, req, started, quotesUs)
}

func seatText(h sessions.Harness) string {
	model := cmp.Or(h.ModelName, h.Model)
	if h.Effort != "" {
		model += " at " + h.Effort + " effort"
	}
	return fmt.Sprintf("%s on a %s pod", model, h.Size)
}

// compile runs beside the pod start; whatever happens it releases the pod before the wait runs out.
func (e *Entry) compile(ctx context.Context, s *sessions.Session, a Ask, req harness.Request, started harness.Harness, quotesUs bool) {
	ctx, cancel := context.WithTimeout(ctx, e.o.CompileWait)
	defer cancel()
	behind := e.prepare(ctx, s, a, &req)
	h, p, inf := e.o.Compiler.Compile(ctx, req, started)
	text := p.Text
	if req.Thread != "" {
		text += "\n\n" + threadHeading + "\n" + req.Thread
	}
	if behind != "" {
		text += "\n\n" + behindHeading + "\n" + behind
	}
	applied, err := e.o.Sessions.SetHarness(context.WithoutCancel(ctx), s.ID, SessionHarness(h), a.PromptKey, text)
	if err != nil {
		logger.Error("the plan of a session was not attached", logs.SessionAttr(s.ID), logs.ErrAttr(err))
	}
	e.keepInference(context.WithoutCancel(ctx), s.ID, a.PromptKey, inf, text, applied, quotesUs)
}

func (e *Entry) prepare(ctx context.Context, s *sessions.Session, a Ask, req *harness.Request) (behind string) {
	ctx, cancel := context.WithTimeout(ctx, recallWait)
	defer cancel()
	steps := []func(){func() {
		if err := e.o.Sessions.JoinThread(ctx, s); err != nil {
			logger.Warn("a session was not listed with its thread", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		}
	}}
	if e.o.Memory != nil && a.Speaker.Kind == access.Person {
		steps = append(steps, func() { req.Profile, req.Recent = e.o.Memory.Recall(ctx, a.Speaker.ID, a.Text) })
	}
	if e.o.Behind != nil && a.Channel != "" {
		steps = append(steps, func() { behind = e.o.Behind(ctx, s) })
	}
	safego.Each("entry: prepare a session", len(steps), len(steps), func(i int) { steps[i]() })
	return behind
}

func (e *Entry) keepInference(ctx context.Context, id, key string, inf *harness.Inference, delivered string, applied, withhold bool) {
	if inf == nil {
		return
	}
	rec := sessionInference(*inf)
	rec.Prompt, rec.Applied, rec.Withheld = key, applied, withhold
	if applied {
		rec.Delivered = delivered
	}
	if err := e.o.Sessions.AddInference(ctx, id, rec); err != nil {
		logger.Warn("the planner's call was not kept with its session", logs.SessionAttr(id), logs.ErrAttr(err))
	}
}

func sessionInference(in harness.Inference) sessions.Inference {
	out := sessions.Inference{
		Task: in.Task, Outcome: in.Outcome, Detail: in.Detail, Sent: in.Sent, Rewritten: in.Rewrote, Model: in.Model,
		TookMS: in.Took.Milliseconds(), Read: max(in.PromptTokens-in.CachedTokens, 0), Cached: in.CachedTokens, Wrote: in.OutputTokens,
		Instructions: in.Instructions, Answer: in.Answer,
	}
	for _, b := range in.Input {
		out.Input = append(out.Input, sessions.Block{Name: b.Name, Text: b.Text})
	}
	return out
}

// A follow-up goes to its session as written: the session holds the conversation it refers to.
func (e *Entry) followUp(ctx context.Context, s *sessions.Session, a Ask, grant access.Grant) (Outcome, error) {
	// Join decides; asking first spares reading the thread for a session they cannot join.
	if !s.Admits(a.Speaker, grant) {
		return Outcome{}, sessions.ErrUncovered
	}
	prompt := sessions.Prompt{
		Key: a.PromptKey, Text: withMissed(a.Text, e.missedReplies(s, a)), Original: a.Text, Speaker: a.Speaker, MessageTS: a.MessageTS,
	}
	queued, err := e.o.Sessions.Join(ctx, s.ID, prompt, grant)
	if err != nil || !queued {
		return Outcome{Session: s}, err
	}
	return Outcome{Session: s, Queued: true, Busy: s.Turn != nil || len(s.Pending) > 0}, nil
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// A session that can serve no further request closes once its last turn is over: held open, it would fail every follow-up it was given.
func (e *Entry) settleTurn(ctx context.Context, s *sessions.Session, ev sessions.Event) (closed bool) {
	if ev.Type != sessions.EventTurnEnded {
		return false
	}
	e.rememberTurn(ctx, s, ev)
	if !e.o.Sessions.Spent(s) || s.WrapsUpNext() {
		return false
	}
	reason := sessions.ReasonMaxTokens
	if e.o.Sessions.NoRoom(s) {
		reason = sessions.ReasonNoRoom
	}
	if err := e.o.Sessions.Close(ctx, s.ID, reason); err != nil {
		logger.Error("a session that can serve no further request could not be closed", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		return false
	}
	return true
}

func (e *Entry) rememberTurn(ctx context.Context, s *sessions.Session, ev sessions.Event) {
	if ev.Outcome != sessions.OutcomeSucceeded || e.o.Memory == nil || s.Turn == nil || s.Turn.WrapUp {
		return
	}
	if sp := s.Turn.Speaker; sp.Kind == access.Person && strings.TrimSpace(ev.Text) != "" {
		answer := ev.Text
		if !s.MayUsePlans() {
			answer = sessions.WithheldResult
		}
		e.o.Memory.Remember(ctx, sp.ID, s.Channel, s.Turn.Original, answer)
	}
}
