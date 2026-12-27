package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	slacklib "github.com/slack-go/slack"

	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/integrations/freshworks"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/workflows"
)

const (
	maxJiraItems  = 50
	maxDeskPages  = 3
	deskPageSize  = 30
	deskDateRound = 24 * time.Hour
	maxSlackItems = 1000
)

// NewItems is where workflows read their items from; jira and desk may be nil.
func NewItems(jira *atlassian.Client, desk *freshworks.Client, slackClient *slack.Client) workflows.ItemSource {
	items := itemSource{jira: jira, slack: &slackItems{client: slackClient}}
	if desk != nil {
		items.desk = desk.Desk
	}
	return items
}

// itemSource reads workflow items with the deployment's own Jira, Freshdesk and Slack credentials.
type itemSource struct {
	jira  *atlassian.Client
	desk  *freshworks.DeskClient
	slack *slackItems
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
			out = append(out, workflows.Item{ID: is.Key, Created: is.CreatedAt(), Text: is.Summary})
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
				out = append(out, workflows.Item{ID: strconv.FormatInt(t.ID, 10), Created: created, Text: t.Subject})
			}
			if len(tickets) == 0 || page*deskPageSize >= total {
				break
			}
		}
		slices.SortStableFunc(out, func(a, b workflows.Item) int { return a.Created.Compare(b.Created) })
		return out, nil
	case workflows.ItemsSlack:
		if s.slack == nil {
			return nil, errors.New("this deployment has no Slack connection")
		}
		return s.slack.items(ctx, query, since)
	}
	return nil, fmt.Errorf("unknown item source %q", source)
}

type slackItems struct {
	client *slack.Client

	mu      sync.Mutex
	teamURL string
}

func (s *slackItems) workspace() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.teamURL == "" {
		u, err := s.client.GetTeamURL()
		if err != nil {
			return "", err
		}
		s.teamURL = u
	}
	return s.teamURL, nil
}

func (s *slackItems) items(ctx context.Context, query string, since time.Time) ([]workflows.Item, error) {
	q, err := workflows.ParseSlackQuery(query)
	if err != nil {
		return nil, err
	}
	workspace, err := s.workspace()
	if err != nil {
		return nil, err
	}
	oldest := ""
	if !since.IsZero() {
		oldest = strconv.FormatInt(since.Unix(), 10) + ".000000"
	}
	msgs, err := s.client.ChannelMessages(ctx, q.Channel, oldest, maxSlackItems)
	if err != nil {
		return nil, err
	}
	out := make([]workflows.Item, 0, len(msgs))
	for _, m := range msgs {
		if channelEvent(m) || (len(q.From) > 0 && !slices.Contains(q.From, m.User) && !slices.Contains(q.From, m.BotID)) {
			continue
		}
		out = append(out, workflows.Item{ID: slack.MessageURL(workspace, q.Channel, m.Timestamp), Created: slack.MessageTime(m.Timestamp), Text: slack.MessageText(m)})
	}
	slices.SortStableFunc(out, func(a, b workflows.Item) int { return a.Created.Compare(b.Created) })
	return out, nil
}

func channelEvent(m slacklib.Message) bool {
	return strings.HasPrefix(m.SubType, "channel_") || strings.HasPrefix(m.SubType, "group_")
}
