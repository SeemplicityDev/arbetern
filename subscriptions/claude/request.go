package claude

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// toolPrefix is how Claude Code names the tools of the MCP server "session"; the session's engine knows them without it.
	toolPrefix  = "mcp__session__"
	maxToolName = 128
	toolsNote   = "The names of your tools start with " + toolPrefix + " here. A tool that these instructions, a skill or a message name without it is the tool that ends with that name."

	// Claude Code leaves the oldest pictures and documents out of a request that holds more than this many.
	maxMedia = 100

	// A tar reader waits for a whole record, and the end of the archive is not the end of the command's input.
	tarRecord = 20 * 512
)

// Every field a request may have for Claude Code to take it as it is: one that is left out here would be lost on the way.
var carried = map[string]bool{
	"model": true, "messages": true, "system": true, "max_tokens": true, "stream": true, "tools": true, "thinking": true,
	"output_config": true, "metadata": true,
}

type request struct {
	Stream    bool            `json:"stream"`
	MaxTokens int             `json:"max_tokens"`
	System    json.RawMessage `json:"system"`
	Messages  []message       `json:"messages"`
	Tools     []tool          `json:"tools"`
	Thinking  struct {
		Type string `json:"type"`
	} `json:"thinking"`
	Output block `json:"output_config"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"input_schema"`
}

type block = map[string]json.RawMessage

func readRequest(body []byte) (*request, error) {
	var fields block
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, errors.New("the request is not a JSON object")
	}
	for name := range fields {
		if !carried[name] {
			return nil, fmt.Errorf("the request sets %q, which Claude Code has no option for", name)
		}
	}
	r := &request{}
	if err := json.Unmarshal(body, r); err != nil {
		return nil, errors.New("the request does not have the form of the Messages API")
	}
	for name := range r.Output {
		if name != "effort" {
			return nil, fmt.Errorf("the request sets %q of its output, which Claude Code has no option for", name)
		}
	}
	switch n := len(r.Messages); {
	case !r.Stream:
		return nil, errors.New("the request does not ask for a stream")
	case r.MaxTokens <= 0:
		return nil, errors.New("the request has no limit of output tokens")
	case r.Thinking.Type != "" && r.Thinking.Type != "adaptive":
		return nil, fmt.Errorf("the request asks for %q thinking, and Claude Code thinks as much as it needs", r.Thinking.Type)
	case n == 0 || r.Messages[0].Role != "user" || r.Messages[n-1].Role != "user":
		return nil, errors.New("the conversation does not start and end with the user")
	}
	return r, nil
}

func (r *request) files(session string) (io.Reader, error) {
	system, err := r.system()
	if err != nil {
		return nil, err
	}
	conversation, err := r.conversation(session)
	if err != nil {
		return nil, err
	}
	files := []struct {
		name string
		body []byte
	}{{"system.txt", system}, {"conversation.jsonl", conversation}}
	if len(r.Tools) > 0 {
		tools, err := r.toolList()
		if err != nil {
			return nil, err
		}
		files = append(files, []struct {
			name string
			body []byte
		}{{"tools.json", tools}, {"tools.sh", []byte(toolsScript)}}...)
	}
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		if err := w.WriteHeader(&tar.Header{Name: f.name, Mode: 0o400, Size: int64(len(f.body))}); err != nil {
			return nil, err
		}
		if _, err := w.Write(f.body); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if over := b.Len() % tarRecord; over > 0 {
		b.Write(make([]byte, tarRecord-over))
	}
	return &b, nil
}

func (r *request) system() ([]byte, error) {
	var parts []string
	if len(r.System) > 0 {
		blocks, err := blocksOf(r.System)
		if err != nil {
			return nil, err
		}
		for _, b := range blocks {
			var text string
			if json.Unmarshal(b["text"], &text) != nil {
				return nil, errors.New("the system prompt holds more than text")
			}
			parts = append(parts, text)
		}
	}
	if len(r.Tools) > 0 {
		parts = append(parts, toolsNote)
	}
	return []byte(strings.Join(parts, "\n\n")), nil
}

func (r *request) toolList() ([]byte, error) {
	type listed struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Schema      json.RawMessage `json:"inputSchema"`
	}
	tools := make([]listed, len(r.Tools))
	for i, t := range r.Tools {
		if t.Name == "" || len(toolPrefix+t.Name) > maxToolName || len(t.Schema) == 0 {
			return nil, fmt.Errorf("tool %d cannot be listed under its name", i+1)
		}
		tools[i] = listed(t)
	}
	return json.Marshal(map[string]any{"tools": tools})
}

// entry is one line of a transcript as Claude Code reads it back; its form belongs to the version that the image pins.
type entry struct {
	Parent    *string `json:"parentUuid"`
	Sidechain bool    `json:"isSidechain"`
	Type      string  `json:"type"`
	Message   any     `json:"message"`
	ID        string  `json:"uuid"`
	At        string  `json:"timestamp"`
	Session   string  `json:"sessionId"`
	Directory string  `json:"cwd"`
}

type answer struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Role         string         `json:"role"`
	Model        string         `json:"model"`
	Content      []block        `json:"content"`
	StopReason   string         `json:"stop_reason"`
	StopSequence *string        `json:"stop_sequence"`
	Usage        map[string]int `json:"usage"`
}

type question struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

func (r *request) conversation(session string) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	media := 0
	var parent *string
	for i, m := range r.Messages {
		content, err := blocksOf(m.Content)
		if err != nil {
			return nil, err
		}
		if content, err = carriedOver(content); err != nil {
			return nil, err
		}
		for _, b := range content {
			media += mediaIn(b)
		}
		if media > maxMedia {
			return nil, fmt.Errorf("the conversation holds more than %d pictures and documents", maxMedia)
		}
		last := i == len(r.Messages)-1
		switch {
		case len(content) == 0 && last:
			return nil, errors.New("the last message of the conversation has no content")
		case len(content) == 0:
			continue
		case last:
			// What comes after this block changes with every call, so the cache has to end here for the next call to find it.
			content[len(content)-1]["cache_control"] = json.RawMessage(`{"type":"ephemeral","ttl":"1h"}`)
		}
		id := newID()
		e := entry{Parent: parent, Type: m.Role, ID: id, At: now, Session: session, Directory: "/workspace"}
		switch m.Role {
		case "user":
			e.Message = question{Role: m.Role, Content: content}
		case "assistant":
			e.Message = answer{ID: id, Type: "message", Role: m.Role, Content: content, StopReason: "end_turn", Usage: map[string]int{"input_tokens": 0, "output_tokens": 0}}
		default:
			return nil, fmt.Errorf("the conversation has a message of the role %q", m.Role)
		}
		if err := enc.Encode(e); err != nil {
			return nil, err
		}
		parent = &id
	}
	return out.Bytes(), nil
}

func blocksOf(content json.RawMessage) ([]block, error) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return []block{{"type": json.RawMessage(`"text"`), "text": content}}, nil
	}
	var blocks []block
	if err := json.Unmarshal(content, &blocks); err != nil || len(blocks) == 0 {
		return nil, errors.New("a message of the conversation has no content")
	}
	return blocks, nil
}

// Thinking is left out: the provider refuses it anywhere but in the account and the exact conversation it was made in, and a call
// through Claude Code is another conversation each time.
func carriedOver(content []block) ([]block, error) {
	var kept []block
	for _, b := range content {
		var kind string
		if json.Unmarshal(b["type"], &kind) != nil {
			return nil, errors.New("a part of the conversation has no type")
		}
		switch kind {
		case "thinking", "redacted_thinking":
			continue
		case "text", "image", "document", "tool_result":
		case "tool_use":
			var name string
			if json.Unmarshal(b["name"], &name) != nil {
				return nil, errors.New("a tool call of the conversation has no name")
			}
			b["name"], _ = json.Marshal(toolPrefix + name)
		default:
			return nil, fmt.Errorf("the conversation has a part of the type %q", kind)
		}
		delete(b, "cache_control")
		kept = append(kept, b)
	}
	return kept, nil
}

func mediaIn(b block) int {
	var kind string
	_ = json.Unmarshal(b["type"], &kind)
	switch kind {
	case "image", "document":
		return 1
	case "tool_result":
		var parts []block
		_ = json.Unmarshal(b["content"], &parts)
		n := 0
		for _, p := range parts {
			n += mediaIn(p)
		}
		return n
	}
	return 0
}

// sessionID gives Claude Code one id for all calls of a session: the session's own digits, in the form it wants.
func sessionID(session string) string {
	_, digits, _ := strings.Cut(session, "_")
	if raw, err := hex.DecodeString(digits); err == nil && len(raw) == 16 {
		return uuid([16]byte(raw))
	}
	return newID()
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return uuid(b)
}

func uuid(b [16]byte) string {
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
