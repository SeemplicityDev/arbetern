package api

import (
	"context"
	"net/http"
	"time"

	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

const (
	changelogOwner = "justmike1"
	changelogRepo  = "arbetern"

	changelogRefresh = 5 * time.Minute
	pullsRefresh     = time.Minute
	ticketsRefresh   = time.Minute
	activityMaxAge   = 15 * time.Minute
	warmTimeout      = 30 * time.Second
)

// activity holds the shared copies of what GitHub and Jira say arbetern works on.
type activity struct {
	changelog *ttlcache.Cache[[]github.CommitSummary]
	pulls     *ttlcache.Cache[[]github.AutomatedPR]
	tickets   *ttlcache.Cache[[]atlassian.OwnIssue]
}

func (a *API) newActivity() activity {
	return activity{
		changelog: ttlcache.New(activityMaxAge, func(ctx context.Context) ([]github.CommitSummary, error) {
			commits, err := a.o.GitHub.ListCommits(ctx, changelogOwner, changelogRepo, "", "", "", time.Time{}, time.Time{}, 20)
			if err != nil {
				return nil, err
			}
			for i := range commits {
				if len(commits[i].SHA) > 7 {
					commits[i].SHA = commits[i].SHA[:7]
				}
			}
			return commits, nil
		}, ttlcache.RefreshAfter(changelogRefresh)),
		// Open pull requests arbetern authored, found by the body marker.
		pulls: ttlcache.New(activityMaxAge, func(ctx context.Context) ([]github.AutomatedPR, error) {
			prs, err := a.o.GitHub.ListOpenAutomatedPullRequests(ctx)
			if err != nil {
				return nil, err
			}
			for i := range prs {
				if o := prs[i].Origin; o != nil {
					o.Name = a.originName(prs[i])
				}
			}
			return prs, nil
		}, ttlcache.RefreshAfter(pullsRefresh)),
		// Unresolved Jira issues assigned to or reported by the integration's own account.
		tickets: ttlcache.New(activityMaxAge, func(context.Context) ([]atlassian.OwnIssue, error) {
			return a.o.Jira.OwnIssues(200)
		}, ttlcache.RefreshAfter(ticketsRefresh)),
	}
}

func (a *API) registerActivity(mux httpx.Router) {
	mux.HandleFunc("/api/changes", a.handleChanges)
	mux.HandleFunc("/api/pulls", a.handlePulls)
	mux.HandleFunc("/api/tickets", a.handleTickets)
}

func (a *API) handleChanges(w http.ResponseWriter, r *http.Request) {
	if a.o.GitHub == nil {
		http.Error(w, "GitHub integration not configured", http.StatusServiceUnavailable)
		return
	}
	commits, err := a.activity.changelog.Get(r.Context())
	if err != nil {
		logger.Warn("changelog not read", logs.ErrAttr(err))
		http.Error(w, "failed to fetch commits", http.StatusInternalServerError)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, commits)
}

func (a *API) handlePulls(w http.ResponseWriter, r *http.Request) {
	if a.o.GitHub == nil {
		http.Error(w, "GitHub integration not configured", http.StatusServiceUnavailable)
		return
	}
	prs, err := a.activity.pulls.Get(r.Context())
	if err != nil {
		logger.Warn("pull requests not read", logs.ErrAttr(err))
		http.Error(w, "failed to fetch pull requests", http.StatusInternalServerError)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, prs)
}

func (a *API) jiraReady() bool { return a.o.Jira != nil && a.o.Jira.Ready() }

func (a *API) handleTickets(w http.ResponseWriter, r *http.Request) {
	if !a.jiraReady() {
		http.Error(w, "Jira integration not configured", http.StatusServiceUnavailable)
		return
	}
	issues, err := a.activity.tickets.Get(r.Context())
	if err != nil {
		http.Error(w, "failed to fetch tickets", http.StatusInternalServerError)
		return
	}
	if issues == nil {
		issues = []atlassian.OwnIssue{}
	}
	httpx.WriteJSON(w, http.StatusOK, issues)
}

// originName is the current name of what a pull request came from, or the one its description recorded.
func (a *API) originName(pr github.AutomatedPR) string {
	if pr.Origin.ID != "" {
		if name, ok := a.currentName(pr); ok {
			return name
		}
	}
	return pr.Origin.Name
}

func (a *API) currentName(pr github.AutomatedPR) (string, bool) {
	switch pr.Origin.Kind {
	case github.OriginUser:
		if pr.Origin.Name != "" {
			return "", false
		}
		name := a.o.UserName(pr.Origin.ID)
		return name, name != ""
	case github.OriginWorkflow:
		return a.o.Workflows.Name(pr.Label, pr.Origin.ID)
	case github.OriginDashboard:
		d, ok := a.o.Dashboards.Get(pr.Label, pr.Origin.ID)
		if !ok {
			return "", false
		}
		return d.Name, true
	case github.OriginProject:
		if a.o.Projects == nil {
			return "", false
		}
		return a.o.Projects.Name(pr.Origin.ID)
	}
	return "", false
}

// Warm fills the copies that are slow to make before anyone opens the page that shows them.
func (a *API) Warm() {
	if a.jiraReady() {
		warm("tickets", func(ctx context.Context) error { _, err := a.activity.tickets.Get(ctx); return err })
	}
	if a.o.GitHub != nil {
		warm("changelog", func(ctx context.Context) error { _, err := a.activity.changelog.Get(ctx); return err })
		warm("pull requests", func(ctx context.Context) error { _, err := a.activity.pulls.Get(ctx); return err })
	}
	warm("slack groups", func(ctx context.Context) error { _, err := a.directory.Groups(ctx); return err })
	safego.Go("warm: usage summary", func() { _ = a.o.Billing.Summarize(30) })
	safego.Go("warm: performance summary", func() { _ = a.o.Metrics.Summarize(30) })
}

func warm(what string, fetch func(ctx context.Context) error) {
	safego.Go("warm: "+what, func() {
		ctx, cancel := context.WithTimeout(context.Background(), warmTimeout)
		defer cancel()
		if err := fetch(ctx); err != nil {
			logger.Warn("warm-up failed", logs.NameAttr(what), logs.ErrAttr(err))
		}
	})
}
