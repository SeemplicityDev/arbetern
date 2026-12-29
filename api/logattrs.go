package api

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var (
	logger        = logs.For("api")
	accessLogger  = logs.For("access")
	contextLogger = logs.For("user-context")
	catalogLogger = logs.For("catalog")
)

func roleAttr(role string) slog.Attr { return slog.String("role", role) }

func emailAttr(redacted string) slog.Attr { return slog.String("email", redacted) }
