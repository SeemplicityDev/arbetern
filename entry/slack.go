package entry

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/sessions"
)

// Message is one Slack message as the entry sees it, whichever event carried it.
type Message struct {
	Channel     string
	ChannelType string
	User        string
	Text        string
	TS          string
	ThreadTS    string
	BotID       string
	SubType     string
	Mention     bool
	DeletedTS   string
}

const (
	channelDirect = "im"
	helpText      = "Mention me with what you need, for example `@Arbetern why did the last deploy fail?`. In a thread you started, just reply to continue, or say `stop` to cancel what I'm doing. Once someone else writes in it, mention me each time."
)

var (
	mentionRe = regexp.MustCompile(`<@([A-Z0-9]+)(?:\|[^>]*)?>`)
	anyoneRe  = regexp.MustCompile(`<(?:@|!subteam\^|!here|!channel|!everyone)`)
)

func mentions(text string) []string {
	var ids []string
	for _, m := range mentionRe.FindAllStringSubmatch(text, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

func mentionsBot(text, bot string) bool {
	for _, id := range mentions(text) {
		if id == bot {
			return true
		}
	}
	return false
}

func stripMention(text, bot string) string {
	return strings.TrimSpace(mentionRe.ReplaceAllStringFunc(text, func(m string) string {
		if sub := mentionRe.FindStringSubmatch(m); len(sub) > 1 && sub[1] == bot {
			return ""
		}
		return m
	}))
}

func plainSubType(sub string) bool {
	return sub == "" || sub == "file_share" || sub == "thread_broadcast"
}

func isStop(text string) bool {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(text), ".!")) {
	case "stop", "cancel", "abort":
		return true
	}
	return false
}

func threadKey(m Message) (key, thread string) {
	if m.ChannelType == channelDirect && m.ThreadTS == "" {
		return "slack:" + m.Channel + ":dm", ""
	}
	thread = m.ThreadTS
	if thread == "" {
		thread = m.TS
	}
	return "slack:" + m.Channel + ":" + thread, thread
}

func promptKey(m Message) string { return promptPrefix(m.Channel) + m.TS }

func promptPrefix(channel string) string { return "slack:" + channel + ":" }

func title(text string) string { return clip(strings.Join(strings.Fields(text), " "), 80) }

// HandleMessage decides what a Slack message means and stores it; a nil error means the event can be acknowledged.
func (e *Entry) HandleMessage(ctx context.Context, m Message) error {
	if m.SubType == "message_deleted" && m.DeletedTS != "" {
		return e.rootDeleted(ctx, m)
	}
	if !e.fromPerson(m.User, m.BotID, m.SubType) {
		return nil
	}
	text := stripMention(m.Text, e.o.BotUserID)
	key, thread := threadKey(m)
	if m.ChannelType != channelDirect {
		forUs, err := e.addressed(ctx, m, key)
		if !forUs {
			return err
		}
		if err != nil {
			logger.Warn("thread not read, taking the mention all the same", logs.ChannelAttr(m.Channel), logs.ThreadAttr(thread), logs.ErrAttr(err))
		}
	}
	p, err := e.o.Access.Principal(ctx, m.User)
	if err != nil {
		logger.Warn("who wrote a message could not be checked", logs.ChannelAttr(m.Channel), logs.MessageAttr(m.TS), logs.UserAttr(m.User), logs.ErrAttr(err))
		e.say(m.Channel, thread, "I couldn't check who you are in Slack just now, so I can't take this. Try again in a minute.")
		return nil
	}
	if p.External {
		return nil
	}
	switch {
	case text == "":
		e.say(m.Channel, thread, helpText)
		return nil
	case isStop(text):
		return e.stop(ctx, m, key, thread, p)
	}
	return e.takeRequest(ctx, Ask{
		Kind: sessions.KindThread, Source: origin.Slack, Key: key, PromptKey: promptKey(m), Speaker: p, Text: text,
		Channel: m.Channel, ThreadTS: thread, MessageTS: m.TS, Title: title(text),
	})
}

// takeRequest submits a request written in Slack and says there what became of it.
func (e *Entry) takeRequest(ctx context.Context, a Ask) error {
	out, err := e.Submit(ctx, a)
	switch {
	case errors.Is(err, errDenied):
		e.whisper(a.Channel, a.Speaker.ID, strings.TrimPrefix(err.Error(), errDenied.Error()+": "))
		return nil
	case errors.Is(err, sessions.ErrCapacity):
		e.say(a.Channel, a.ThreadTS, "I can't start another session right now: "+strings.TrimPrefix(err.Error(), sessions.ErrCapacity.Error()+": ")+". Try again once one has finished.")
		return nil
	case err != nil:
		return err
	}
	reaction := "eyes"
	if out.Busy {
		reaction = "hourglass_flowing_sand"
	}
	if out.Queued {
		if err := e.o.Slack.AddReaction(a.Channel, a.MessageTS, reaction); err != nil {
			logger.Warn("reaction not added", logs.ChannelAttr(a.Channel), logs.MessageAttr(a.MessageTS), logs.ErrAttr(err))
		}
	}
	return nil
}

func (e *Entry) rootDeleted(ctx context.Context, m Message) error {
	s, err := e.o.Sessions.Find(ctx, "slack:"+m.Channel+":"+m.DeletedTS)
	if err != nil || s == nil {
		return err
	}
	return e.o.Sessions.Close(ctx, s.ID, sessions.ReasonStopped)
}

func (e *Entry) sessionFor(ctx context.Context, key, user string) (*sessions.Session, error) {
	if s, err := e.o.Sessions.Find(ctx, key+"#"+user); err != nil || s != nil {
		return s, err
	}
	return e.o.Sessions.Find(ctx, key)
}

func (e *Entry) stop(ctx context.Context, m Message, key, thread string, p access.Principal) error {
	s, err := e.sessionFor(ctx, key, m.User)
	if err != nil {
		return err
	}
	if s == nil {
		e.say(m.Channel, thread, "Nothing is running here.")
		return nil
	}
	if !e.mayStop(s, p) {
		e.whisper(m.Channel, m.User, "Only the person who asked can stop this.")
		return nil
	}
	stopping, err := e.o.Sessions.Stop(ctx, s.ID)
	if err != nil {
		return err
	}
	if !stopping {
		e.say(m.Channel, thread, "Nothing is running here.")
		return nil
	}
	if err := e.o.Slack.AddReaction(m.Channel, m.TS, "octagonal_sign"); err != nil {
		logger.Warn("reaction not added", logs.ChannelAttr(m.Channel), logs.MessageAttr(m.TS), logs.ErrAttr(err))
	}
	return nil
}

func (e *Entry) mayStop(s *sessions.Session, p access.Principal) bool {
	return p.ID == s.Opener.ID || (s.Turn != nil && p.ID == s.Turn.Speaker.ID)
}

func (e *Entry) say(channel, thread, text string) {
	if _, err := e.o.Slack.PostMessageInThread(channel, thread, text); err != nil {
		logger.Error("message not posted", logs.ChannelAttr(channel), logs.ThreadAttr(thread), logs.ErrAttr(err))
	}
}

func (e *Entry) whisper(channel, user, text string) {
	if err := e.o.Slack.PostEphemeral(channel, user, text); err != nil {
		logger.Warn("private notice not posted", logs.ChannelAttr(channel), logs.UserAttr(user), logs.ErrAttr(err))
	}
}
