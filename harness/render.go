package harness

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxPromptRunes       = 2000
	maxBriefRunes        = 1200
	maxFieldRunes        = 120
	maxOrganizationRunes = 4000
	maxDeploymentRunes   = 6000
)

const organizationLabel = "About the organization, as one of its admins wrote it:"

const deploymentLabel = "About this deployment of arbetern, the assistant this session is part of, as its configuration says:"

const readingLabel = "What those words may refer to, as a small model read it from the conversation so far. It can be wrong, and the words above are what counts:"

const onRequestNote = "Tools on request: the tool list of this session holds the tools it most likely needs. " +
	"The tools below are not in that list, and the session may use them all the same. " +
	"When the work needs one, get its arguments from " + sessions.FindToolsTool + " and call it through " + sessions.CallToolTool + ". " +
	"Never tell the person that something cannot be done because its tool is only listed here."

var slackUserID = regexp.MustCompile(`^[UW][A-Z0-9]{6,}$`)

func verbatim(text string) Prompt {
	return Prompt{Text: text, Original: text}
}

func rewritten(planned, original string) Prompt {
	planned = clean(planned, maxPromptRunes)
	if planned == "" || planned == strings.TrimSpace(original) {
		return verbatim(original)
	}
	return Prompt{
		Text:      original + "\n\n" + readingLabel + "\n<<<\n" + planned + "\n>>>",
		Original:  original,
		Rewritten: true,
	}
}

func contextSection(r Request) string {
	var b strings.Builder
	b.WriteString("Asked by: " + who(r.Person))
	if !r.Clocked {
		now := r.Now
		if now.IsZero() {
			now = time.Now()
		}
		b.WriteString("\nTime now: " + now.UTC().Format("Monday 2006-01-02 15:04") + " UTC")
		if tz := oneLine(r.Person.Timezone, maxFieldRunes); tz != "" && tz != "Local" {
			if loc, err := time.LoadLocation(tz); err == nil {
				b.WriteString("; for the person it is " + now.In(loc).Format("Monday 2006-01-02 15:04") + " in " + tz)
			}
		}
	}
	b.WriteString("\nAnswer goes to: " + destination(r.Dest))
	if about := clean(r.Organization, maxOrganizationRunes); about != "" {
		b.WriteString("\n\n" + organizationLabel + "\n" + about)
	}
	if setup := clean(r.Deployment, maxDeploymentRunes); setup != "" {
		b.WriteString("\n\n" + deploymentLabel + "\n" + setup)
	}
	return b.String()
}

func onRequestSection(tools []Tool) string {
	if len(tools) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n" + onRequestNote)
	for _, g := range toolGroups(tools) {
		b.WriteString("\n- " + g.integration + ": " + strings.Join(g.names, ", "))
	}
	return b.String()
}

func who(p Person) string {
	name := oneLine(p.Name, maxFieldRunes)
	if name == "" {
		name = "unknown"
	}
	var details []string
	if id := oneLine(p.ID, maxFieldRunes); slackUserID.MatchString(id) {
		details = append(details, "Slack id "+id)
	} else if id != "" {
		details = append(details, "id "+id)
	}
	if email := oneLine(p.Email, maxFieldRunes); email != "" {
		details = append(details, email)
	}
	if title := oneLine(p.Title, maxFieldRunes); title != "" {
		details = append(details, title)
	}
	if len(details) == 0 {
		return name
	}
	return name + " (" + strings.Join(details, ", ") + ")"
}

func destination(dest origin.Source) string {
	switch dest.OrDefault() {
	case origin.Chat:
		return "the console session this request came from"
	case origin.Workflow:
		return "the output of a scheduled workflow run; nobody is present to answer questions"
	case origin.Dashboard:
		return "a dashboard panel; nobody is present to answer questions"
	case origin.Project:
		return "a project run; nobody is present to answer questions"
	}
	return "the Slack thread this request came from"
}

func clean(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		// The two ranges are bidirectional overrides, which reorder how text displays.
		case unicode.IsControl(r), r == utf8.RuneError, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:limit]))
}

func oneLine(s string, limit int) string {
	return clean(strings.Join(strings.Fields(clean(s, len(s))), " "), limit)
}
