package github

import (
	"context"
	"regexp"
	"strings"

	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/provenance"
)

const markerPrefix = "<!-- arbetern"

var (
	markerRe       = regexp.MustCompile(`<!-- arbetern((?: [a-z]+=[^\s>]+)*) -->`)
	ownCommentRe   = regexp.MustCompile(`<!-- arbetern[^>]*-->`)
	footerRe       = regexp.MustCompile(`(?m)(?:^---[ \t]*\r?\n)?^_Automated via .*_[ \t]*\r?$`)
	fenceRe        = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
	codeSpanRe     = regexp.MustCompile("`[^`\n]*`")
	detailsRe      = regexp.MustCompile(`(?i)<(/?)details\b`)
	requesterRe    = regexp.MustCompile(`(?:Automated|requested) via [A-Za-z][A-Za-z ]{0,40}? by (.+?)(?: in (?:\[` + provenance.Product + `\]\([^)\s]*\)|` + provenance.Product + `))?[._]*(?:\r?\n|$)`)
	itemPhraseRe   = regexp.MustCompile(`via the "([^"\n]{1,200})" (?:workflow|dashboard)`)
	slackMentionRe = regexp.MustCompile(`\s*\(?<@([A-Z0-9]+)(?:\|[^>]*)?>\)?`)
)

// Marker renders the hidden comment that ends what arbetern writes on GitHub; unset facts are left out.
func Marker(m provenance.Mark) string {
	var b strings.Builder
	b.WriteString(markerPrefix)
	for _, a := range m.Attrs() {
		b.WriteString(" " + a.Key + "=" + a.Value)
	}
	b.WriteString(" -->")
	return b.String()
}

// Line is the visible sentence that ends a pull request description; a person's name keeps the Slack mention that descriptions without a marker are read back by.
func Line(m provenance.Mark) string {
	if m.IsZero() {
		return ""
	}
	if !m.Public {
		m.UserName = requester(m)
	}
	return "_" + m.Markdown() + "_"
}

// Sign ends a pull request description with a rule, the line and the marker, in place of any it already carries.
func Sign(description string, m provenance.Mark) string {
	if m.IsZero() {
		return description
	}
	return unsigned(description) + "\n\n---\n" + Line(m) + "\n" + Marker(m)
}

// SignComment ends a comment with the line, in place of any it already carries.
func SignComment(body string, m provenance.Mark) string {
	if m.IsZero() {
		return body
	}
	return unsigned(body) + "\n\n_" + m.Markdown() + "_"
}

func unsigned(text string) string {
	// Removing one comment can leave another that was written around it.
	for ownCommentRe.MatchString(text) {
		text = ownCommentRe.ReplaceAllString(text, "")
	}
	return Closed(strings.TrimSpace(footerRe.ReplaceAllString(text, "")))
}

// Closed ends what Markdown text leaves open, so that what follows it is neither shown as code nor hidden: a code fence, an HTML comment, a details element.
func Closed(text string) string {
	var prose strings.Builder
	fence := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		found := fenceRe.FindStringSubmatch(line)
		switch {
		case fence == "" && found != nil && (found[1][0] != '`' || !strings.Contains(found[2], "`")):
			fence = found[1]
		case fence == "":
			prose.WriteString(codeSpanRe.ReplaceAllString(line, "") + "\n")
		case found != nil && strings.HasPrefix(found[1], fence) && strings.TrimSpace(found[2]) == "":
			fence = ""
		}
	}
	if fence != "" {
		text += "\n" + fence
	}
	outside := prose.String()
	if open := strings.LastIndex(outside, "<!--"); open >= 0 && !strings.Contains(outside[open:], "-->") {
		text += "\n-->"
	}
	depth := 0
	for _, tag := range detailsRe.FindAllStringSubmatch(outside, -1) {
		if tag[1] == "" {
			depth++
		} else if depth > 0 {
			depth--
		}
	}
	return text + strings.Repeat("\n\n</details>", depth)
}

// MarkFor returns the mark as a repository may show it: as a public write when the repository is public or its visibility cannot be read.
func (c *Client) MarkFor(ctx context.Context, owner, repo string, m provenance.Mark) provenance.Mark {
	if !m.Private() {
		return m
	}
	public, err := c.IsPublic(ctx, owner, repo)
	m.Public = public || err != nil
	return m
}

// GitHub does not render <@U…>, so the name leads and the mention stays as the key back to the Slack profile.
func requester(m provenance.Mark) string {
	id, name := strings.TrimSpace(m.UserID), strings.TrimSpace(m.UserName)
	switch {
	case id == "" && name == "":
		return provenance.Unresolved
	case id == "":
		return name
	case name == "":
		return "<@" + id + ">"
	}
	return name + " (<@" + id + ">)"
}

// ParseMark reads back what Sign wrote into a pull request description; descriptions older than the marker yield the requester only.
func ParseMark(body string) provenance.Mark {
	m := provenance.FromAttrs(markerAttrs(body))
	said := body
	// The line arbetern wrote is the last one; a description from before the line names what it ran for in its opening sentence.
	if lines := footerRe.FindAllString(body, -1); len(lines) > 0 {
		said = strings.TrimSpace(lines[len(lines)-1])
	}
	switch m.Source {
	case origin.Project:
	case origin.Workflow, origin.Dashboard:
		if found := itemPhraseRe.FindStringSubmatch(said); found != nil {
			m.WorkflowName = strings.TrimSpace(found[1])
		}
	default:
		name, id := parseRequester(said)
		m.UserName = name
		if m.UserID == "" {
			m.UserID = id
		}
	}
	return m
}

func markerAttrs(body string) map[string]string {
	attrs := map[string]string{}
	found := markerRe.FindAllStringSubmatch(body, -1)
	if len(found) == 0 {
		return attrs
	}
	for _, kv := range strings.Fields(found[len(found)-1][1]) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			attrs[k] = v
		}
	}
	return attrs
}

func parseRequester(body string) (name, id string) {
	m := requesterRe.FindStringSubmatch(body)
	if m == nil {
		return "", ""
	}
	who := strings.TrimSpace(m[1])
	if mm := slackMentionRe.FindStringSubmatch(who); mm != nil {
		id = mm[1]
		who = strings.TrimSpace(slackMentionRe.ReplaceAllString(who, ""))
	}
	if who == provenance.Unresolved || strings.HasPrefix(who, "<@") {
		who = ""
	}
	return who, id
}

// MarkerIndex is where the hidden comment starts in a body arbetern wrote, or -1.
func MarkerIndex(body string) int { return strings.LastIndex(body, markerPrefix) }

// IsAutomatedPRBody reports whether a pull request body was written by arbetern.
func IsAutomatedPRBody(body string) bool { return MarkerIndex(body) >= 0 }

// OriginKind is what stands behind a pull request on the console's Pull requests page.
type OriginKind string

const (
	OriginUser      OriginKind = "user"
	OriginWorkflow  OriginKind = "workflow"
	OriginDashboard OriginKind = "dashboard"
	OriginProject   OriginKind = "project"
)

// Origin is the person, workflow, dashboard or project a pull request was opened for; Name is filled where the body carries it.
type Origin struct {
	Kind OriginKind `json:"kind"`
	ID   string     `json:"id,omitempty"`
	Name string     `json:"name,omitempty"`
}

// OriginOf returns who or what a pull request is listed under, or nil when its description names nobody.
func OriginOf(m provenance.Mark) *Origin {
	switch {
	case m.Source == origin.Project:
		return &Origin{Kind: OriginProject, ID: m.ProjectID}
	case m.Source == origin.Workflow:
		return &Origin{Kind: OriginWorkflow, ID: m.WorkflowID, Name: m.WorkflowName}
	case m.Source == origin.Dashboard:
		return &Origin{Kind: OriginDashboard, ID: m.WorkflowID, Name: m.WorkflowName}
	case m.UserID != "" || m.UserName != "":
		return &Origin{Kind: OriginUser, ID: m.UserID, Name: m.UserName}
	}
	return nil
}
