package sessions

// Paths of the gateway API a session pod speaks.
const (
	PathCheckIn = "/v1/session/checkin"
	PathPoll    = "/v1/session/poll"
	PathEvents  = "/v1/session/events"
	PathEnded   = "/v1/session/ended"
	PathMCP     = "/mcp"
	PathModel   = "/anthropic"
	PathGit     = "/git"
)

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
}

// PollRequest asks for the next prompt; Ack names the prompt the supervisor finished.
type PollRequest struct {
	Ack  string `json:"ack,omitempty"`
	Busy bool   `json:"busy"`
}

// WirePrompt is a prompt as the pod sees it.
type WirePrompt struct {
	Key  string `json:"key"`
	Text string `json:"text"`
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
