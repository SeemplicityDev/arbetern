package live

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("live")

func viewerClientAttr(name string) slog.Attr { return slog.String("viewer_client", name) }
