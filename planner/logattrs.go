package planner

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("planner")

func readTokensAttr(n int) slog.Attr { return slog.Int("read_tokens", n) }

func cachedTokensAttr(n int) slog.Attr { return slog.Int("cached_tokens", n) }

func outputTokensAttr(n int) slog.Attr { return slog.Int("output_tokens", n) }

func yieldedAttr(times int) slog.Attr { return slog.Int("yielded", times) }
