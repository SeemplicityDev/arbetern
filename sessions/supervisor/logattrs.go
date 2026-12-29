package supervisor

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var (
	logger           = logs.For("supervisor")
	containersLogger = logs.For("containers")
)

func lineAttr(line string) slog.Attr { return slog.String("line", line) }

func stepsAttr(n int) slog.Attr { return slog.Int("steps", n) }

func permissionAttr(id string) slog.Attr { return slog.String("permission", id) }
