// Package harness assembles what one session runs with: instructions, context, skills, tools, model and size.
package harness

import (
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/planner"
)

// Size is the kind of session pod a run needs.
type Size string

const (
	Light Size = "light"
	Code  Size = "code"
)

// The values of Harness.Source.
const (
	SourcePlanner = "planner"
	SourcePinned  = "pinned"
	SourceDefault = "default"
)

// The values of Harness.ModelSource.
const (
	ModelRouted  = "routed"
	ModelChosen  = "chosen"
	ModelPinned  = "pinned"
	ModelDefault = "default"
)

// Skill is on-demand knowledge; Integrations must all be readable and Audience, when set, must match the person.
type Skill struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Integrations []string `json:"integrations,omitempty"`
	Audience     []string `json:"audience,omitempty"`
	Body         string   `json:"body"`
}

// Tool is one callable tool and the integration whose grant it needs. Size is the length of its definition in bytes.
type Tool struct {
	Name        string
	Description string
	Integration string
	Write       bool
	Size        int
}

// Person is who asked.
type Person struct {
	ID       string
	Name     string
	Email    string
	Title    string
	Timezone string
}

// Pin fixes choices ahead of a run; a request that goes through the planner pins only its skills. Model is a label or a model ID.
type Pin struct {
	Skills []string
	Model  string
	Size   Size
}

func (p *Pin) skills() []string {
	if p == nil {
		return nil
	}
	return p.Skills
}

// Previous is what the last session of the same conversation ran with and used.
type Previous struct {
	Size   Size
	Level  int
	Effort string
	// Skills are the ones that were chosen for it; none when it was offered every skill there is.
	Skills       []string
	Integrations []string
	// Began is when the newest run before an unattended one was opened; zero for a conversation's last session.
	Began time.Time
}

func (p *Previous) skills() []string {
	if p == nil {
		return nil
	}
	return p.Skills
}

func (p *Previous) integrations() []string {
	if p == nil {
		return nil
	}
	return p.Integrations
}

// Request is everything the compiler may use for one run; Subjects are the access subjects the person matches, Model the model they picked.
type Request struct {
	Dest     origin.Source
	Person   Person
	Grant    access.Grant
	Subjects []string
	Text     string
	Model    string
	Thread   string
	Profile  string
	Recent   []string
	// Organization is what an admin wrote about the organization.
	Organization string
	// Deployment is how this deployment of arbetern is set up, as its configuration says.
	Deployment   string
	Instructions string
	Tools        []Tool
	Skills       []Skill
	Now          time.Time
	// Clocked says that Text tells the time itself, so the context leaves it out and is the same from one run to the next.
	Clocked bool
	Pin     *Pin
	// Needs are the integrations a run without a plan is known to work with, the surest first.
	Needs []string
	// Previous is the session a conversation goes on from, or the run before an unattended one; nil for one that starts.
	Previous *Previous
	// Covered reports the models the person's own subscription serves, which cost the deployment nothing; nil covers none.
	Covered func(model string) bool
}

// Harness is the compiled result a session starts with.
type Harness struct {
	Instructions string   `json:"instructions"`
	Context      string   `json:"context"`
	Brief        string   `json:"brief,omitempty"`
	Skills       []Skill  `json:"skills,omitempty"`
	Tools        []string `json:"tools"`
	OnRequest    []string `json:"on_request,omitempty"` // allowed tools left out of Tools; the session looks them up when it needs one
	Model        string   `json:"model"`
	ModelName    string   `json:"model_name,omitempty"`
	ModelSource  string   `json:"model_source,omitempty"`
	API          string   `json:"api,omitempty"`
	Level        int      `json:"level,omitempty"` // how hard the request was taken for, from 1 to 3
	Effort       string   `json:"effort,omitempty"`
	MaxContext   int      `json:"max_context,omitempty"` // with MaxOutput, the model's token limits; zero leaves the session engine its own
	MaxOutput    int      `json:"max_output,omitempty"`
	LongPrompt   int      `json:"long_prompt,omitempty"` // the prompt length above which the model's tokens cost more; zero when none does
	Size         Size     `json:"size"`
	Source       string   `json:"source"`
	Notes        []string `json:"notes,omitempty"`
}

// Prompt is what the session is asked; Text always opens with the person's own words.
type Prompt struct {
	Text      string `json:"text"`
	Original  string `json:"original"`
	Rewritten bool   `json:"rewritten"`
}

// Outcomes of a planner call made for a request.
const (
	OutcomeUsed      = "used"
	OutcomeBusy      = "busy"
	OutcomeSlow      = "slow"
	OutcomeDown      = "down"
	OutcomeInvalid   = "invalid"
	OutcomeCancelled = "cancelled"
)

// Inference is the planner call made for one request and how it went; Detail is the error of a call that failed.
type Inference struct {
	planner.Trace
	Outcome string
	Detail  string
	Rewrote bool
}
