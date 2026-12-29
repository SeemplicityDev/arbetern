// Package provenance marks what arbetern writes to other systems with what it was written for, and where the console shows that.
package provenance

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/justmike1/arbetern/internal/origin"
)

// Product is the name the line gives arbetern.
const Product = "arbetern"

// Unresolved stands in for the person who asked when nobody is named.
const Unresolved = "an unresolved user"

var (
	signedRe    = regexp.MustCompile(`(?m)(?:^---[ \t]*\r?\n)?^Automated via [^\n]* in (?:\[` + Product + `\]\([^)\n]*\)|` + Product + `)((?: \|[^\r\n]*)?)[ \t]*\r?$`)
	quoteRepl   = strings.NewReplacer(`"`, "'")
	slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
)

// Mark says what is behind something arbetern wrote: the entry path, and the person, workflow, dashboard or project it acted for.
type Mark struct {
	Label        string
	Source       origin.Source
	UserID       string // Slack member id of the person who asked
	UserName     string
	WorkflowID   string // of a dashboard too
	WorkflowName string
	ProjectID    string
	ProjectName  string
	TaskID       string
	SessionID    string
	// Console is the console's address; without it the line carries no link.
	Console string
	// Public marks a write that anyone can read: its line names no person and has no link, and it records no session.
	Public bool
}

// Attr is one fact a mark records for programs.
type Attr struct{ Key, Value string }

// IsZero reports whether the mark names nothing; nothing is written for such a mark.
func (m Mark) IsZero() bool { return m == Mark{} }

// Private reports whether the mark carries what a public write leaves out: a person, the console's address or a session.
func (m Mark) Private() bool {
	return !m.IsZero() && !m.Public && (m.Console != "" || m.SessionID != "" || m.forPerson())
}

// Attrs lists what the mark records for programs, in a fixed order; a value that is empty, or holds a space or a ">", is left out.
func (m Mark) Attrs() []Attr {
	if m.Public {
		m.SessionID = ""
	}
	var out []Attr
	for _, a := range []Attr{
		{"label", m.Label}, {"source", string(m.Source)}, {"user", m.UserID},
		{"workflow", m.WorkflowID}, {"project", m.ProjectID}, {"task", m.TaskID}, {"session", m.SessionID},
	} {
		if v := attrValue(a.Value); v != "" {
			out = append(out, Attr{a.Key, v})
		}
	}
	return out
}

// FromAttrs is the mark that recorded facts describe; a workflow, dashboard or project is never read as the person who owns it.
func FromAttrs(attrs map[string]string) Mark {
	m := Mark{
		Label:      attrs["label"],
		Source:     origin.Source(attrs["source"]),
		WorkflowID: attrs["workflow"],
		ProjectID:  attrs["project"],
		TaskID:     attrs["task"],
		SessionID:  attrs["session"],
	}
	if m.forPerson() {
		m.UserID = attrs["user"]
	}
	return m
}

// Page is where the console shows what the mark names: the workflow, the dashboard or the project, else the session.
func (m Mark) Page() string {
	base := strings.TrimRight(strings.TrimSpace(m.Console), "/")
	if base == "" || m.Public {
		return ""
	}
	switch {
	case m.Source == origin.Workflow && m.Label != "" && m.WorkflowID != "":
		return base + "/ui/" + url.PathEscape(m.Label) + "/workflow/" + url.PathEscape(m.WorkflowID)
	case m.Source == origin.Dashboard && m.Label != "" && m.WorkflowID != "":
		return base + "/ui/" + url.PathEscape(m.Label) + "/dashboard/" + url.PathEscape(m.WorkflowID)
	case m.Source == origin.Project && m.ProjectID != "":
		return base + "/ui/project/" + url.PathEscape(m.ProjectID)
	case m.SessionID != "":
		return base + "/ui/session/" + url.PathEscape(m.SessionID)
	}
	return ""
}

// Person is the name of the person who asked, or a stand-in when nobody is named.
func (m Mark) Person() string {
	if name := oneLine(m.UserName); name != "" {
		return name
	}
	return Unresolved
}

// Markdown is the line with arbetern's name as a Markdown link.
func (m Mark) Markdown() string {
	return m.line(asIs, func(page string) string { return "[" + Product + "](" + page + ")" })
}

// HTML is the line as an HTML fragment.
func (m Mark) HTML() string {
	return m.line(html.EscapeString, func(page string) string {
		return `<a href="` + html.EscapeString(page) + `">` + Product + `</a>`
	})
}

// Slack is the line in Slack mrkdwn.
func (m Mark) Slack() string {
	return m.line(slackEscape.Replace, func(page string) string { return "<" + page + "|" + Product + ">" })
}

// SlackText is the line for the text of a Slack message, the page after it as an address Slack links by itself.
func (m Mark) SlackText() string {
	return m.line(slackEscape.Replace, func(page string) string { return Product + " (" + page + ")" })
}

// Text is the line as plain text, the page after it.
func (m Mark) Text() string {
	return m.line(asIs, func(page string) string { return Product + " (" + page + ")" })
}

// SignMarkdown ends text with a rule and the line, in place of a line it already carries; what followed that line on its row stays.
func (m Mark) SignMarkdown(text string) string {
	if m.IsZero() {
		return text
	}
	line := "---\n" + m.Markdown()
	if earlier := signedRe.FindAllStringSubmatch(text, -1); len(earlier) > 0 {
		line += strings.TrimRight(earlier[len(earlier)-1][1], " \t")
	}
	return below(signedRe.ReplaceAllString(text, ""), line)
}

// CutClosing splits text that ends with the line into what comes before it and the rule and line, so a converter can render the two apart.
func CutClosing(text string) (body, closing string) {
	found := signedRe.FindAllStringIndex(text, -1)
	if len(found) == 0 {
		return text, ""
	}
	last := found[len(found)-1]
	if strings.TrimSpace(text[last[1]:]) != "" {
		return text, ""
	}
	return text[:last[0]], strings.TrimSpace(text[last[0]:])
}

// SignHTML ends an HTML fragment with a rule and the line.
func (m Mark) SignHTML(fragment string) string {
	if m.IsZero() {
		return fragment
	}
	return fragment + "<hr /><p><em>" + m.HTML() + "</em></p>"
}

// SignText ends plain text with the line.
func (m Mark) SignText(text string) string {
	if m.IsZero() {
		return text
	}
	return below(text, m.Text())
}

func (m Mark) forPerson() bool {
	switch m.Source {
	case origin.Workflow, origin.Dashboard, origin.Project:
		return false
	}
	return true
}

func (m Mark) via() string {
	switch m.Source {
	case origin.Workflow:
		return named(m.WorkflowName, "workflow")
	case origin.Dashboard:
		return named(m.WorkflowName, "dashboard")
	case origin.Project:
		return named(m.ProjectName, "project")
	case origin.Chat:
		return "the console" + m.by()
	}
	return "Slack" + m.by()
}

func (m Mark) by() string {
	if m.Public {
		return ""
	}
	return " by " + m.Person()
}

func (m Mark) line(escape func(string) string, link func(page string) string) string {
	if m.IsZero() {
		return ""
	}
	name := Product
	if page := m.Page(); page != "" {
		name = link(page)
	}
	return escape("Automated via "+m.via()+" in ") + name
}

func named(name, kind string) string {
	if name = quoteRepl.Replace(oneLine(name)); name == "" {
		return "a " + kind
	}
	return `the "` + name + `" ` + kind
}

func below(text, line string) string {
	if text = strings.TrimSpace(text); text == "" {
		return line
	}
	return text + "\n\n" + line
}

func asIs(s string) string { return s }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func attrValue(v string) string {
	v = strings.TrimSpace(v)
	if strings.ContainsFunc(v, func(r rune) bool { return r == '>' || unicode.IsSpace(r) }) {
		return ""
	}
	return v
}
