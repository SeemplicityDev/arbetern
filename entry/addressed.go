package entry

import (
	"context"
	"strings"

	slacklib "github.com/slack-go/slack"

	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/sessions"
)

const (
	markSharedSince = "shared_since"
	sharedNotice    = "_Someone else joined this thread, so from now on I only answer when I'm mentioned._"
)

func (e *Entry) addressed(ctx context.Context, m Message, key string) (bool, error) {
	mentioned := m.Mention || mentionsBot(m.Text, e.o.BotUserID)
	if m.ThreadTS == "" {
		return mentioned, nil
	}
	s, err := e.o.Sessions.Find(ctx, key)
	if err != nil || s == nil || sharedBy(s, m.TS) || mentioned && m.User == s.Opener.ID {
		return mentioned, err
	}
	thread, err := e.o.Slack.FetchThreadReplies(m.Channel, m.ThreadTS, threadFetch)
	if err != nil {
		return mentioned, err
	}
	since := e.sharedSince(m, thread)
	if since == "" {
		return mentioned || !asksNothing(m.Text), nil
	}
	first, err := e.o.Sessions.MarkOnce(ctx, s.ID, markSharedSince, since)
	if first && slack.MessageTime(since).After(s.CreatedAt) {
		e.say(m.Channel, m.ThreadTS, sharedNotice)
	}
	return mentioned, err
}

func sharedBy(s *sessions.Session, ts string) bool {
	since := s.Marks[markSharedSince]
	return since != "" && since <= ts
}

func (e *Entry) sharedSince(m Message, thread []slacklib.Message) string {
	// Without its first message the thread's author is unknown, so nobody may leave out the mention.
	if len(thread) == 0 || thread[0].Timestamp != m.ThreadTS {
		return m.ThreadTS
	}
	author := thread[0].User
	for _, r := range thread {
		if r.Timestamp < m.TS && r.User != author && e.fromPerson(r.User, r.BotID, r.SubType) {
			return r.Timestamp
		}
	}
	if m.User != author {
		return m.TS
	}
	return ""
}

func (e *Entry) fromPerson(user, botID, subType string) bool {
	return user != "" && user != e.o.BotUserID && botID == "" && plainSubType(subType)
}

func asksNothing(text string) bool {
	return strings.TrimSpace(text) == "" || anyoneRe.MatchString(text) || onlyThanks(text) || onlyEmoji(text)
}
