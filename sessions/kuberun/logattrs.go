package kuberun

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("kuberun")

func jobAttr(name string) slog.Attr { return slog.String("job", name) }
