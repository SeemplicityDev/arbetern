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
	for _, task := range l.Tasks {
		if task.Status != StatusPROpen || task.Review == nil {
			continue
		}
		switch task.Review.Phase {
		case PhaseDone:
			s.PRsDone++
		case PhaseWaiting:
			if task.PR != nil {
				s.Waiting = append(s.Waiting, waitingPR(p, &task))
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

func waitingPR(p *Project, t *Task) WaitingPR {
	w := WaitingPR{Number: t.PR.Number, URL: t.PR.URL, Title: t.PR.Title, Question: t.Review.Waiting}
	if repo := p.repoFor(t); repo.Name != "" {
		w.Repo = repo.String()
	}
	return w
}
