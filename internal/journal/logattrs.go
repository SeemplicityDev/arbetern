package journal

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("journal")

func entryAttr(kind, target string) slog.Attr { return slog.String("entry", kind+"/"+target) }
