package grafana

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("grafana")

func signedInAsAttr(identity string) slog.Attr { return slog.String("signed_in_as", identity) }
