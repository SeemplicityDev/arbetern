package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/sessions"
)

const (
	maxDescribed = 6
	maxAlsoFound = 12
)

var lookupTools = []sessions.Tool{
	{
		Name: sessions.FindToolsTool,
		Description: "Describes tools on request: tools this session may use that are not in its tool list. The session's context names them. " +
			"Pass names to get what those tools do and the arguments they take, or a query to search every tool on request by words. " +
			"Call a tool it describes through " + sessions.CallToolTool + ".",
		Schema: json.RawMessage(`{"type":"object","properties":{"names":{"type":"array","items":{"type":"string"},"description":"Names of tools on request."},"query":{"type":"string","description":"Words to look for in names and descriptions, when no name fits."}}}`),
	},
	{
		Name: sessions.CallToolTool,
		Description: "Calls a tool on request, with the arguments " + sessions.FindToolsTool + " gave for it. " +
			"The call is checked, confirmed and answered like a call to a tool in the tool list.",
		Schema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"The tool to call."},"arguments":{"type":"object","description":"Its arguments, as its JSON Schema asks for them."}},"required":["name","arguments"]}`),
	},
}

func bareName(name string) string {
	return strings.TrimPrefix(strings.TrimSpace(name), sessions.GatewayToolPrefix)
}

func (t toolset) isLookup(name string) bool {
	return len(t.onRequest) > 0 && (name == sessions.FindToolsTool || name == sessions.CallToolTool)
}

func (t toolset) reachable(name string) (sessions.ToolSpec, bool) {
	if spec, ok := t.spec(name); ok {
		return spec, true
	}
	i := slices.IndexFunc(t.onRequest, func(s sessions.ToolSpec) bool { return s.Name == name })
	if i < 0 {
		return sessions.ToolSpec{}, false
	}
	return t.onRequest[i], true
}

func describe(spec sessions.ToolSpec) string {
	does := "reads"
	if spec.Write {
		does = "changes data"
	}
	return spec.Name + " (" + spec.Integration + ", " + does + ")\n" + strings.TrimSpace(spec.Description) + "\nArguments, as a JSON Schema: " + string(schemaOrEmpty(spec.Schema))
}

func namesOf(specs []sessions.ToolSpec) string {
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return strings.Join(names, ", ")
}

func (t toolset) named(names []string) string {
	var parts, later []string
	for _, given := range names {
		name := bareName(given)
		spec, ok := t.reachable(name)
		switch _, listed := t.spec(name); {
		case name == "":
		case listed:
			parts = append(parts, name+" is in the tool list: call it directly.")
		case !ok:
			parts = append(parts, clean(name, maxToolName)+" is not a tool on request.")
		case len(parts) >= maxDescribed:
			later = append(later, name)
		default:
			parts = append(parts, describe(spec))
		}
	}
	if len(later) > 0 {
		parts = append(parts, "Ask again for: "+strings.Join(later, ", "))
	}
	return strings.Join(parts, "\n\n")
}

func (t toolset) matching(query string) string {
	words := strings.Fields(strings.ToLower(query))
	type hit struct {
		spec  sessions.ToolSpec
		score int
	}
	var hits []hit
	for _, spec := range t.onRequest {
		name, integration, description := strings.ToLower(spec.Name), strings.ToLower(spec.Integration), strings.ToLower(spec.Description)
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
			hits = append(hits, hit{spec, score})
		}
	}
	if len(hits) == 0 {
		return "No tool on request matches. These are on request: " + namesOf(t.onRequest)
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
	var parts []string
	var also []sessions.ToolSpec
	for i, h := range hits {
		switch {
		case i < maxDescribed:
			parts = append(parts, describe(h.spec))
		case len(also) < maxAlsoFound:
			also = append(also, h.spec)
		}
	}
	if len(also) > 0 {
		parts = append(parts, "Also matching: "+namesOf(also))
	}
	return strings.Join(parts, "\n\n")
}

func (t toolset) find(args json.RawMessage) (string, bool) {
	var in struct {
		Names []string `json:"names"`
		Query string   `json:"query"`
	}
	if json.Unmarshal(args, &in) != nil {
		return "Pass names as a list of tool names, or query as text.", true
	}
	var parts []string
	if found := t.named(in.Names); found != "" {
		parts = append(parts, found)
	}
	if strings.TrimSpace(in.Query) != "" {
		parts = append(parts, t.matching(in.Query))
	}
	if len(parts) == 0 {
		return "These tools are on request: " + namesOf(t.onRequest), false
	}
	return strings.Join(parts, "\n\n"), false
}

// A model may send the arguments as the text of an object in place of the object.
func innerArguments(raw json.RawMessage) json.RawMessage {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, jsonNull) {
		return json.RawMessage("{}")
	}
	var text string
	if raw[0] == '"' && json.Unmarshal(raw, &text) == nil {
		return json.RawMessage(text)
	}
	return raw
}

func (g *gateway) callLookup(ctx context.Context, s *sessions.Session, set toolset, name string, args json.RawMessage) (string, bool) {
	if name == sessions.FindToolsTool {
		return set.find(args)
	}
	var in struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(args, &in) != nil || bareName(in.Name) == "" {
		return "Name the tool to call, and give its arguments as an object.", true
	}
	spec, ok := set.reachable(bareName(in.Name))
	if !ok {
		return clean(bareName(in.Name), maxToolName) + " is not a tool of this session. " + sessions.FindToolsTool + " describes the tools on request.", true
	}
	inner, fields, ok := canonicalArgs(innerArguments(in.Arguments))
	if !ok {
		return "The arguments of " + spec.Name + " must be one JSON object that names each argument once.", true
	}
	return g.callIntegration(ctx, s, spec, inner, fields)
}

// A call made through the lookup is recorded as a call of the tool it reached, so its arguments are kept the way that tool's are.
func reachedTool(e sessions.Event) sessions.Event {
	if e.Type != sessions.EventToolCalled || e.Tool != sessions.GatewayToolPrefix+sessions.CallToolTool || bareName(e.Args["name"]) == "" {
		return e
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(e.Args["arguments"]), &fields)
	e.Tool = sessions.GatewayToolPrefix + bareName(e.Args["name"])
	e.Args = make(map[string]string, len(fields))
	for name, value := range fields {
		var text string
		if json.Unmarshal(value, &text) != nil {
			text = string(value)
		}
		e.Args[name] = text
	}
	return e
}
