package orchestrator

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/projects"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/sessions/digest"
	"github.com/justmike1/arbetern/workflows"
)

const (
	postLinkWait = 15 * time.Second

	// The session engine saves a tool result of more than 50 KB to a file, so an answer stays under it.
	maxStepBytes    = 40000
	maxRecordBytes  = 14000
	maxRequestBytes = 20000
	maxListBytes    = 40000
	stepsAtOnce     = 400
	requestEvents   = 5000
	maxFileBytes    = 8 << 20

	maxListedRuns = 15
	runDays       = 7

	maxBehindBytes  = 20000
	minAccountBytes = 10000
	maxAccounts     = 3
	maxFurther      = 5
	behindEvents    = 200
)

var (
	errNoSession = errors.New("there is no such session, or the person asking may not open it in the console")
	errPrivate   = errors.New("that session is open to fewer people than this one, so it is not read here; whoever may open it can ask about it in a direct message or in a console session that is not shared")
	errWaits     = errors.New("somebody who may not read what that session has used waits here for their turn, so it is not read in this one; it can be asked about again once they have their answer")
	errSensitive = errors.New("that session read data that is marked sensitive, or was shown an answer made from it, so a client of a person's own does not get it; it can be opened in the console")
	errNotNow    = errors.New("it could not be read just now; try again in a minute")

	projectPageRe  = regexp.MustCompile(`/ui/project/([a-z0-9][a-z0-9-]{0,62})`)
	workflowPageRe = regexp.MustCompile(`/ui/[a-z0-9-]+/workflow/([a-z0-9][a-z0-9-]{0,62})`)
)

type sessionViewers interface {
	sessions.Visibility
	KeyPermissions(p access.Principal) (access.KeyPermissions, bool)
}

type slackWorkspace interface {
	WorkspaceURL(ctx context.Context) (string, error)
	ConversationOf(channel string) (id string, known bool)
}

type workflowFinder interface {
	Find(id string) []*workflows.Workflow
}

type projectRecords interface {
	NotifiedIn(channel string) []projects.Named
	TaskRecord(ctx context.Context, s *sessions.Session, limit int) (string, bool)
	SessionList(ctx context.Context, id string, limit int) (string, error)
}

type history struct {
	ctrl      *sessions.Controller
	viewers   sessionViewers
	slack     slackWorkspace
	console   string
	workflows workflowFinder
	projects  projectRecords
}

// UseRecords lets sessions find other sessions by their workflow or project; projs may be nil.
func (rt *Runtime) UseRecords(flows *workflows.Registry, projs *projects.Registry) {
	rt.history.workflows = flows
	if projs != nil {
		rt.history.projects = projs
	}
}

// Posted links a session with a Slack thread that it, or arbetern about its work, wrote in.
func (rt *Runtime) Posted(ctx context.Context, session, channel, threadTS string) sessions.Post {
	return rt.history.posted(ctx, session, channel, threadTS)
}

func (h *history) posted(ctx context.Context, session, channel, threadTS string) sessions.Post {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postLinkWait)
	defer cancel()
	post := sessions.Post{Channel: channel, ThreadTS: threadTS, At: time.Now().UTC()}
	if workspace, err := h.slack.WorkspaceURL(ctx); err != nil {
		logger.Warn("the address of a Slack thread is not known", logs.SessionAttr(session), logs.ChannelAttr(channel), logs.ThreadAttr(threadTS), logs.ErrAttr(err))
	} else {
		post.URL = slack.MessageURL(workspace, channel, threadTS)
	}
	if err := h.ctrl.RecordPost(ctx, session, post); err != nil {
		logger.Error("a session was not linked with the Slack thread it wrote in", logs.SessionAttr(session), logs.ChannelAttr(channel), logs.ThreadAttr(threadTS), logs.ErrAttr(err))
	}
	return post
}

type sessionPosts struct {
	h *history
	s *sessions.Session
}

func (p sessionPosts) RecordPost(ctx context.Context, channel, threadTS string) {
	channel, known := p.h.slack.ConversationOf(channel)
	own := channel == p.s.Channel && threadTS == p.s.ThreadTS
	if known && !own && !p.s.PostedIn(channel, threadTS) {
		p.h.posted(ctx, p.s.ID, channel, threadTS)
	}
}

type sessionHistory struct {
	*history
	s       *sessions.Session
	speaker access.Principal
}

var _ commands.SessionHistory = sessionHistory{}

func (h *history) of(s *sessions.Session, speaker access.Principal) sessionHistory {
	return sessionHistory{history: h, s: s, speaker: speaker}
}

// A client a person connected shows what it reads to them alone, like a private session of theirs, and has no record to keep that in.
func (h *history) ofPerson(p access.Principal) commands.SessionHistory {
	return sessionHistory{history: h, s: &sessions.Session{Kind: sessions.KindConsole, Opener: p}, speaker: p}
}

func (h sessionHistory) recorded() bool { return h.s.ID != "" }

// A session never reaches further than its opener, so whoever else writes in it reads only what both may.
func (h sessionHistory) both(allowed func(p access.Principal) bool) bool {
	return allowed(h.speaker) && (h.speaker.ID == h.s.Opener.ID || allowed(h.s.Opener))
}

func (h sessionHistory) covers(p access.Principal, area string) bool {
	if p.Kind != access.Key {
		return true
	}
	k, ok := h.viewers.KeyPermissions(p)
	return ok && k.Allows(area, access.Read)
}

func (h sessionHistory) sees(ctx context.Context, other *sessions.Session) bool {
	return h.both(func(p access.Principal) bool {
		return h.covers(p, access.AreaSessions) && sessions.StandingOf(ctx, h.viewers, p, other).See
	})
}

func (h sessionHistory) seesProjects() bool {
	return h.projects != nil && h.both(func(p access.Principal) bool { return h.covers(p, access.AreaProjects) })
}

func (h sessionHistory) hasTools() bool {
	return h.s.Ceiling.Allows(commands.IntegrationPlatform, access.Read)
}

func (h sessionHistory) allows(ctx context.Context, other *sessions.Session) error {
	switch {
	case !h.sees(ctx, other):
		return errNoSession
	case !h.s.Within(other):
		return errPrivate
	}
	return nil
}

func (h sessionHistory) session(ctx context.Context, id string) (*sessions.Session, error) {
	other, err := h.ctrl.Get(ctx, id)
	switch {
	case errors.Is(err, sessions.ErrNotFound):
		return nil, errNoSession
	case err != nil:
		logger.Warn("a session could not be read for another one", logs.SessionAttr(id), logs.ErrAttr(err))
		return nil, errNotNow
	}
	if err := h.allows(ctx, other); err != nil {
		return nil, err
	}
	return other, nil
}

// events reads what a session did, and only then takes its record: what the events rest on is on the record by the time they are stored.
func (h sessionHistory) events(ctx context.Context, id string, read func() ([]sessions.Event, error)) (*sessions.Session, []sessions.Event, error) {
	events, err := read()
	if err != nil {
		logger.Warn("the events of a session could not be read for another one", logs.SessionAttr(id), logs.ErrAttr(err))
		return nil, nil, errNotNow
	}
	other, err := h.session(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if !h.recorded() {
		if !other.MayUsePlans() {
			return nil, nil, errSensitive
		}
		return other, events, nil
	}
	err = h.ctrl.DrawOn(ctx, h.s, other, func(p access.Principal, used access.Grant) bool { return h.viewers.Grant(ctx, p).Covers(used) })
	switch {
	case errors.Is(err, sessions.ErrWider):
		return nil, nil, errPrivate
	case errors.Is(err, sessions.ErrWaiting):
		return nil, nil, errWaits
	case err != nil:
		logger.Warn("a session was not shown to another one", logs.SessionAttr(h.s.ID), logs.ErrAttr(err))
		return nil, nil, errNotNow
	}
	return other, events, nil
}

func (h sessionHistory) taskRecord(ctx context.Context, other *sessions.Session, limit int) (string, bool) {
	if !h.seesProjects() {
		return "", false
	}
	return h.projects.TaskRecord(ctx, other, limit)
}

func (h sessionHistory) Read(ctx context.Context, q commands.SessionQuery) (string, error) {
	id, ok := sessions.FindID(q.Session)
	if !ok {
		return "", errors.New("session must be a session's id, arb_ and 32 characters, or the link to its page")
	}
	other, err := h.session(ctx, id)
	if err != nil {
		return "", err
	}
	switch {
	case q.File != "":
		return h.file(ctx, id, q.File, q.Base64)
	case q.Transcript:
		return h.steps(ctx, id, max(q.After, 0))
	}
	other, events, err := h.events(ctx, id, func() ([]sessions.Event, error) {
		return h.ctrl.Events(ctx, id, max(other.Events-requestEvents, 0))
	})
	if err != nil {
		return "", err
	}
	parts := []string{digest.Facts(other, h.console, h.recorded())}
	if record, ok := h.taskRecord(ctx, other, maxRecordBytes); ok {
		parts = append(parts, record)
	}
	if asked := digest.Requests(events, maxRequestBytes); asked != "" {
		parts = append(parts, asked)
	}
	return strings.Join(append(parts, "Call read_session with transcript for its steps."), "\n\n"), nil
}

func (h sessionHistory) file(ctx context.Context, id, name string, encoded bool) (string, error) {
	other, _, err := h.events(ctx, id, func() ([]sessions.Event, error) { return nil, nil })
	if err != nil {
		return "", err
	}
	a, blob, err := h.ctrl.OpenAttachment(ctx, other, name, "")
	switch {
	case errors.Is(err, sessions.ErrNotFound):
		return "", errors.New("that session handed over no file of this name, or it is no longer kept")
	case err != nil:
		logger.Warn("a file of a session could not be read for another one", logs.SessionAttr(id), logs.ErrAttr(err))
		return "", errNotNow
	}
	defer func() { _ = blob.Body.Close() }()
	if a.Size > maxFileBytes {
		return "", fmt.Errorf("that file has %s, more than is read here; it can be downloaded from the session's page in the console", text.Bytes(a.Size))
	}
	raw, err := io.ReadAll(blob.Body)
	switch {
	case err != nil:
		logger.Warn("a file of a session could not be read for another one", logs.SessionAttr(id), logs.ErrAttr(err))
		return "", errNotNow
	case encoded:
		return base64.StdEncoding.EncodeToString(raw), nil
	case !utf8.Valid(raw):
		return "", errors.New("that file is not text; ask for it with base64, or download it from the session's page in the console")
	}
	return string(raw), nil
}

func (h sessionHistory) steps(ctx context.Context, id string, after int64) (string, error) {
	other, events, err := h.events(ctx, id, func() ([]sessions.Event, error) {
		return h.ctrl.EventsUpTo(ctx, id, after, stepsAtOnce)
	})
	if err != nil {
		return "", err
	}
	steps, last := digest.Steps(events, maxStepBytes)
	head := fmt.Sprintf("Steps of session %s:", digest.Line(other))
	switch {
	case len(events) == 0:
		return fmt.Sprintf("%s\nnone after %d.", head, after), nil
	case last < other.Events:
		return fmt.Sprintf("%s\n%s\n\nIt goes on: call read_session with transcript and after %d.", head, steps, last), nil
	}
	return fmt.Sprintf("%s\n%s\n\nThat was its last step so far.", head, steps), nil
}

func (h sessionHistory) Find(ctx context.Context, of string) (string, error) {
	if of == "" {
		if h.s.ThreadTS == "" {
			return "", errors.New("this session answers in no Slack thread, so say in 'of' whose sessions to list")
		}
		return h.ofThread(ctx, h.s.Channel, h.s.ThreadTS)
	}
	if channel, threadTS, err := commands.ParseSlackThreadURL(of); err == nil {
		return h.ofThread(ctx, channel, threadTS)
	}
	if m := projectPageRe.FindStringSubmatch(of); m != nil {
		return h.ofProject(ctx, m[1])
	}
	if m := workflowPageRe.FindStringSubmatch(of); m != nil {
		return h.ofWorkflow(ctx, m[1])
	}
	if !store.IDRe.MatchString(of) {
		return "", errors.New("'of' must be a project or a workflow, by its id or the link to its page, or a link to a Slack message")
	}
	if out, err := h.ofProject(ctx, of); !errors.Is(err, errNoProject) {
		return out, err
	}
	return h.ofWorkflow(ctx, of)
}

var errNoProject = errors.New("there is no such project")

func (h sessionHistory) ofProject(ctx context.Context, id string) (string, error) {
	if !h.seesProjects() {
		return "", errNoProject
	}
	list, err := h.projects.SessionList(ctx, id, maxListBytes)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "", errNoProject
	case err != nil:
		logger.Warn("the sessions of a project could not be listed for a session", logs.ProjectAttr(id), logs.ErrAttr(err))
		return "", errNotNow
	}
	return list, nil
}

func (h sessionHistory) ofWorkflow(ctx context.Context, id string) (string, error) {
	var found []*workflows.Workflow
	if h.workflows != nil {
		found = h.workflows.Find(id)
	}
	if len(found) == 0 {
		return "", errors.New("there is no such project or workflow")
	}
	runs, err := h.ctrl.Newest(ctx, runDays, maxListedRuns, func(s sessions.Summary) bool {
		return s.Kind == sessions.KindWorkflow && strings.HasPrefix(s.Key, workflowKeyPrefix) && strings.HasSuffix(s.Key, "/"+id)
	})
	if err != nil {
		logger.Warn("the runs of a workflow could not be listed for a session", logs.WorkflowAttr(found[0].Label, id), logs.ErrAttr(err))
		return "", errNotNow
	}
	ids := make([]string, len(runs))
	for i, s := range runs {
		ids[i] = s.ID
	}
	lines := h.lines(ctx, ids)
	if len(lines) == 0 {
		return fmt.Sprintf("The workflow %q has no session of the last %d days that the person asking may open in the console.", found[0].Name, runDays), nil
	}
	return fmt.Sprintf("Sessions of the workflow %q, the newest first, at most %d of the last %d days:\n%s", found[0].Name, maxListedRuns, runDays, strings.Join(lines, "\n")), nil
}

func (h sessionHistory) ofThread(ctx context.Context, channel, threadTS string) (string, error) {
	members, err := h.ctrl.ThreadSessions(ctx, channel, threadTS)
	if err != nil {
		logger.Warn("the sessions of a Slack thread could not be listed", logs.ChannelAttr(channel), logs.ThreadAttr(threadTS), logs.ErrAttr(err))
		return "", errNotNow
	}
	ids := make([]string, 0, len(members))
	for _, m := range members {
		if m.Session != h.s.ID {
			ids = append(ids, m.Session)
		}
	}
	lines := h.lines(ctx, ids[:min(len(ids), maxListedRuns)])
	if len(lines) == 0 {
		return "No other session that may be read here is known to have answered or posted in that thread.", nil
	}
	return "Sessions that answered or posted in that thread, the newest first:\n" + strings.Join(lines, "\n"), nil
}

func (h sessionHistory) lines(ctx context.Context, ids []string) []string {
	var out []string
	for _, id := range ids {
		other, err := h.session(ctx, id)
		if err != nil {
			continue
		}
		line := digest.Line(other)
		// A console session can still be shared after a listing, so that does not say whose private session it lists or what for.
		if h.recorded() && h.s.Kind == sessions.KindConsole && h.s.Binds(other) {
			line = digest.Unnamed(other) + "; a session that reads it can no longer be shared"
		}
		out = append(out, "- "+line)
	}
	return out
}

// Behind tells a new session of a Slack thread what the thread is about: the work of the sessions that wrote there, and the projects whose notices the channel gets.
func (h *history) Behind(ctx context.Context, s *sessions.Session) string {
	as := h.of(s, s.Opener)
	parts := as.behindThread(ctx)
	if as.seesProjects() {
		for _, p := range h.projects.NotifiedIn(s.Channel) {
			about := fmt.Sprintf("This channel gets the notices of the project %q (id %s) %s", p.Name, p.ID, p.Page)
			if as.hasTools() {
				about += "\nfind_sessions lists its sessions with their tickets and pull requests."
			}
			parts = append(parts, about)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (h sessionHistory) behindThread(ctx context.Context) []string {
	if h.s.ThreadTS == "" {
		return nil
	}
	members, err := h.ctrl.ThreadSessions(ctx, h.s.Channel, h.s.ThreadTS)
	if err != nil {
		logger.Warn("the sessions behind a Slack thread could not be listed", logs.SessionAttr(h.s.ID), logs.ErrAttr(err))
		return nil
	}
	var parts, further []string
	var answered []string
	left, accounts, hidden, unread := maxBehindBytes, 0, false, false
	for _, m := range members {
		if m.Session == h.s.ID {
			continue
		}
		if !m.Posted {
			answered = append(answered, m.Session)
		}
		if !m.Posted || accounts == maxAccounts || left < minAccountBytes {
			further = append(further, m.Session)
			continue
		}
		account, err := h.account(ctx, m.Session, left)
		switch {
		case errors.Is(err, errNoSession), errors.Is(err, errPrivate):
			hidden = true
		case errors.Is(err, errNotNow), errors.Is(err, errWaits):
			unread = true
		case err == nil:
			left -= len(account)
			accounts++
			parts = append(parts, "Another session of arbetern wrote in this thread. What it did:\n\n"+account)
		}
	}
	if accounts > 0 && h.hasTools() {
		parts = append(parts, "When that does not answer the request, read_session reads the whole session, with transcript also its steps.")
	}
	if hidden {
		parts = append(parts, "A session of arbetern wrote in this thread that is not open to everyone who can read here, so nothing of it is given. If they ask about its work, say so, and that whoever may open it can ask about it in a direct message or in the console.")
	}
	if unread {
		parts = append(parts, "A session of arbetern wrote in this thread, but what it did could not be read just now. If they ask about its work, say so.")
	}
	if h.hasTools() {
		if kept := h.unpushed(ctx, answered[:min(len(answered), maxFurther)]); kept != "" {
			parts = append(parts, kept)
		}
		if lines := h.lines(ctx, further[:min(len(further), maxFurther)]); len(lines) > 0 {
			parts = append(parts, "Further sessions that answered or wrote in this thread, which read_session reads:\n"+strings.Join(lines, "\n"))
		}
	}
	return parts
}

func (h sessionHistory) unpushed(ctx context.Context, answered []string) string {
	for _, id := range answered {
		other, err := h.session(ctx, id)
		switch {
		case err != nil:
		case other.State.Open() && !other.ClosingAt.IsZero() && h.ctrl.KeepsUnpushed(other):
			return "The session " + other.ID + " of this thread is just ending, and what it had not pushed is still on its way. When the request goes on with that work, read that session with read_session before you start, and once more a little later if it tells of no changes yet."
		default:
			if kept := digest.Unpushed(other, time.Now(), true); kept != "" {
				return "An earlier session of this thread ended before it had pushed all of its changes. When the request goes on with that work, look first whether a branch or a pull request has them by now, and if none does, start from them and not from scratch.\n" + kept
			}
		}
	}
	return ""
}

func (h sessionHistory) account(ctx context.Context, id string, limit int) (string, error) {
	other, err := h.ctrl.Get(ctx, id)
	if errors.Is(err, sessions.ErrNotFound) {
		return "", err
	}
	if err != nil {
		logger.Warn("a session behind a Slack thread could not be read", logs.SessionAttr(id), logs.ErrAttr(err))
		return "", errNotNow
	}
	head := "Session " + digest.Line(other) + "\n\n"
	// The console shows a project's record to everyone who may use it, so it takes no access to the session.
	if record, ok := h.taskRecord(ctx, other, limit-len(head)); ok {
		if err := h.ctrl.Cite(ctx, h.s, id); err != nil {
			logger.Warn("a session does not name the one it was told about", logs.SessionAttr(h.s.ID), logs.ErrAttr(err))
		}
		return head + record, nil
	}
	if err := h.allows(ctx, other); err != nil {
		return "", err
	}
	other, events, err := h.events(ctx, id, func() ([]sessions.Event, error) {
		return h.ctrl.Events(ctx, id, max(other.Events-behindEvents, 0))
	})
	if err != nil {
		return "", err
	}
	facts := digest.Facts(other, h.console, h.recorded()) + "\n\n"
	return text.Truncate(strings.TrimSpace(facts+digest.Requests(events, limit-len(facts))), limit), nil
}
