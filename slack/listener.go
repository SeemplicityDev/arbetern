package slack

import (
	"context"
	"log"
	"os"
	"time"

	slacklib "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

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

// Listener holds one Socket Mode connection and hands mentions, messages and button clicks to its handlers.
type Listener struct {
	sm *socketmode.Client
	h  Handlers
}

// NewListener connects with the app-level token, to Slack's own API unless apiURL names another endpoint; set SOCKET_MODE_DEBUG=1 for wire logging.
func NewListener(appToken, botToken, apiURL string, h Handlers) *Listener {
	debug := os.Getenv("SOCKET_MODE_DEBUG") == "1"
	api := slacklib.New(botToken, slacklib.OptionAppLevelToken(appToken), slacklib.OptionDebug(debug), slacklib.OptionAPIURL(APIURL(apiURL)))
	return &Listener{sm: socketmode.New(api, socketmode.OptionDebug(debug)), h: h}
}

// Start runs until the connection is closed for good; it reconnects by itself.
func (l *Listener) Start() {
	safego.Go("slack: listener events", func() {
		for evt := range l.sm.Events {
			safego.Run("slack: event "+string(evt.Type), func() { l.dispatch(evt) })
		}
	})
	log.Printf("[slack] listener stopped: %v", l.sm.Run())
}

func (l *Listener) ack(evt socketmode.Event) {
	if evt.Request != nil {
		if err := l.sm.Ack(*evt.Request); err != nil {
			log.Printf("[slack] acknowledge %s: %v", evt.Type, err)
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
	case socketmode.EventTypeConnected:
		log.Printf("[slack] listener connected")
	case socketmode.EventTypeConnectionError:
		log.Printf("[slack] connection error, retrying")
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
			log.Printf("[slack] message %s in %s was not stored, leaving it for redelivery: %v", m.TS, m.Channel, err)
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
