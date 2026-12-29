package slack

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("slack")

func eventAttr(kind string) slog.Attr { return slog.String("event", kind) }

func commandAttr(name string) slog.Attr { return slog.String("command", name) }
