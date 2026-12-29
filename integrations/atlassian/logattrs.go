package atlassian

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("atlassian")

func apiBaseAttr(url string) slog.Attr { return slog.String("api_base", url) }

func cloudIDAttr(id string) slog.Attr { return slog.String("cloud_id", id) }

func availableSiteAttr(url string) slog.Attr { return slog.String("available_site", url) }
