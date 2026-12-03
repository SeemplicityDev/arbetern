package github

import (
	"context"
	"fmt"
	"strings"

	gh "github.com/google/go-github/v93/github"
)

const maxLabelPages = 10

// RepoLabels returns the names of a repository's labels.
func (c *Client) RepoLabels(ctx context.Context, owner, repo string) ([]string, error) {
	var names []string
	opts := &gh.ListOptions{PerPage: 100}
	for range maxLabelPages {
		labels, resp, err := c.api.Issues.ListLabels(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list the labels of %s/%s: %w", owner, repo, err)
		}
		for _, l := range labels {
			names = append(names, l.GetName())
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return names, nil
}

// MatchLabels spells each wanted label as have does, ignoring case, blanks and repeats, and returns the ones have lacks.
func MatchLabels(have, want []string) (found, missing []string) {
	byKey := make(map[string]string, len(have))
	for _, name := range have {
		byKey[strings.ToLower(name)] = name
	}
	seen := map[string]bool{}
	for _, w := range want {
		w = strings.TrimSpace(w)
		key := strings.ToLower(w)
		if w == "" || seen[key] {
			continue
		}
		seen[key] = true
		if name, ok := byKey[key]; ok {
			found = append(found, name)
		} else {
			missing = append(missing, w)
		}
	}
	return found, missing
}

// AddLabels adds labels to a pull request or issue, keeping the ones it has.
func (c *Client) AddLabels(ctx context.Context, owner, repo string, number int, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	if _, _, err := c.api.Issues.AddLabelsToIssue(ctx, owner, repo, number, labels); err != nil {
		return fmt.Errorf("failed to add labels to %s/%s#%d: %w", owner, repo, number, err)
	}
	return nil
}
