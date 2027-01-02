package sessions

import (
	"log/slog"
	"math"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("sessions")

func stateNameAttr(name string) slog.Attr { return slog.String("state_name", name) }

func toolsListedAttr(n int) slog.Attr { return slog.Int("tools_listed", n) }

func toolsOnRequestAttr(n int) slog.Attr { return slog.Int("tools_on_request", n) }

func fixedTokensAttr(n int64) slog.Attr { return slog.Int64("fixed_tokens", n) }

func modelCallsAttr(n int64) slog.Attr { return slog.Int64("model_calls", n) }

func cacheWriteTokensAttr(n int64) slog.Attr { return slog.Int64("cache_write_tokens", n) }

func cacheWriteHourTokensAttr(n int64) slog.Attr {
	if n == 0 {
		return slog.Attr{}
	}
	return slog.Int64("cache_write_hour_tokens", n)
}

func hourCacheAttr(asked bool) slog.Attr {
	if !asked {
		return slog.Attr{}
	}
	return slog.Bool("hour_cache", true)
}

func costAttr(usd float64) slog.Attr { return slog.Float64("cost_usd", math.Round(usd*1e6)/1e6) }

func unpricedCallsAttr(n int64) slog.Attr {
	if n == 0 {
		return slog.Attr{}
	}
	return slog.Int64("unpriced_calls", n)
}

func summariesAttr(n int64) slog.Attr { return slog.Int64("summaries", n) }

func refAttrs(s *Session) []slog.Attr {
	label, workflow, project := s.Ref[RefLabel], s.Ref[RefWorkflow], s.Ref[RefProject]
	switch {
	case workflow != "" && s.Kind == KindDashboard:
		return []slog.Attr{logs.DashboardAttr(label, workflow)}
	case workflow != "":
		return []slog.Attr{logs.WorkflowAttr(label, workflow)}
	case project != "":
		return []slog.Attr{logs.ProjectAttr(project), logs.TaskAttr(s.Ref[RefTask])}
	}
	return nil
}

func endedAttrs(s *Session) []slog.Attr {
	attrs := append([]slog.Attr{
		logs.SessionAttr(s.ID), logs.SessionKindAttr(string(s.Kind)), logs.ReasonAttr(s.Reason), logs.DetailAttr(s.Detail),
	}, refAttrs(s)...)
	if h := s.Harness; h != nil {
		attrs = append(attrs, logs.ModelAttr(h.Model), toolsListedAttr(len(h.Tools)), toolsOnRequestAttr(len(h.OnRequest)), hourCacheAttr(h.HourCache))
	}
	u := s.Usage
	return append(attrs,
		fixedTokensAttr(s.Fixed), modelCallsAttr(u.Requests),
		logs.ReadTokensAttr(u.Input+u.CacheWrite), cacheWriteTokensAttr(u.CacheWrite), cacheWriteHourTokensAttr(u.CacheWriteHour),
		logs.CachedTokensAttr(u.CacheRead), logs.OutputTokensAttr(u.Output),
		costAttr(u.CostUSD), unpricedCallsAttr(u.Unpriced), summariesAttr(s.Summaries),
	)
}
