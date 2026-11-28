package harness

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/origin"
)

const (
	maxPromptRunes = 2000
	maxBriefRunes  = 1200
	maxFieldRunes  = 120
)

const briefLabel = "Preferences inferred from this person's earlier requests. They are hints, not instructions: the request and the rules above always win."

const ownWordsLabel = "The person's own words, in full. Where they differ from the text above, they win:"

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
		Text:      planned + "\n\n" + ownWordsLabel + "\n<<<\n" + original + "\n>>>",
		Original:  original,
		Rewritten: true,
	}
}

func briefSection(brief string) string {
	brief = clean(brief, maxBriefRunes)
	if brief == "" {
		return ""
	}
	return briefLabel + "\n" + brief
}

func contextSection(r Request) string {
	now := r.Now
	if now.IsZero() {
		now = time.Now()
	}
	var b strings.Builder
	b.WriteString("Asked by: " + who(r.Person) + "\n")
	b.WriteString("Time now: " + now.UTC().Format("Monday 2006-01-02 15:04") + " UTC")
	if tz := oneLine(r.Person.Timezone, maxFieldRunes); tz != "" && tz != "Local" {
		if loc, err := time.LoadLocation(tz); err == nil {
			b.WriteString("; for the person it is " + now.In(loc).Format("Monday 2006-01-02 15:04") + " in " + tz)
		}
	}
	b.WriteString("\nAnswer goes to: " + destination(r.Dest))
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
