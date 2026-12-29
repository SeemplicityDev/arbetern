package chorus

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("chorus")

func cursorAttr(key string) slog.Attr { return slog.String("cursor", key) }

func keysAttr(names []string) slog.Attr { return slog.Any("keys", names) }

func jsonKeyAttr(name string) slog.Attr { return slog.String("json_key", name) }

func frameworkAttr(name string) slog.Attr { return slog.String("framework", name) }

func opportunityAttr(id string) slog.Attr { return slog.String("opportunity", id) }
