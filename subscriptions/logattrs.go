package subscriptions

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("subscriptions")

func podAttr(name string) slog.Attr { return slog.String("pod", name) }

func windowAttr(id string) slog.Attr { return slog.String("window", id) }
