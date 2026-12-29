package access

import (
	"log/slog"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
)

var (
	logger      = logs.For("access")
	auditLogger = logs.For("audit")
)

func deviceAttr(id string) slog.Attr { return slog.String("device", id) }

func keyAttr(id string) slog.Attr { return slog.String("key_id", id) }

func policyVersionAttr(n int) slog.Attr { return slog.Int("policy_version", n) }

func memberOfAttr(id string) slog.Attr { return slog.String("member_of", id) }

func givenIntervalAttr(d time.Duration) slog.Attr { return slog.Duration("given_interval", d) }
