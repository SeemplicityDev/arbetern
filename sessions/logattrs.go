package sessions

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("sessions")

func stateNameAttr(name string) slog.Attr { return slog.String("state_name", name) }
