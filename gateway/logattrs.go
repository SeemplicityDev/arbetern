package gateway

import "log/slog"

func supervisorAttr(name string) slog.Attr { return slog.String("supervisor", name) }

func engineAttr(name string) slog.Attr { return slog.String("engine", name) }
