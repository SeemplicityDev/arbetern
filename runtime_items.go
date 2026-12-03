package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/integrations/freshworks"
	"github.com/justmike1/arbetern/workflows"
)

const (
	maxJiraItems  = 50
	maxDeskPages  = 3
	deskPageSize  = 30
	deskDateRound = 24 * time.Hour
)

// itemSource reads workflow items with the deployment's own Jira and Freshdesk credentials.
type itemSource struct {
	jira *atlassian.Client
	desk *freshworks.DeskClient
}

func (s itemSource) Items(ctx context.Context, source, query string, since time.Time) ([]workflows.Item, error) {
	switch source {
	case workflows.ItemsJira:
		if s.jira == nil || !s.jira.Ready() {
			return nil, errors.New("this deployment has no Jira connection")
		}
		found, err := s.jira.SearchIssuesJQL(query, maxJiraItems)
		if err != nil {
			return nil, err
		}
		out := make([]workflows.Item, 0, len(found))
		for _, is := range found {
			out = append(out, workflows.Item{ID: is.Key, Created: is.CreatedAt()})
		}
		return out, nil
	case workflows.ItemsFreshdesk:
		if !s.desk.Ready() {
			return nil, errors.New("this deployment has no Freshdesk connection")
		}
		q := query
		if !since.IsZero() {
			// The search takes whole days, so it reaches back a day further and the workflow drops what is older than since.
			q = fmt.Sprintf("(%s) AND created_at:>'%s'", query, since.UTC().Add(-deskDateRound).Format(time.DateOnly))
		}
		var out []workflows.Item
		for page := 1; page <= maxDeskPages; page++ {
			tickets, total, err := s.desk.SearchTickets(ctx, q, freshworks.TicketSearchOpts{Page: page})
			if err != nil {
				return nil, err
			}
			for _, t := range tickets {
				created, _ := time.Parse(time.RFC3339, t.CreatedAt)
				out = append(out, workflows.Item{ID: strconv.FormatInt(t.ID, 10), Created: created})
			}
			if len(tickets) == 0 || page*deskPageSize >= total {
				break
			}
		}
		slices.SortStableFunc(out, func(a, b workflows.Item) int { return a.Created.Compare(b.Created) })
		return out, nil
	}
	return nil, fmt.Errorf("unknown item source %q", source)
}
