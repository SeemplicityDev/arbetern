package slack

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	slacklib "github.com/slack-go/slack"

	"github.com/justmike1/arbetern/access"
)

const (
	groupMembersTTL = 2 * time.Minute
	groupListTTL    = 5 * time.Minute
)

type groupMembers struct {
	ids     []string
	fetched time.Time
}

// Group is one Slack user group of the workspace.
type Group struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Handle  string `json:"handle,omitempty"`
	Members int    `json:"members"`
}

// Directory answers the access engine's identity and membership questions from Slack.
type Directory struct {
	c      *Client
	teamID string

	mu       sync.Mutex
	groups   map[string]groupMembers
	listed   []Group
	listedAt time.Time
}

// NewDirectory returns a directory over the workspace the bot is installed in; teamID marks people of other workspaces as strangers.
func NewDirectory(c *Client, teamID string) *Directory {
	return &Directory{c: c, teamID: teamID, groups: map[string]groupMembers{}}
}

func (d *Directory) identity(u *slacklib.User) access.Identity {
	return access.Identity{
		ID: u.ID, Email: strings.ToLower(strings.TrimSpace(u.Profile.Email)), Name: DisplayName(u), Title: u.Profile.Title, Timezone: u.TZ,
		Bot: u.IsBot || u.IsAppUser, Guest: u.IsRestricted || u.IsUltraRestricted,
		Stranger: u.IsStranger || (d.teamID != "" && u.TeamID != "" && u.TeamID != d.teamID), Deleted: u.Deleted,
	}
}

func (d *Directory) User(ctx context.Context, slackID string) (access.Identity, error) {
	u, err := d.c.api.GetUserInfoContext(ctx, slackID)
	if err != nil {
		return access.Identity{}, fmt.Errorf("slack user %s: %w", slackID, err)
	}
	return d.identity(u), nil
}

func (d *Directory) UserByEmail(ctx context.Context, email string) (access.Identity, error) {
	u, err := d.c.api.GetUserByEmailContext(ctx, email)
	if err != nil {
		return access.Identity{}, fmt.Errorf("slack user by email: %w", err)
	}
	return d.identity(u), nil
}

func (d *Directory) InGroup(ctx context.Context, slackID, groupID string) (bool, error) {
	d.mu.Lock()
	cached, ok := d.groups[groupID]
	d.mu.Unlock()
	if !ok || time.Since(cached.fetched) > groupMembersTTL {
		ids, err := d.c.api.GetUserGroupMembersContext(ctx, groupID)
		if err != nil {
			return false, fmt.Errorf("slack user group %s: %w", groupID, err)
		}
		cached = groupMembers{ids: ids, fetched: time.Now()}
		d.mu.Lock()
		d.groups[groupID] = cached
		d.mu.Unlock()
	}
	return slices.Contains(cached.ids, slackID), nil
}

func (d *Directory) InChannel(ctx context.Context, slackID, channelID string) (bool, error) {
	return d.c.IsChannelMember(ctx, channelID, slackID)
}

// Groups lists the workspace's enabled user groups by name.
func (d *Directory) Groups(ctx context.Context) ([]Group, error) {
	d.mu.Lock()
	listed, at := d.listed, d.listedAt
	d.mu.Unlock()
	if time.Since(at) < groupListTTL {
		return slices.Clone(listed), nil
	}
	list, err := d.c.api.GetUserGroupsContext(ctx, slacklib.GetUserGroupsOptionIncludeCount(true))
	if err != nil {
		return nil, fmt.Errorf("slack user groups: %w", err)
	}
	out := make([]Group, 0, len(list))
	for _, g := range list {
		out = append(out, Group{ID: g.ID, Name: g.Name, Handle: g.Handle, Members: g.UserCount})
	}
	slices.SortFunc(out, func(a, b Group) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	d.mu.Lock()
	d.listed, d.listedAt = out, time.Now()
	d.mu.Unlock()
	return slices.Clone(out), nil
}
