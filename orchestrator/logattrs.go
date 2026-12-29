package orchestrator

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var (
	logger        = logs.For("orchestrator")
	contextLogger = logs.For("user-context")
)

func signedInAttr(yes bool) slog.Attr { return slog.Bool("signed_in", yes) }

func withCredentialAttr(hosts int) slog.Attr { return slog.Int("with_credential", hosts) }
