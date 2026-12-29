package slack

import (
	"regexp"
	"strconv"
	"strings"
	"time"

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

// MessageText renders a message as the tools show it: its text, then each attachment's parts and the links of its buttons.
func MessageText(msg slack.Message) string {
	var parts []string

	if msg.Text != "" {
		parts = append(parts, expandSlackLinks(msg.Text))
	}

	for _, att := range msg.Attachments {
		var attParts []string
		if att.Pretext != "" {
			attParts = append(attParts, expandSlackLinks(att.Pretext))
		}
		if att.Title != "" {
			title := att.Title
			if att.TitleLink != "" {
				title += " (" + att.TitleLink + ")"
			}
			attParts = append(attParts, title)
		}
		if att.Text != "" {
			attParts = append(attParts, expandSlackLinks(att.Text))
		}
		for _, f := range att.Fields {
			attParts = append(attParts, f.Title+": "+f.Value)
		}
		for _, action := range att.Actions {
			if action.URL != "" {
				attParts = append(attParts, action.Text+": "+action.URL)
			}
		}
		attParts = append(attParts, contextTexts(att.Blocks.BlockSet)...)
		attParts = append(attParts, extractBlockURLs(att.Blocks.BlockSet)...)
		if len(attParts) == 0 && att.Fallback != "" {
			attParts = append(attParts, expandSlackLinks(att.Fallback))
		}
		if len(attParts) > 0 {
			parts = append(parts, strings.Join(attParts, "\n"))
		}
	}

	parts = append(parts, extractBlockURLs(msg.Blocks.BlockSet)...)

	return strings.Join(parts, "\n---\n")
}

func contextTexts(blocks []slack.Block) []string {
	var texts []string
	for _, block := range blocks {
		note, ok := block.(*slack.ContextBlock)
		if !ok {
			continue
		}
		for _, element := range note.ContextElements.Elements {
			if text, ok := element.(*slack.TextBlockObject); ok && text.Text != "" {
				texts = append(texts, expandSlackLinks(text.Text))
			}
		}
	}
	return texts
}

func extractBlockURLs(blocks []slack.Block) []string {
	var urls []string
	for _, block := range blocks {
		switch b := block.(type) {
		case *slack.ActionBlock:
			if b.Elements != nil {
				for _, elem := range b.Elements.ElementSet {
					if btn, ok := elem.(*slack.ButtonBlockElement); ok && btn.URL != "" {
						label := btn.ActionID
						if btn.Text != nil {
							label = btn.Text.Text
						}
						urls = append(urls, label+": "+btn.URL)
					}
				}
			}
		case *slack.SectionBlock:
			if b.Accessory != nil && b.Accessory.ButtonElement != nil && b.Accessory.ButtonElement.URL != "" {
				btn := b.Accessory.ButtonElement
				label := btn.ActionID
				if btn.Text != nil {
					label = btn.Text.Text
				}
				urls = append(urls, label+": "+btn.URL)
			}
		}
	}
	return urls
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
