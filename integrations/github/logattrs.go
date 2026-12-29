package github

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("github")

func apiAttr(name string) slog.Attr { return slog.String("api", name) }

func responseBodyAttr(body string) slog.Attr { return slog.String("response_body", body) }
