package sessions

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"github.com/justmike1/arbetern/access"
)

// Paths of the gateway API a session pod speaks.
const (
	PathCheckIn = "/v1/session/checkin"
	PathPoll    = "/v1/session/poll"
	PathEvents  = "/v1/session/events"
	PathEnded   = "/v1/session/ended"
	PathMCP     = "/mcp"
	PathModel   = "/anthropic"
	PathChat    = "/openai"
	PathGit     = "/git"
	// PathBrowserLogin hands a session's browser its sign-in; the browser's own traffic reaches the gateway as CONNECT requests.
	PathBrowserLogin = "/v1/session/browser/login"
	// PathDownload fetches PathDownload/<host[:port]>/<path> from a listed host, with GET or HEAD.
	PathDownload = "/download"
	// PathAttachments takes a file the session hands over: PUT PathAttachments/<name> with the file as the body.
	PathAttachments = "/v1/session/attachments"
	// PathUnpushed takes what an ending session had not pushed: PUT PathUnpushed/<owner>/<repo> with the patch as the body and the rest of an Unpushed in the query.
	PathUnpushed = "/v1/session/unpushed"
)

// HeaderUpstreamAuthorization carries the Authorization header a download's own client sent, since the request's own names the session.
const HeaderUpstreamAuthorization = "X-Upstream-Authorization"

// Controls a poll can answer with.
const (
	ControlInterrupt = "interrupt"
	ControlExit      = "exit"
)

// Repo is a checkout a session starts with.
type Repo struct {
	Owner  string `json:"owner"`
	Name   string `json:"name"`
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base,omitempty"`
}

// CheckInRequest is the supervisor's first call.
type CheckInRequest struct {
	Supervisor string `json:"supervisor,omitempty"`
	Engine     string `json:"engine,omitempty"`
	// Containers says the pod has a container engine beside the session.
	Containers bool `json:"containers,omitempty"`
}

// CheckInResponse hands the supervisor its harness; while Ready is false the harness is still being compiled.
type CheckInResponse struct {
	Ready       bool     `json:"ready"`
	RetryAfter  int      `json:"retry_after,omitempty"`
	Session     string   `json:"session"`
	Kind        Kind     `json:"kind"`
	Harness     *Harness `json:"harness,omitempty"`
	Shell       bool     `json:"shell"`
	MaxSteps    int      `json:"max_steps"`
	PollSeconds int      `json:"poll_seconds"`
	Repos       []Repo   `json:"repos,omitempty"`
	// GitName and GitEmail are who commits made in the session are attributed to, unless the pod was given its own.
	GitName  string `json:"git_name,omitempty"`
	GitEmail string `json:"git_email,omitempty"`
	// Browser is set when the session may drive a browser through the gateway.
	Browser *Browser `json:"browser,omitempty"`
	// Downloads is set when the session may fetch from the listed hosts through the gateway.
	Downloads *Downloads `json:"downloads,omitempty"`
	// Containers is set when the pod said it has a container engine.
	Containers *Containers `json:"containers,omitempty"`
	// Attachments is set when the session may hand files over through PathAttachments.
	Attachments *Attachments `json:"attachments,omitempty"`
	// KeepUnpushed asks for what the session has not pushed when it ends, through PathUnpushed.
	KeepUnpushed bool `json:"keep_unpushed,omitempty"`
	// MaxContext is how many tokens the conversation may hold before the engine summarises it; zero is as many as the model takes.
	MaxContext int `json:"max_context,omitempty"`
}

// Downloads tells the supervisor that PathDownload serves this session.
type Downloads struct {
	// Note is added to the session's instructions.
	Note string `json:"note"`
}

// Containers is what a session with a container engine is told about it.
type Containers struct {
	// Note is added to the session's instructions.
	Note string `json:"note"`
}

// Attachments is what a session that may hand files over is told about it.
type Attachments struct {
	// Note is added to the session's instructions.
	Note string `json:"note"`
}

// AttachResponse says what became of a file the pod handed over.
type AttachResponse struct {
	Attachment
	// URL opens the file and Page the session it belongs to, in the console; both are empty where the console's address is not known.
	URL  string `json:"url,omitempty"`
	Page string `json:"page,omitempty"`
	// Posted names where else the file was taken, such as the session's Slack thread; NotPosted says why it was not.
	Posted    string `json:"posted,omitempty"`
	NotPosted string `json:"not_posted,omitempty"`
}

// Browser tells the supervisor how to set up the session's browser; the gateway is its proxy and the session token its password.
type Browser struct {
	// Login says that PathBrowserLogin hands out a sign-in.
	Login bool `json:"login"`
	// Note is added to the session's instructions.
	Note string `json:"note"`
}

// BrowserLogin is a sign-in in Playwright's storage-state form and the time it stops working.
type BrowserLogin struct {
	State     json.RawMessage `json:"state"`
	ExpiresAt time.Time       `json:"expires_at"`
}

// PollRequest asks for the next prompt; Ack names the prompt the supervisor finished.
type PollRequest struct {
	Ack  string `json:"ack,omitempty"`
	Busy bool   `json:"busy"`
}

// WirePrompt is a prompt as the pod sees it.
type WirePrompt struct {
	Key       string     `json:"key"`
	Text      string     `json:"text"`
	Script    *Script    `json:"script,omitempty"`
	Subagents *Subagents `json:"subagents,omitempty"`
}

// MaxSubagents is the most subagents one turn may run at once; how many requests a session may have open follows from it.
const MaxSubagents = 6

// Subagents is what a turn may hand out: parts of its work, each done in a conversation of its own beside the turn's.
type Subagents struct {
	// AtOnce is how many run at the same time; the others wait.
	AtOnce int `json:"at_once"`
	// TimeoutSeconds is the turn's own time limit, which its subagents must end before; zero is none. On the wire it is
	// what is left of it.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

func (a *Subagents) left(since time.Time) *Subagents {
	if a == nil || a.TimeoutSeconds == 0 {
		return a
	}
	return &Subagents{AtOnce: a.AtOnce, TimeoutSeconds: max(a.TimeoutSeconds-int(time.Since(since)/time.Second), 1)}
}

// Script is a turn the pod runs itself, with no model involved; its exit status decides the turn.
type Script struct {
	Body string `json:"body"`
	// Inputs reach the script as INPUT_<NAME> variables.
	Inputs         map[string]string `json:"inputs,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	// Previous says why the turn before this one did not finish, when the work went on anyway.
	Previous string `json:"previous,omitempty"`
}

const maxWriterField = 120

// Wire is p as the session's pod receives it: a message from anyone but the opener starts with a line naming its writer.
func (s *Session) Wire(p Prompt) WirePrompt {
	text := p.Text
	if w := p.Speaker; !p.WrapUp && !w.IsZero() && w.ID != s.Opener.ID {
		text = writtenBy(w) + "\n\n" + text
	}
	return WirePrompt{Key: p.Key, Text: text, Script: p.Script, Subagents: p.Subagents.left(p.At)}
}

func writtenBy(p access.Principal) string {
	id := "id " + oneLine(p.ID)
	if p.Kind == access.Person {
		id = "Slack id " + oneLine(p.ID)
	}
	if email := oneLine(p.Email); email != "" {
		id += ", " + email
	}
	return "Written by " + cmp.Or(oneLine(p.Name), "unknown") + " (" + id + "), not by the person in the request context."
}

func oneLine(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > maxWriterField {
		return string(r[:maxWriterField])
	}
	return s
}

// PollResponse carries a prompt, a control, or nothing when the wait ran out.
type PollResponse struct {
	Prompt  *WirePrompt `json:"prompt,omitempty"`
	Control string      `json:"control,omitempty"`
}

// EventsRequest uploads a batch of events with consecutive sequence numbers.
type EventsRequest struct {
	Events []Event `json:"events"`
}

// EndedRequest is the supervisor's last call.
type EndedRequest struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}
