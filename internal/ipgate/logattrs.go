package ipgate

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("ipgate")

func cidrAttr(given string) slog.Attr { return slog.String("cidr", given) }

func clientAttr(addr string) slog.Attr { return slog.String("client", addr) }
