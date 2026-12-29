package live

import (
	"context"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/inbox"
	"github.com/justmike1/arbetern/internal/logs"
)

// ServeInbox streams a person's notices after a cursor until the request ends or Lifetime passes; a negative cursor means only new ones.
func ServeInbox(ctx context.Context, st *Stream, box *inbox.Store, person string, after int64, cfg Config) error {
	cfg = cfg.withDefaults()
	lifetime := time.NewTimer(cfg.Lifetime)
	defer lifetime.Stop()
	ping := time.NewTicker(cfg.Ping)
	defer ping.Stop()
	check := time.NewTicker(cfg.inbox)
	defer check.Stop()

	changed := box.Changed(person)
	notices, latest, err := box.After(ctx, person, after)
	if err != nil {
		return err
	}
	if err := st.Send(Frame{Event: eventReady, Data: map[string]int64{"latest": latest}}); err != nil {
		return err
	}
	// A cursor ahead of the inbox belongs to an inbox that has since been reset.
	cursor := after
	if after < 0 || after > latest {
		cursor = latest
	}
	failures := 0
	for {
		for _, n := range notices {
			if err := st.Send(Frame{Event: eventNotice, ID: strconv.FormatInt(n.Seq, 10), Data: n}); err != nil {
				return err
			}
			cursor = n.Seq
		}
		select {
		case <-ctx.Done():
			return nil
		case <-cfg.Stop:
			return st.Send(Bye(ByeRestart))
		case <-lifetime.C:
			return st.Send(Bye(ByeLifetime))
		case <-ping.C:
			if err := st.Ping(); err != nil {
				return err
			}
			notices = nil
			continue
		case <-changed:
		case <-check.C:
		}
		changed = box.Changed(person)
		if notices, _, err = box.After(ctx, person, cursor); err != nil {
			if failures++; failures == 1 || failures%30 == 0 {
				logger.Warn("an inbox could not be read", logs.UserAttr(person), logs.ErrAttr(err), logs.FailuresAttr(failures))
			}
			continue
		}
		failures = 0
	}
}
