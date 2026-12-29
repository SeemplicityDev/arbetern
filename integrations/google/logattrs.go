package google

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("google")

func gcpProjectAttr(id string) slog.Attr { return slog.String("gcp_project", id) }

func tabAttr(name string) slog.Attr { return slog.String("tab", name) }
