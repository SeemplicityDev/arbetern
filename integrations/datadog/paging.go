package datadog

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Targets a page can be sent to.
const (
	PageTargetTeamHandle = "team_handle"
	PageTargetTeamID     = "team_id"
	PageTargetUserID     = "user_id"
)

const (
	pagesPath   = "/api/v2/on-call/pages"
	maxPageTags = 20
)

// onCallHosts maps a Datadog site to the host that serves its On-Call paging API.
var onCallHosts = map[string]string{
	"datadoghq.com":     "navy.oncall.datadoghq.com",
	"us3.datadoghq.com": "teal.oncall.datadoghq.com",
	"us5.datadoghq.com": "coral.oncall.datadoghq.com",
	"datadoghq.eu":      "beige.oncall.datadoghq.eu",
	"ap1.datadoghq.com": "saffron.oncall.datadoghq.com",
	"ap2.datadoghq.com": "lava.oncall.datadoghq.com",
	"uk1.datadoghq.com": "scarlet.oncall.datadoghq.com",
}

// Page is a Datadog On-Call page to send.
type Page struct {
	TargetType  string
	Target      string
	Title       string
	Description string
	// Urgency is high or low; empty is high.
	Urgency string
	Tags    []string
}

func (p Page) normalize() (Page, error) {
	p.TargetType = strings.TrimSpace(p.TargetType)
	if p.TargetType == "" {
		p.TargetType = PageTargetTeamHandle
	}
	p.Title, p.Description = strings.TrimSpace(p.Title), strings.TrimSpace(p.Description)
	switch p.TargetType {
	case PageTargetTeamHandle:
		t, err := normalizeTeam(p.Target)
		if err != nil || uuidRe.MatchString(t) {
			return p, errors.New("target must be the team's handle, as in @oncall-<handle>; for a team id set target_type to team_id")
		}
		p.Target = t
	case PageTargetTeamID, PageTargetUserID:
		p.Target = strings.ToLower(strings.TrimSpace(p.Target))
		if !uuidRe.MatchString(p.Target) {
			return p, fmt.Errorf("target must be a UUID when target_type is %s", p.TargetType)
		}
	default:
		return p, fmt.Errorf("target_type must be %s, %s or %s", PageTargetTeamHandle, PageTargetTeamID, PageTargetUserID)
	}
	switch p.Urgency = strings.ToLower(strings.TrimSpace(p.Urgency)); p.Urgency {
	case "":
		p.Urgency = "high"
	case "high", "low":
	default:
		return p, errors.New("urgency must be high or low")
	}
	if p.Title == "" || strings.ContainsAny(p.Title, "\r\n") {
		return p, errors.New("title is required, on one line")
	}
	tags := make([]string, 0, len(p.Tags))
	for _, t := range p.Tags {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	if len(tags) > maxPageTags {
		return p, fmt.Errorf("a page takes at most %d tags", maxPageTags)
	}
	p.Tags = tags
	return p, nil
}

// CreatePage sends a page through Datadog On-Call and returns the page's id.
func (c *Client) CreatePage(ctx context.Context, p Page) (string, error) {
	p, err := p.normalize()
	if err != nil {
		return "", err
	}
	host, ok := onCallHosts[c.site]
	if !ok {
		return "", fmt.Errorf("the site %s has no Datadog On-Call paging", c.site)
	}
	attrs := map[string]any{
		"title":   p.Title,
		"urgency": p.Urgency,
		"target":  map[string]string{"type": p.TargetType, "identifier": p.Target},
		"tags":    p.Tags,
	}
	if p.Description != "" {
		attrs["description"] = p.Description
	}
	var resp struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	body := map[string]any{"data": map[string]any{"type": "pages", "attributes": attrs}}
	if err := c.send(ctx, "https://"+host+pagesPath, pagesPath, body, &resp, retryRefused); err != nil {
		if isForbidden(err) {
			return "", fmt.Errorf("the Datadog application key needs the On-Call Page permission (on_call_page): %w", err)
		}
		return "", err
	}
	if resp.Data.ID == "" {
		return "", errors.New("the page was accepted without a page id")
	}
	return resp.Data.ID, nil
}

// CreatePage sends a page through exactly one site: the named one, or the only one configured.
func (mc *MultiClient) CreatePage(ctx context.Context, site string, p Page) (string, error) {
	p, err := p.normalize()
	if err != nil {
		return "", err
	}
	cs := mc.clients(site)
	switch {
	case len(cs) == 0:
		return "", fmt.Errorf("no Datadog client configured for site %q", site)
	case len(cs) > 1:
		return "", errors.New("name the site (us or eu) the target belongs to: a page is sent to one site only")
	}
	c := cs[0]
	id, err := c.CreatePage(ctx, p)
	if err != nil {
		return "", fmt.Errorf("[%s] %w", c.SiteLabel(), err)
	}
	who := "team " + p.Target
	if p.TargetType == PageTargetUserID {
		who = "user " + p.Target
	}
	return fmt.Sprintf("Paged %s through Datadog On-Call (%s), urgency %s. Page id: %s.", who, c.SiteLabel(), p.Urgency, id), nil
}
