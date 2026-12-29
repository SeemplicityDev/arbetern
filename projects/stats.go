package projects

import (
	"time"

	"github.com/justmike1/arbetern/internal/stats"
)

func computeStats(l *Ledger, p *Project, now time.Time) Stats {
	t := l.Totals
	s := Stats{
		Sessions:             t.Sessions,
		FailedSessions:       t.FailedSessions,
		NoFix:                t.NoFix,
		PRsOpened:            t.PRsOpened,
		PRsMerged:            t.PRsMerged,
		PRsClosed:            t.PRsClosed,
		MergeRate:            stats.Ratio(t.PRsMerged, t.PRsMerged+t.PRsClosed),
		MedianMergeHours:     stats.Median(t.MergeHours),
		MedianSessionMinutes: stats.Median(t.SessionMinutes),
		LinesChanged:         t.LinesChanged,
		ErrorGroups:          len(l.Tracks),
		Resolved:             t.Resolved,
		Recurred:             t.Recurred,
		ResolutionRate:       stats.Ratio(t.Resolved, t.Resolved+t.Recurred),
		Backlog:              len(l.backlog(p.signalKey(), p.Limits.effective(), now, 0)),
		Rounds:               t.Rounds,
		UpdatedAt:            stamp(now),
	}
	open, active, rounds := l.counts()
	s.PRsOpen, s.ActiveSessions = open, active+rounds
	for i := range l.Tasks {
		task := &l.Tasks[i]
		if task.Status != StatusPROpen {
			continue
		}
		for _, c := range task.openPulls() {
			if c.Review == nil {
				continue
			}
			switch c.Review.Phase {
			case PhaseDone:
				s.PRsDone++
			case PhaseWaiting:
				s.Waiting = append(s.Waiting, waitingPR(p, c))
			}
		}
	}
	s.PRsWaiting = len(s.Waiting)
	s.Daily = make([]Day, 0, statsDays)
	today := now.UTC()
	for i := statsDays - 1; i >= 0; i-- {
		date := today.AddDate(0, 0, -i).Format(time.DateOnly)
		d := Day{Date: date}
		if stored := l.Daily[date]; stored != nil {
			d = *stored
			d.Date = date
		}
		s.Daily = append(s.Daily, d)
	}
	return s
}

func waitingPR(p *Project, c *Change) WaitingPR {
	w := WaitingPR{Number: c.PR.Number, URL: c.PR.URL, Title: c.PR.Title, Question: c.Review.Waiting}
	if repo := p.repoFor(c); repo.Name != "" {
		w.Repo = repo.String()
	}
	return w
}
