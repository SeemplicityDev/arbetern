package subscriptions

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

// Info is what a person is told of a provider before they connect a subscription to it.
type Info struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// TokenCommand is the command that prints the token to paste, and TokenStart how that token begins.
	TokenCommand string `json:"token_command"`
	TokenStart   string `json:"token_start"`
	// Terms says what the provider's terms hold against connecting a subscription here, and TermsURL is where they say it.
	Terms    string `json:"terms"`
	TermsURL string `json:"terms_url"`
	// Except says which of the provider's models never run on a plan here, and why.
	Except string `json:"except,omitempty"`
}

// Provider is an AI provider whose plans can be used through its own command line.
type Provider interface {
	Info() Info
	// Token takes the token out of what a person pasted, or says in a *TokenError what is wrong with it.
	Token(pasted string) (string, error)
	// Setup is the command a pod runs: it signs the command line in, sets it up without a question asked, and stays.
	Setup() []string
	// Serves reports whether the provider's plans include a model, called through an API of package llm.
	Serves(api, model string) bool
	// Command puts a model call to the command line; an error means that the command line cannot take the call as it is.
	Command(Call) (Command, error)
	// Check is the smallest call that shows whether a token is accepted.
	Check() Call
}

// Call is one model call of a session.
type Call struct {
	Session string // the id of the session
	API     string // one of the APIs of package llm
	Model   string
	Effort  string
	Body    []byte // the request as the session's engine wrote it
}

// Command is what is run in the pod for a call. Its arguments are logged by the cluster, so all that is private is in Stdin.
type Command struct {
	Args   []string
	Stdin  io.Reader
	Output Reader
}

// Reader makes sense of a command's output, line by line.
type Reader interface {
	Read(line []byte) Reply
}

// Reply is what one line of output says; most say nothing that matters and leave it empty.
type Reply struct {
	Event   *Event
	Last    bool  // Event is the answer's last
	Usage   Usage // what the call took so far, where the line says it
	Limits  *Limits
	Failure *Failure
}

// Event is one event of the answer's stream, in the form of the API that was called.
type Event struct {
	Type string
	Data json.RawMessage
}

// Limits is how far a plan is used. Reached is set once the plan's own allowance is used up, even if the provider goes on for extra money.
type Limits struct {
	Windows []Window
	Reached *Hold
	OfModel bool // Reached is about the called model only
}

// FailureKind says what a call's failure means for the calls after it.
type FailureKind int

const (
	FailedForNow  FailureKind = iota // nothing is known to be wrong with the plan, the token or the call
	FailedLimit                      // a limit of the plan is reached
	FailedToken                      // the provider does not accept the token
	FailedModel                      // the plan does not include the model, or its own limit is reached
	FailedRequest                    // this conversation cannot be put to the plan
)

// Failure is why a call was not answered.
type Failure struct {
	Kind   FailureKind
	Detail string    // for the log: what failed, without a word of the conversation
	Until  time.Time // when it may be tried again, if the provider said so
}

func (f *Failure) Error() string { return f.Detail }

// PodStatus is what is known of a subscription's pod.
type PodStatus struct {
	Present bool
	Ready   bool
	Detail  string // why it does not run
}

// PodRef is a pod that exists, whether or not a subscription uses it.
type PodRef struct {
	Name      string
	Ready     bool
	Current   bool // it runs as the deployment's template and the provider's setup say today
	CreatedAt time.Time
}

// Pods runs one always-on pod for each subscription, with its token in a Secret that goes when the pod does.
type Pods interface {
	Start(ctx context.Context, name, provider, token string) error
	// Renew brings a pod to today's template and setup; its token stays.
	Renew(ctx context.Context, name, provider string) error
	Stop(ctx context.Context, name string) error
	Status(ctx context.Context, name string) (PodStatus, error)
	List(ctx context.Context) ([]PodRef, error)
	// Exec runs a command in a pod without a terminal. Ending ctx ends the command.
	Exec(ctx context.Context, name string, args []string, stdin io.Reader, stdout io.Writer) error
}
