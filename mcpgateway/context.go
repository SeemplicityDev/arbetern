package mcpgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/toolcall"
)

const (
	sourceContext = "context"

	// Clients keep an answer of more than 50,000 characters out of the conversation, so a context stays under it.
	maxContext      = 40000
	maxRequests     = 20
	maxRequestRunes = 300
	maxAnswerRunes  = 700
)

func (g *Gateway) contextTool() tool {
	return tool{
		source: sourceContext,
		Tool: toolcall.Tool{
			Name: "read_context",
			Description: "Read what arbetern knows of the organization: what it does, its repositories, and its Slack channels with how much was asked in each. " +
				"With of, read one channel instead, what is asked there and what was answered, or the person who connected you.",
			Schema: json.RawMessage(`{"type":"object","properties":{"of":{"type":"string","description":"A Slack channel by its name or id, or \"me\" for the person who connected you. Leave it out for the organization."}}}`),
		},
		run: func(ctx context.Context, p access.Principal, args json.RawMessage, _ map[string]json.RawMessage) answer {
			var in struct {
				Of string `json:"of"`
			}
			if json.Unmarshal(args, &in) != nil {
				return failure("Pass of as text: the name or id of a channel, or me.")
			}
			rd := commands.NewContextReader(g.c.Access.HasRole(ctx, p, access.RoleStateViewer), p.ID, p.Email)
			var out string
			var err error
			switch of := strings.TrimPrefix(strings.TrimSpace(in.Of), "#"); of {
			case "":
				out, err = g.organization(ctx, rd)
			case "me":
				out, err = g.person(ctx, p)
			default:
				out, err = g.channel(ctx, rd, of)
			}
			if err != nil {
				logger.Warn("what is remembered was not read for a client", logs.UserAttr(p.ID), logs.ErrAttr(err))
				return failure("What arbetern remembers could not be read just now. Try again in a minute.")
			}
			return answer{Text: text.Truncate(out, maxContext)}
		},
	}
}

func section(title, body string) string {
	if body = strings.TrimSpace(body); body == "" {
		return ""
	}
	return "# " + title + "\n" + body
}

func joined(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n\n")
}

func (g *Gateway) organization(ctx context.Context, rd commands.ContextReader) (string, error) {
	about, _, err := g.c.Memory.OrganizationAbout(ctx)
	if err != nil {
		return "", err
	}
	org, built, err := g.c.Memory.Organization(ctx)
	if err != nil {
		return "", err
	}
	var parts []string
	if about != nil {
		parts = append(parts, section("The organization, as one of its admins wrote it", about.Text))
	}
	if built {
		var repositories, channels strings.Builder
		for _, r := range org.Repositories {
			fmt.Fprintf(&repositories, "- %s%s\n", r.Name, aside(r.Description))
		}
		for _, c := range org.Channels {
			if rd.MayOpen(c.ChannelFacts) {
				fmt.Fprintf(&channels, "- %s (%s): asked %d times, last on %s\n", nameOf(c.ChannelFacts, c.ID), c.ID, c.Turns, c.LastSeen.Format(time.DateOnly))
			}
		}
		parts = append(parts,
			section("What arbetern learned from its repositories and public channels", org.Summary),
			section("Slack channels, each read with of", channels.String()),
			section("Repositories", repositories.String()))
	}
	if out := joined(parts...); out != "" {
		return out, nil
	}
	return "Nothing is known of the organization yet.", nil
}

func (g *Gateway) person(ctx context.Context, p access.Principal) (string, error) {
	profile, err := g.c.Memory.Profile(ctx, []string{p.ID, p.Email})
	if err != nil {
		return "", err
	}
	if len(profile.Turns) == 0 {
		return "arbetern remembers nothing of this person: they have not asked it anything lately.", nil
	}
	who := strings.Trim(profile.Person.Name+", "+profile.Person.Title, ", ")
	return joined(section("The person", who), section("What arbetern learned of them", profile.Summary), section("What they asked, the newest first", requests(profile.Turns))), nil
}

func (g *Gateway) channel(ctx context.Context, rd commands.ContextReader, of string) (string, error) {
	unknown := "Nothing that you may read is remembered of a channel " + text.OneLine(of, maxToolName) + ". read_context without of lists the channels."
	id := of
	if org, built, err := g.c.Memory.Organization(ctx); err != nil {
		return "", err
	} else if built {
		for _, c := range org.Channels {
			if strings.EqualFold(nameOf(c.ChannelFacts, c.ID), "#"+of) {
				id = c.ID
			}
		}
	}
	c, found, err := g.c.Memory.ChannelContext(ctx, id)
	switch {
	case err != nil:
		return "", err
	case !found, !rd.MayOpen(c.ChannelFacts):
		return unknown, nil
	}
	return joined(section("Slack channel "+nameOf(c.ChannelFacts, c.ID), c.Summary), section("What was asked there, the newest first", requests(c.Turns))), nil
}

func nameOf(c commands.ChannelFacts, id string) string {
	if c.Label == "" {
		return id
	}
	return "#" + strings.TrimPrefix(c.Label, "#")
}

func aside(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

func requests(turns []commands.UserContextTurn) string {
	var b strings.Builder
	for _, t := range turns[:min(len(turns), maxRequests)] {
		fmt.Fprintf(&b, "- %s: %s\n  Answer: %s\n", t.At.Format(time.DateOnly),
			text.OneLine(text.TruncateRunes(t.Question, maxRequestRunes), maxRequestRunes), text.OneLine(text.TruncateRunes(t.Answer, maxAnswerRunes), maxAnswerRunes))
	}
	return b.String()
}
