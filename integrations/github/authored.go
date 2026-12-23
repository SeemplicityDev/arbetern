package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	gh "github.com/google/go-github/v93/github"

	"github.com/justmike1/arbetern/internal/httpx"
)

// AuthoredPR is a pull request arbetern opened, with how it ended and its size.
type AuthoredPR struct {
	AutomatedPR
	ID        string    `json:"-"` // stays the same when the repository is renamed or moved
	MergedAt  time.Time `json:"merged_at,omitzero"`
	ClosedAt  time.Time `json:"closed_at,omitzero"` // set on a merged one too
	Additions int       `json:"additions"`
	Deletions int       `json:"deletions"`
}

const (
	// searchPause keeps a long listing within the 30 searches a minute GitHub allows everything arbetern does together.
	searchPause = 2500 * time.Millisecond
	// maxNodeIDs is how many nodes one GraphQL query looks up.
	maxNodeIDs = 100
)

// ListAuthoredPullRequests returns the pull requests arbetern opened that changed at or after since, oldest first; a zero since means all.
func (c *Client) ListAuthoredPullRequests(ctx context.Context, since time.Time) ([]AuthoredPR, error) {
	login, err := c.GetAuthenticatedUser(ctx)
	if err != nil {
		return nil, err
	}
	q := "type:pr author:" + login
	if !since.IsZero() {
		q += " updated:>=" + since.UTC().Format(time.RFC3339)
	}
	opts := &gh.SearchOptions{Sort: "created", Order: "asc", ListOptions: gh.ListOptions{PerPage: 100}}
	var out []AuthoredPR
	seen := map[string]bool{}
	var from time.Time
	// GitHub serves the first 1,000 results of a search only, so each page is a search from where the last one ended.
	for {
		page := q
		if !from.IsZero() {
			page += " created:>=" + from.UTC().Format(time.RFC3339)
		}
		results, resp, err := c.api.Search.Issues(ctx, page, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to search pull requests: %w", err)
		}
		if results.GetIncompleteResults() {
			return nil, errors.New("GitHub ended the search for pull requests before it was complete")
		}
		for _, issue := range results.Issues {
			id := issue.GetNodeID()
			// Whoever owns a plain token may open pull requests by hand too; only the marker tells arbetern's apart.
			if seen[id] || !c.IsApp() && !IsAutomatedPRBody(issue.GetBody()) {
				continue
			}
			seen[id] = true
			if pr, ok := automatedPR(issue); ok {
				out = append(out, AuthoredPR{
					AutomatedPR: pr,
					ID:          id,
					MergedAt:    issue.GetPullRequestLinks().GetMergedAt().Time,
					ClosedAt:    issue.GetClosedAt().Time,
				})
			}
		}
		if resp.NextPage == 0 {
			break
		}
		if from, err = nextCreated(results.Issues, from); err != nil {
			return nil, err
		}
		if err := httpx.SleepCtx(ctx, searchPause); err != nil {
			return nil, err
		}
	}
	if err := c.readSizes(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func nextCreated(page []*gh.Issue, from time.Time) (time.Time, error) {
	next := from
	for _, issue := range page {
		at := issue.GetCreatedAt().Time
		if at.Before(next) {
			return from, errors.New("GitHub did not sort the pull requests by when they were opened")
		}
		next = at
	}
	if !next.After(from) {
		return from, fmt.Errorf("GitHub lists more pull requests opened at %s than one page holds", from.UTC().Format(time.RFC3339))
	}
	return next, nil
}

func (c *Client) readSizes(ctx context.Context, prs []AuthoredPR) error {
	const query = `query($ids:[ID!]!){nodes(ids:$ids){... on PullRequest{id additions deletions}}}`
	byID := make(map[string]*AuthoredPR, len(prs))
	ids := make([]string, len(prs))
	for i := range prs {
		ids[i] = prs[i].ID
		byID[prs[i].ID] = &prs[i]
	}
	for chunk := range slices.Chunk(ids, maxNodeIDs) {
		var resp struct {
			Data struct {
				Nodes []struct {
					ID        string `json:"id"`
					Additions int    `json:"additions"`
					Deletions int    `json:"deletions"`
				} `json:"nodes"`
			} `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := c.graphql(ctx, query, map[string]any{"ids": chunk}, &resp); err != nil {
			return fmt.Errorf("failed to read the size of pull requests: %w", err)
		}
		// One that is gone by now comes back as null with an error of its own, next to the others.
		if len(resp.Data.Nodes) == 0 && len(resp.Errors) > 0 {
			return &refusal{"failed to read the size of pull requests", resp.Errors[0].Message}
		}
		for _, n := range resp.Data.Nodes {
			if pr := byID[n.ID]; pr != nil {
				pr.Additions, pr.Deletions = n.Additions, n.Deletions
			}
		}
	}
	return nil
}
