package databricks

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("databricks")

func allowedHostsAttr(urls []string) slog.Attr { return slog.Any("allowed_hosts", urls) }
