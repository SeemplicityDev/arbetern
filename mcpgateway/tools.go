package mcpgateway

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/redact"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/toolcall"
)

const maxAuditArgs = 2000

type answer struct {
	Text    string
	Failed  bool
	Refused bool
}

func failure(text string) answer { return answer{Text: text, Failed: true} }

type tool struct {
	toolcall.Tool
	source string // what its calls are counted under
	run    func(ctx context.Context, p access.Principal, args json.RawMessage, fields map[string]json.RawMessage) answer
}

func (g *Gateway) readable(grant access.Grant) (tools []commands.ToolInfo, withheld []string) {
	for _, t := range g.c.Toolbox.Catalog() {
		id := t.Policy.Integration
		switch {
		case t.Policy.Write, commands.NeedsThread(t.Name), !grant.Allows(id, access.Read):
		case !g.c.Sensitive.Sensitive(id):
			tools = append(tools, t)
		case !slices.Contains(withheld, id):
			withheld = append(withheld, id)
		}
	}
	return tools, withheld
}

func (g *Gateway) integrationTools(grant access.Grant) []tool {
	readable, _ := g.readable(grant)
	tools := make([]tool, len(readable))
	for i, t := range readable {
		tools[i] = tool{
			Tool:   toolcall.Tool{Name: t.Name, Integration: t.Policy.Integration, Description: t.Description, Schema: t.Schema},
			source: t.Policy.Integration,
			run: func(ctx context.Context, p access.Principal, args json.RawMessage, fields map[string]json.RawMessage) answer {
				return g.read(ctx, p, t, args, fields)
			},
		}
	}
	return tools
}

func (g *Gateway) read(ctx context.Context, p access.Principal, t commands.ToolInfo, args json.RawMessage, fields map[string]json.RawMessage) answer {
	reaches, ok := commands.Resources(t.Name, string(args))
	if !ok {
		return failure("This call names what it reaches in a way that cannot be read, so it was not made.")
	}
	res, ok := toolcall.Resources(fields, reaches.Channel, "")
	if !ok {
		return failure("Name the channel and the repository once each, as text.")
	}
	d := g.c.Access.Authorize(ctx, p, access.Request{Integration: t.Policy.Integration, Action: access.Read, Tool: t.Name, Resource: res})
	if !d.Allow {
		return answer{Text: d.Reason, Failed: true, Refused: true}
	}
	out, failed := g.c.Toolbox.Call(ctx, commands.CallContext{UserID: p.ID, Name: p.Name, Source: origin.Chat, History: g.c.History(p)}, t.Name, string(args))
	return answer{Text: out, Failed: failed}
}

// RecordCopy keeps in the audit log that p copied the header their clients sign in with.
func (g *Gateway) RecordCopy(ctx context.Context, p access.Principal) error {
	leave, err := g.turns.wait(ctx, p.ID)
	if err != nil {
		return err
	}
	defer leave()
	g.c.Audit.Record(access.Entry{Kind: access.AuditGateway, Principal: p.ID, Allowed: true, Detail: "copied their OAuth header"})
	return nil
}

func (g *Gateway) call(ctx context.Context, c caller, t tool, raw json.RawMessage) answer {
	args, fields, ok := toolcall.Canonical(raw)
	if !ok {
		return failure("The arguments must be one JSON object that names each argument once.")
	}
	leave, err := g.turns.wait(ctx, c.person.ID)
	if err != nil {
		return failure("The request ran out of time before this call started.")
	}
	defer leave()
	started := time.Now()
	out := t.run(ctx, c.person, args, fields)
	entry := access.Entry{
		Kind: access.AuditGateway, Principal: c.person.ID, Tool: t.Name, Integration: t.Integration, Action: access.Read,
		Args: text.Truncate(redact.Text(commands.RecordArgs(t.Name, string(args))), maxAuditArgs), Detail: c.client.String(),
	}
	tally := Tally{Calls: 1}
	switch {
	case out.Refused:
		tally.Refused, entry.Reason = 1, out.Text
	case out.Failed:
		tally.Failed = 1
		entry.Detail += ", failed"
		fallthrough
	default:
		entry.Allowed, entry.TookMS = true, time.Since(started).Milliseconds()
	}
	g.c.Audit.Record(entry)
	g.ledger.called(c.person.ID, c.client, t.source, tally)
	return out
}
