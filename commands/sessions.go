package commands

import (
	"context"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/llm"
)

// PostRecorder keeps which Slack threads besides its own a session wrote in, so that a reply there leads back to it.
type PostRecorder interface {
	// RecordPost takes the channel as the post named it, which may be a person or a channel's name.
	RecordPost(ctx context.Context, channel, threadTS string)
}

// SessionQuery names a session to read and how much of it.
type SessionQuery struct {
	// Session is an id or the address of a session's page.
	Session string
	// Transcript asks for every step after After in place of the requests and answers.
	Transcript bool
	After      int64
	// File asks for a file the session handed over in place of anything else, as text or, with Base64, encoded.
	File   string
	Base64 bool
}

// SessionHistory finds and reads arbetern's sessions for another one, as far as whoever that one runs for may open them in the console.
type SessionHistory interface {
	Find(ctx context.Context, of string) (string, error)
	Read(ctx context.Context, q SessionQuery) (string, error)
}

const (
	findSessionsDescription = "List the sessions of arbetern behind something: the sessions of a project's tasks with each task's ticket and pull requests, " +
		"the runs of a workflow, or the sessions that answered or posted in a Slack thread. Use it to find the session behind a message, a ticket or a pull request " +
		"arbetern wrote, then read that one with read_session. Of a workflow or a thread it lists only what read_session may read here; a project's list names every session of its tasks."
	findSessionsParams = `{"type":"object","properties":{` +
		`"of":{"type":"string","description":"A project or a workflow, by the link to its console page or its id, or a link to a Slack message. Leave it out for the Slack thread this session answers in."}}}`

	readSessionDescription = "Read what another session of arbetern did: what it ran for, what it was asked and what it answered, and for a project's session what the project recorded of its task. " +
		"With transcript, read its steps instead: what it wrote while it worked, the tools it called with their arguments, and what failed. What a tool returned is not kept. " +
		"Use it before saying why arbetern did something, and to go on where another session stopped. " +
		"It reads only what the person asking may open in the console, and nothing that is open to fewer people than this session."
	readSessionParams = `{"type":"object","properties":{` +
		`"session":{"type":"string","description":"The session's id (arb_ and 32 characters) or the link to its console page."},` +
		`"transcript":{"type":"boolean","description":"True for the steps in place of the requests and answers. Long ones come in parts."},` +
		`"after":{"type":"integer","description":"With transcript: the number of the last step already read. Each part ends with the one that reads the next part."},` +
		`"file":{"type":"string","description":"The name of a file the session handed over, to get its content in place of all else. In a session with a shell, call the tool there with arbetern-session tool for a large one and send its output to a file."},` +
		`"base64":{"type":"boolean","description":"With file: true for one that is not text, which comes encoded."}},` +
		`"required":["session"]}`
)

func (h *GeneralHandler) sessionTools() []llm.Tool {
	if !h.readsSessions {
		return nil
	}
	return []llm.Tool{
		functionTool(ToolFindSessions, findSessionsDescription, findSessionsParams),
		functionTool(ToolReadSession, readSessionDescription, readSessionParams),
	}
}

func (h *GeneralHandler) executeSessionTool(ctx context.Context, _, _, name, argsJSON string) (string, bool) {
	if name != ToolFindSessions && name != ToolReadSession {
		return "", false
	}
	args, errMsg := parseToolArgs[struct {
		Of         string  `json:"of"`
		Session    string  `json:"session"`
		Transcript bool    `json:"transcript"`
		After      flexInt `json:"after"`
		File       string  `json:"file"`
		Base64     bool    `json:"base64"`
	}](argsJSON)
	switch {
	case errMsg != "":
		return errMsg, true
	case h.history == nil:
		return "Error: this call belongs to no session that can read others.", true
	}
	var out string
	var err error
	if name == ToolFindSessions {
		out, err = h.history.Find(ctx, strings.TrimSpace(args.Of))
	} else {
		out, err = h.history.Read(ctx, SessionQuery{Session: strings.TrimSpace(args.Session), Transcript: args.Transcript, After: int64(args.After), File: strings.TrimSpace(args.File), Base64: args.Base64})
	}
	if err != nil {
		return fmt.Sprintf("Error: %v", err), true
	}
	return out, true
}
