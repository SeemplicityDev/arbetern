// Package claude connects Claude plans through Claude Code, Anthropic's command line, as Anthropic publishes it.
package claude

import (
	_ "embed"
	"regexp"
	"strconv"
	"strings"

	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/subscriptions"
)

const (
	tokenStart = "sk-ant-oat"
	keyStart   = "sk-ant-api"
	checkModel = "haiku"
	checkBody  = `{"model":"` + checkModel + `","max_tokens":1024,"stream":true,"system":"Answer with one word.","messages":[{"role":"user","content":"Say OK."}]}`
)

var tokenRe = regexp.MustCompile(`^` + tokenStart + `\d{2}-[A-Za-z0-9_-]{20,500}$`)

//go:embed setup.sh
var setupScript string

//go:embed ask.sh
var askScript string

//go:embed tools.sh
var toolsScript string

// Provider is Claude as a subscriptions.Provider.
type Provider struct{}

var _ subscriptions.Provider = Provider{}

// Info implements subscriptions.Provider.
func (Provider) Info() subscriptions.Info {
	return subscriptions.Info{
		ID: "claude", Name: "Claude", TokenCommand: "claude setup-token", TokenStart: tokenStart,
		Terms: "Anthropic’s terms keep a Claude plan to your own use of Claude Code and Anthropic’s other apps. " +
			"They do not allow other software to store your sign-in token or to send requests through your plan, and that is what happens here. " +
			"Anthropic says that it may act on this without notice, so you could lose your plan or your account.",
		TermsURL: "https://code.claude.com/docs/en/legal-and-compliance",
		Except:   "Fable always runs on the standard API key, because some plans do not include it and Claude would charge you extra.",
	}
}

// Token implements subscriptions.Provider. A terminal breaks a long token over lines, so white space inside it is dropped.
func (Provider) Token(pasted string) (string, error) {
	token := strings.Join(strings.Fields(pasted), "")
	switch {
	case token == "":
		return "", &subscriptions.TokenError{Reason: "Paste the token that claude setup-token prints."}
	case strings.HasPrefix(token, keyStart):
		return "", &subscriptions.TokenError{Reason: "This is an API key, not the token of a plan. Run claude setup-token and paste what it prints; it starts with " + tokenStart + "."}
	case !tokenRe.MatchString(token):
		return "", &subscriptions.TokenError{Reason: "This is not a token that claude setup-token prints. One starts with " + tokenStart + " and is about a hundred characters long."}
	}
	return token, nil
}

// Setup implements subscriptions.Provider.
func (Provider) Setup() []string { return []string{"/bin/sh", "-c", setupScript} }

// Claude Code pays for these models with the person's credits, without asking, where the plan does not include them.
var paidApart = map[string]bool{"claude-fable": true, "claude-mythos": true}

// Serves implements subscriptions.Provider.
func (Provider) Serves(api, model string) bool {
	return api == llm.APIMessages && llm.IsClaude(model) && !paidApart[llm.Family(model)]
}

// Check implements subscriptions.Provider.
func (Provider) Check() subscriptions.Call {
	return subscriptions.Call{API: llm.APIMessages, Model: checkModel, Body: []byte(checkBody)}
}

// Command implements subscriptions.Provider.
func (Provider) Command(c subscriptions.Call) (subscriptions.Command, error) {
	r, err := readRequest(c.Body)
	if err != nil {
		return subscriptions.Command{}, err
	}
	files, err := r.files(sessionID(c.Session))
	if err != nil {
		return subscriptions.Command{}, err
	}
	return subscriptions.Command{
		Args:   []string{"/bin/sh", "-c", askScript, "ask", llm.BareID(c.Model), c.Effort, strconv.Itoa(r.MaxTokens)},
		Stdin:  files,
		Output: &reader{tools: len(r.Tools)},
	}, nil
}
