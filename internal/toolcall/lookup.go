package toolcall

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/internal/text"
)

// The two tools through which a model finds and calls the tools on request.
const (
	FindTool = "find_tools"
	CallTool = "call_tool"
)

const (
	maxName      = 64
	maxDescribed = 6
	maxAlsoFound = 12
)

// FindSchema and CallSchema are the arguments of FindTool and CallTool.
var (
	FindSchema = json.RawMessage(`{"type":"object","properties":{"names":{"type":"array","items":{"type":"string"},"description":"Names of tools on request."},"query":{"type":"string","description":"Words to look for in names and descriptions, when no name fits."}}}`)
	CallSchema = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"The tool to call."},"arguments":{"type":"object","description":"Its arguments, as its JSON Schema asks for them."}},"required":["name","arguments"]}`)
)

// Tool is a tool as a lookup describes it.
type Tool struct {
	Name        string
	Integration string
	Description string
	Schema      json.RawMessage
	Write       bool
}

// Lookup answers for the tools a model may call without having them in its tool list.
type Lookup struct {
	// Prefix is what a model may put before a tool's name.
	Prefix    string
	Listed    []Tool
	OnRequest []Tool
}

// Bare is the name of a tool without the prefix a model may have put before it.
func (l Lookup) Bare(name string) string {
	return strings.TrimPrefix(strings.TrimSpace(name), l.Prefix)
}

func byName(tools []Tool, name string) (Tool, bool) {
	i := slices.IndexFunc(tools, func(t Tool) bool { return t.Name == name })
	if i < 0 {
		return Tool{}, false
	}
	return tools[i], true
}

func describe(t Tool) string {
	does := "reads"
	if t.Write {
		does = "changes data"
	}
	return t.Name + " (" + t.Integration + ", " + does + ")\n" + strings.TrimSpace(t.Description) + "\nArguments, as a JSON Schema: " + string(SchemaOrEmpty(t.Schema))
}

func namesOf(tools []Tool) string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}

func (l Lookup) named(names []string) string {
	var parts, later []string
	for _, given := range names {
		name := l.Bare(given)
		_, listed := byName(l.Listed, name)
		tool, ok := byName(l.OnRequest, name)
		switch {
		case name == "":
		case listed:
			parts = append(parts, name+" is in the tool list: call it directly.")
		case !ok:
			parts = append(parts, text.OneLine(name, maxName)+" is not a tool on request.")
		case len(parts) >= maxDescribed:
			later = append(later, name)
		default:
			parts = append(parts, describe(tool))
		}
	}
	if len(later) > 0 {
		parts = append(parts, "Ask again for: "+strings.Join(later, ", "))
	}
	return strings.Join(parts, "\n\n")
}

func (l Lookup) matching(query string) string {
	words := strings.Fields(strings.ToLower(query))
	type hit struct {
		tool  Tool
		score int
	}
	var hits []hit
	for _, t := range l.OnRequest {
		name, integration, description := strings.ToLower(t.Name), strings.ToLower(t.Integration), strings.ToLower(t.Description)
		score := 0
		for _, w := range words {
			switch {
			case strings.Contains(name, w):
				score += 4
			case strings.Contains(integration, w):
				score += 2
			case strings.Contains(description, w):
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{t, score})
		}
	}
	if len(hits) == 0 {
		return "No tool on request matches. These are on request: " + namesOf(l.OnRequest)
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
	var parts []string
	var also []Tool
	for i, h := range hits {
		switch {
		case i < maxDescribed:
			parts = append(parts, describe(h.tool))
		case len(also) < maxAlsoFound:
			also = append(also, h.tool)
		}
	}
	if len(also) > 0 {
		parts = append(parts, "Also matching: "+namesOf(also))
	}
	return strings.Join(parts, "\n\n")
}

// Find answers a call of FindTool.
func (l Lookup) Find(args json.RawMessage) (answer string, failed bool) {
	var in struct {
		Names []string `json:"names"`
		Query string   `json:"query"`
	}
	if json.Unmarshal(args, &in) != nil {
		return "Pass names as a list of tool names, or query as text.", true
	}
	var parts []string
	if found := l.named(in.Names); found != "" {
		parts = append(parts, found)
	}
	if strings.TrimSpace(in.Query) != "" {
		parts = append(parts, l.matching(in.Query))
	}
	if len(parts) == 0 {
		return "These tools are on request: " + namesOf(l.OnRequest), false
	}
	return strings.Join(parts, "\n\n"), false
}

// Called reads which tool a call of CallTool is for, and that tool's arguments.
func (l Lookup) Called(args json.RawMessage) (name string, inner json.RawMessage, ok bool) {
	var in struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(args, &in) != nil {
		return "", nil, false
	}
	name = l.Bare(in.Name)
	return name, Inner(in.Arguments), name != ""
}
