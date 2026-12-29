package catalog

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("catalog")

func indexedAttr(n int) slog.Attr { return slog.Int("indexed", n) }

func removedAttr(n int) slog.Attr { return slog.Int("removed", n) }
