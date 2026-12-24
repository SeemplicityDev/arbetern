package commands

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	slacklib "github.com/slack-go/slack"

	"github.com/justmike1/arbetern/integrations/slack"
)

// contextMessageLimit is how many recent messages of a channel fetch_channel_context reads.
const contextMessageLimit = 50

func formatMessages(messages []slacklib.Message) string {
	if len(messages) == 0 {
		return "(no recent messages)"
	}

	total := len(messages)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Messages listed from NEWEST (message 1) to OLDEST (message %d):\n\n", total)
	idx := 1
	for i := 0; i < total; i++ {
		msg := messages[i]
		text := slack.MessageText(msg)
		if text == "" {
			continue
		}
		ts := msg.Timestamp
		if t, err := tsToTime(ts); err == nil {
			ts = t.UTC().Format("2006-01-02 15:04:05")
		}
		sender := msg.User
		if sender == "" && msg.Username != "" {
			sender = msg.Username
		}
		isBot := msg.BotID != ""
		if sender == "" && isBot {
			sender = "bot:" + msg.BotID
		}
		label := ""
		if idx == 1 {
			label = " [LATEST]"
		}
		if isBot {
			label += " [BOT]"
		}
		fmt.Fprintf(&sb, "Message %d%s [%s @%s] (thread_ts=%s): %s\n", idx, label, ts, sender, msg.Timestamp, text)
		idx++
	}
	if idx == 1 {
		return "(no recent messages with content)"
	}
	return sb.String()
}

func tsToTime(ts string) (time.Time, error) {
	parts := strings.SplitN(ts, ".", 2)
	if len(parts) == 0 || parts[0] == "" {
		return time.Time{}, fmt.Errorf("invalid timestamp")
	}
	sec, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid timestamp: %w", err)
	}
	return time.Unix(sec, 0), nil
}

// slackThreadURLRe matches Slack thread/message URLs like:
// https://org.slack.com/archives/C0123456789/p1771847194296799
// https://org.slack.com/archives/C0123456789/p1771849373029919?thread_ts=1771847194.296799&cid=C0123456789
var slackThreadURLRe = regexp.MustCompile(`https://[^/]+\.slack\.com/archives/([A-Z0-9]+)/p(\d{10})(\d{6})`)

// ParseSlackThreadURL extracts channelID and thread_ts from a Slack message URL.
// The "p" parameter encodes the timestamp as digits without a dot (e.g., p1771847194296799 → 1771847194.296799).
// If the URL has ?thread_ts=..., that value is used; otherwise the timestamp is derived from the "p" segment.
func ParseSlackThreadURL(rawURL string) (channelID, threadTS string, err error) {
	m := slackThreadURLRe.FindStringSubmatch(rawURL)
	if m == nil {
		return "", "", fmt.Errorf("not a valid Slack message URL")
	}
	channelID = m[1]
	// Check for explicit thread_ts query param.
	if idx := strings.Index(rawURL, "thread_ts="); idx >= 0 {
		rest := rawURL[idx+len("thread_ts="):]
		if ampIdx := strings.Index(rest, "&"); ampIdx >= 0 {
			rest = rest[:ampIdx]
		}
		threadTS = rest
	} else {
		// Derive from the p-segment: p<10-digit-seconds><6-digit-microseconds> → seconds.microseconds
		threadTS = m[2] + "." + m[3]
	}
	return channelID, threadTS, nil
}
