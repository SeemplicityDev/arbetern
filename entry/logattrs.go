package entry

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("entry")

func markAttr(name string) slog.Attr { return slog.String("mark", name) }

func actionAttr(id string) slog.Attr { return slog.String("action", id) }
