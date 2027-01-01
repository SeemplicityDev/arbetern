package slack

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/slack-go/slack"
)

var slackLinkRe = regexp.MustCompile(`<(https?://[^|>]+)(?:\|[^>]*)?>`)

// MessageURL is the link to a message of a channel in the workspace whose URL auth.test gives.
func MessageURL(teamURL, channelID, ts string) string {
	return strings.TrimRight(teamURL, "/") + "/archives/" + channelID + "/p" + strings.Replace(ts, ".", "", 1)
}

// MessageTime is when a message with this timestamp was posted, zero when it is not a timestamp.
func MessageTime(ts string) time.Time {
	secs, frac, _ := strings.Cut(ts, ".")
	s, err := strconv.ParseInt(secs, 10, 64)
	if err != nil {
		return time.Time{}
	}
	us, _ := strconv.ParseInt((frac + "000000")[:6], 10, 64)
	return time.Unix(s, us*int64(time.Microsecond)).UTC()
}

// MessageText renders a message as its readers see it: its text, what its blocks and attachments show besides, and the names of its files.
func MessageText(msg slack.Message) string {
	text := expandSlackLinks(msg.Text)
	said := text
	if standIn(text) {
		said = ""
	}
	var parts []string
	if lines := unsaid(blockLines(msg.Blocks.BlockSet), said); len(lines) > 0 {
		parts = append(parts, strings.Join(lines, "\n"))
	}
	for _, att := range msg.Attachments {
		if lines := attachmentLines(att); len(lines) > 0 {
			parts = append(parts, strings.Join(lines, "\n"))
		}
	}
	if names := fileNames(msg.Files); names != "" {
		parts = append(parts, names)
	}
	if text != "" && (said != "" || len(parts) == 0) {
		parts = append([]string{text}, parts...)
	}
	return strings.Join(parts, "\n---\n")
}

func attachmentLines(att slack.Attachment) []string {
	var lines []string
	if att.Pretext != "" {
		lines = append(lines, expandSlackLinks(att.Pretext))
	}
	if att.Title != "" {
		title := att.Title
		if att.TitleLink != "" {
			title += " (" + att.TitleLink + ")"
		}
		lines = append(lines, title)
	}
	if att.Text != "" {
		lines = append(lines, expandSlackLinks(att.Text))
	}
	for _, f := range att.Fields {
		lines = append(lines, f.Title+": "+f.Value)
	}
	for _, action := range att.Actions {
		if action.URL != "" {
			lines = append(lines, action.Text+": "+action.URL)
		}
	}
	lines = append(lines, blockLines(att.Blocks.BlockSet)...)
	if len(lines) == 0 && att.Fallback != "" && !standIn(att.Fallback) {
		lines = append(lines, expandSlackLinks(att.Fallback))
	}
	return lines
}

func fileNames(files []slack.File) string {
	var names []string
	for _, f := range files {
		if name := cmp.Or(f.Title, f.Name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "Files: " + strings.Join(names, ", ")
}

// What Slack puts where it cannot show a message or an attachment as text.
var standIns = []string{"This content can't be displayed.", "[no preview available]"}

func standIn(text string) bool {
	return slices.Contains(standIns, strings.ReplaceAll(strings.TrimSpace(text), "’", "'"))
}

// unsaid drops the lines whose every word is in text: what a person writes arrives as the message's text and again as a block.
func unsaid(lines []string, text string) []string {
	if text == "" {
		return lines
	}
	said := map[string]bool{}
	for _, w := range words(text) {
		said[w] = true
	}
	return slices.DeleteFunc(lines, func(line string) bool {
		return !slices.ContainsFunc(words(line), func(w string) bool { return !said[w] })
	})
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// expandSlackLinks strips the angle brackets from bare <https://url> links so the
// URL is visible for extraction. Labeled links (<https://url|label>) are returned
// verbatim: the URL is already extractable inside the brackets, and rewriting them
// made a scheduled run that re-reads its own prior post echo the de-linked form
// back into its next post.
func expandSlackLinks(text string) string {
	return slackLinkRe.ReplaceAllStringFunc(text, func(match string) string {
		inner := match[1 : len(match)-1] // strip < >
		if strings.Contains(inner, "|") {
			return match
		}
		return inner
	})
}
