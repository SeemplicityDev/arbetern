package slack

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"time"

	slacklib "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
)

// storeBudget is how long an event may take to be stored before it is acknowledged anyway; Slack redelivers what is not acknowledged in time.
const storeBudget = 2500 * time.Millisecond

// Inbound is a message event from Slack: a mention, a thread reply or a direct message.
type Inbound struct {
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

// Click is a button pressed on one of the bot's messages.
type Click struct {
	ActionID  string
	Value     string
	User      string
	Channel   string
	MessageTS string
}

// Handlers receive what the listener hears. OnMessage returns an error when the message could not be stored, which leaves the event unacknowledged.
type Handlers struct {
	OnMessage func(ctx context.Context, m Inbound) error
	OnClick   func(ctx context.Context, c Click)
}

const commandsGone = "Slash commands are gone. Mention me in a channel or a thread, or send me a direct message, with what you need."

type acker interface {
	Ack(req socketmode.Request, payload ...any) error
}

// Listener holds one Socket Mode connection and hands mentions, messages and button clicks to its handlers.
type Listener struct {
	sm       *socketmode.Client
	acks     acker
	h        Handlers
	commands sync.Map
}

// NewListener connects with the app-level token, to Slack's own API unless apiURL names another endpoint; set SOCKET_MODE_DEBUG=1 for wire logging.
func NewListener(appToken, botToken, apiURL string, h Handlers) *Listener {
	debug := os.Getenv("SOCKET_MODE_DEBUG") == "1"
	library := slog.NewLogLogger(logger.Handler(), slog.LevelInfo)
	api := slacklib.New(botToken, slacklib.OptionAppLevelToken(appToken), slacklib.OptionDebug(debug), slacklib.OptionLog(library), slacklib.OptionAPIURL(APIURL(apiURL)))
	sm := socketmode.New(api, socketmode.OptionDebug(debug), socketmode.OptionLog(library))
	return &Listener{sm: sm, acks: sm, h: h}
}

// Run listens until ctx ends or the connection is closed for good; it reconnects by itself.
func (l *Listener) Run(ctx context.Context) {
	safego.Go("slack: listener events", func() {
		for evt := range l.sm.Events {
			safego.Run("slack: event "+string(evt.Type), func() { l.dispatch(evt) })
		}
	})
	if err := l.sm.RunContext(ctx); ctx.Err() == nil {
		logger.Error("listener stopped", logs.ErrAttr(err))
	}
}

func (l *Listener) ack(evt socketmode.Event, payload ...any) {
	if evt.Request != nil {
		if err := l.acks.Ack(*evt.Request, payload...); err != nil {
			logger.Warn("an event could not be acknowledged", eventAttr(string(evt.Type)), logs.ErrAttr(err))
		}
	}
}

func (l *Listener) dispatch(evt socketmode.Event) {
	switch evt.Type {
	case socketmode.EventTypeEventsAPI:
		api, ok := evt.Data.(slackevents.EventsAPIEvent)
		if !ok || api.Type != slackevents.CallbackEvent {
			l.ack(evt)
			return
		}
		m, ok := inbound(api.InnerEvent.Data)
		if !ok || l.h.OnMessage == nil {
			l.ack(evt)
			return
		}
		l.store(evt, m)
	case socketmode.EventTypeInteractive:
		l.ack(evt)
		cb, ok := evt.Data.(slacklib.InteractionCallback)
		if !ok || cb.Type != slacklib.InteractionTypeBlockActions || l.h.OnClick == nil {
			return
		}
		for _, a := range cb.ActionCallback.BlockActions {
			c := Click{ActionID: a.ActionID, Value: a.Value, User: cb.User.ID, Channel: cb.Channel.ID, MessageTS: cb.Container.MessageTs}
			safego.Go("slack: click "+a.ActionID, func() { l.h.OnClick(context.Background(), c) })
		}
	case socketmode.EventTypeSlashCommand:
		if cmd, ok := evt.Data.(slacklib.SlashCommand); ok {
			if _, seen := l.commands.LoadOrStore(cmd.Command, true); !seen {
				logger.Info("answered a slash command with how to ask instead: arbetern has none, so remove it from the Slack app", commandAttr(cmd.Command))
			}
		}
		l.ack(evt, map[string]string{"response_type": "ephemeral", "text": commandsGone})
	case socketmode.EventTypeConnected:
		logger.Info("listener connected")
	case socketmode.EventTypeConnectionError:
		logger.Warn("connection error, trying again")
	case socketmode.EventTypeConnecting, socketmode.EventTypeHello:
	default:
		l.ack(evt)
	}
}

func (l *Listener) store(evt socketmode.Event, m Inbound) {
	done := make(chan error, 1)
	safego.Go("slack: message", func() { done <- l.h.OnMessage(context.Background(), m) })
	select {
	case err := <-done:
		if err != nil {
			logger.Warn("a message was not stored, so it is left for redelivery", logs.MessageAttr(m.TS), logs.ChannelAttr(m.Channel), logs.ErrAttr(err))
			return
		}
	case <-time.After(storeBudget):
	}
	l.ack(evt)
}

func inbound(data any) (Inbound, bool) {
	switch ev := data.(type) {
	case *slackevents.AppMentionEvent:
		return Inbound{Channel: ev.Channel, ChannelType: "channel", User: ev.User, Text: ev.Text, TS: ev.TimeStamp, ThreadTS: ev.ThreadTimeStamp, BotID: ev.BotID, Mention: true}, true
	case *slackevents.MessageEvent:
		m := Inbound{Channel: ev.Channel, ChannelType: ev.ChannelType, User: ev.User, Text: ev.Text, TS: ev.TimeStamp, ThreadTS: ev.ThreadTimeStamp, BotID: ev.BotID, SubType: ev.SubType}
		if ev.SubType == "message_deleted" {
			m.DeletedTS = ev.DeletedTimeStamp
		}
		return m, true
	}
	return Inbound{}, false
}
