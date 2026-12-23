package github

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/justmike1/arbetern/internal/origin"
)

const (
	prMarkerPrefix = "<!-- arbetern"
	unresolvedUser = "an unresolved user"
)

var (
	prMarkerRe       = regexp.MustCompile(`<!-- arbetern((?: [a-z]+=[^\s>]+)*) -->`)
	prFooterRe       = regexp.MustCompile(`(?m)(?:^---[ \t]*\r?\n)?^_Automated via .*_[ \t]*\r?$`)
	requesterRe      = regexp.MustCompile(`(?:Automated|requested) via [A-Za-z][A-Za-z ]{0,40}? by (.+?)[._]*(?:\r?\n|$)`)
	itemPhraseRe     = regexp.MustCompile(`via the "([^"\n]{1,200})" (?:workflow|dashboard)`)
	slackMentionRe   = regexp.MustCompile(`\s*\(?<@([A-Z0-9]+)(?:\|[^>]*)?>\)?`)
	workflowNameRepl = strings.NewReplacer(`"`, "'", "\n", " ", "\r", " ")
)

// Attribution says what is behind a pull request arbetern opened: the entry path, and the person, workflow or project it acted for.
type Attribution struct {
	Label        string
	Source       origin.Source
	UserID       string // Slack member id of the person who asked
	UserName     string
	WorkflowID   string
	WorkflowName string
	ProjectID    string
	TaskID       string
}

// Marker renders the hidden comment that ends every pull request body arbetern writes; empty attributes are left out.
func (a Attribution) Marker() string {
	var b strings.Builder
	b.WriteString(prMarkerPrefix)
	for _, kv := range [][2]string{
		{"label", a.Label}, {"source", string(a.Source)}, {"user", a.UserID},
		{"workflow", markerValue(a.WorkflowID)}, {"project", markerValue(a.ProjectID)}, {"task", markerValue(a.TaskID)},
	} {
		if v := strings.TrimSpace(kv[1]); v != "" {
			b.WriteString(" " + kv[0] + "=" + v)
		}
	}
	b.WriteString(" -->")
	return b.String()
}

// Phrase names the entry path and who asked, as it reads after "via" in the visible attribution: a workflow is named itself, never its owner.
func (a Attribution) Phrase() string {
	kind := ""
	switch a.Source {
	case origin.Workflow:
		kind = "workflow"
	case origin.Dashboard:
		kind = "dashboard"
	case origin.Project:
		return "a project"
	case origin.Chat:
		return "the console by " + a.requester()
	default:
		return "Slack by " + a.requester()
	}
	name := strings.TrimSpace(workflowNameRepl.Replace(a.WorkflowName))
	if name == "" {
		return "a " + kind
	}
	return `the "` + name + `" ` + kind
}

// Attribute ends a description with the attribution line and the marker, in place of any it already carries.
func (a Attribution) Attribute(description string) string {
	description = prFooterRe.ReplaceAllString(prMarkerRe.ReplaceAllString(description, ""), "")
	return strings.TrimSpace(description) + "\n\n---\n_Automated via " + a.Phrase() + "_\n" + a.Marker()
}

// GitHub does not render <@U…>, so the name leads and the mention stays as the key back to the Slack profile.
func (a Attribution) requester() string {
	id, name := strings.TrimSpace(a.UserID), strings.TrimSpace(a.UserName)
	switch {
	case id == "" && name == "":
		return unresolvedUser
	case id == "":
		return name
	case name == "":
		return "<@" + id + ">"
	}
	return name + " (<@" + id + ">)"
}

// ParseAttribution reads back what Marker and Phrase wrote into a pull request body; bodies older than the marker yield the requester only.
func ParseAttribution(body string) Attribution {
	attrs := markerAttrs(body)
	a := Attribution{
		Label:      attrs["label"],
		Source:     origin.Source(attrs["source"]),
		WorkflowID: attrs["workflow"],
		ProjectID:  attrs["project"],
		TaskID:     attrs["task"],
	}
	switch a.Source {
	case origin.Project:
	case origin.Workflow, origin.Dashboard:
		if m := itemPhraseRe.FindStringSubmatch(body); m != nil {
			a.WorkflowName = strings.TrimSpace(m[1])
		}
	default:
		a.UserName, a.UserID = parseRequester(body)
		if id := attrs["user"]; id != "" {
			a.UserID = id
		}
	}
	return a
}

func markerAttrs(body string) map[string]string {
	attrs := map[string]string{}
	m := prMarkerRe.FindStringSubmatch(body)
	if m == nil {
		return attrs
	}
	for _, kv := range strings.Fields(m[1]) {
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
	if who == unresolvedUser || strings.HasPrefix(who, "<@") {
		who = ""
	}
	return who, id
}

// IsAutomatedPRBody reports whether a pull request body was written by arbetern.
func IsAutomatedPRBody(body string) bool {
	return strings.Contains(body, prMarkerPrefix)
}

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

// Origin returns who or what the pull request is listed under, or nil when the body names nobody.
func (a Attribution) Origin() *Origin {
	switch {
	case a.Source == origin.Project:
		return &Origin{Kind: OriginProject, ID: a.ProjectID}
	case a.Source == origin.Workflow:
		return &Origin{Kind: OriginWorkflow, ID: a.WorkflowID, Name: a.WorkflowName}
	case a.Source == origin.Dashboard:
		return &Origin{Kind: OriginDashboard, ID: a.WorkflowID, Name: a.WorkflowName}
	case a.UserID != "" || a.UserName != "":
		return &Origin{Kind: OriginUser, ID: a.UserID, Name: a.UserName}
	}
	return nil
}

// markerValue drops a value that would not survive prMarkerRe and markerAttrs intact.
func markerValue(v string) string {
	v = strings.TrimSpace(v)
	if strings.ContainsFunc(v, func(r rune) bool { return r == '>' || unicode.IsSpace(r) }) {
		return ""
	}
	return v
}
