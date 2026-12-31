package gateway

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/toolcall"
	"github.com/justmike1/arbetern/sessions"
)

var lookupTools = []sessions.Tool{
	{
		Name: sessions.FindToolsTool,
		Description: "Describes tools on request: tools this session may use that are not in its tool list. The session's context names them. " +
			"Pass names to get what those tools do and the arguments they take, or a query to search every tool on request by words. " +
			"Call a tool it describes through " + sessions.CallToolTool + ".",
		Schema: toolcall.FindSchema,
	},
	{
		Name: sessions.CallToolTool,
		Description: "Calls a tool on request, with the arguments " + sessions.FindToolsTool + " gave for it. " +
			"The call is checked, confirmed and answered like a call to a tool in the tool list.",
		Schema: toolcall.CallSchema,
	},
}

func bareName(name string) string {
	return toolcall.Lookup{Prefix: sessions.GatewayToolPrefix}.Bare(name)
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

func (t toolset) lookup() toolcall.Lookup {
	tools := func(specs []sessions.ToolSpec) []toolcall.Tool {
		out := make([]toolcall.Tool, len(specs))
		for i, s := range specs {
			out[i] = toolcall.Tool{Name: s.Name, Integration: s.Integration, Description: s.Description, Schema: s.Schema, Write: s.Write}
		}
		return out
	}
	return toolcall.Lookup{Prefix: sessions.GatewayToolPrefix, Listed: tools(t.specs), OnRequest: tools(t.onRequest)}
}

func (g *gateway) callLookup(ctx context.Context, s *sessions.Session, set toolset, name string, args json.RawMessage) (string, bool) {
	lookup := set.lookup()
	if name == sessions.FindToolsTool {
		return lookup.Find(args)
	}
	called, inner, ok := lookup.Called(args)
	if !ok {
		return "Name the tool to call, and give its arguments as an object.", true
	}
	spec, ok := set.reachable(called)
	if !ok {
		return text.OneLine(called, maxToolName) + " is not a tool of this session. " + sessions.FindToolsTool + " describes the tools on request.", true
	}
	inner, fields, ok := toolcall.Canonical(inner)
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
