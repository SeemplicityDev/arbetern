package llm

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("llm")

func releaseAttr(id string) slog.Attr { return slog.String("release", id) }

func previousReleaseAttr(id string) slog.Attr { return slog.String("previous_release", id) }
