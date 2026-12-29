package workflows

import (
	"log/slog"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("workflows")

func patternAttr(name string) slog.Attr { return slog.String("pattern", name) }

func cronAttr(expr string) slog.Attr { return slog.String("cron", expr) }

func valueAttr(given string) slog.Attr { return slog.String("value", given) }

func runsKeptAttr(n int) slog.Attr { return slog.Int("runs_kept", n) }

func movedToAttr(key string) slog.Attr { return slog.String("moved_to", key) }

func nextRunAttr(at time.Time) slog.Attr { return slog.Time("next_run", at) }

func leftForRecoveryAttr(yes bool) slog.Attr { return slog.Bool("left_for_recovery", yes) }
