package dashboards

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("dashboards")

func instancesAttr(n int) slog.Attr { return slog.Int("instances", n) }

func lastSyncAttr(at string) slog.Attr { return slog.String("last_sync", at) }

func templateAttr(id string) slog.Attr { return slog.String("template", id) }
