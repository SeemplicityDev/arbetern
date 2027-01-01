package planner

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("planner")

func yieldedAttr(times int) slog.Attr { return slog.Int("yielded", times) }
