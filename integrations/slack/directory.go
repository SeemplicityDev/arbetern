package slack

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	slacklib "github.com/slack-go/slack"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

const (
	groupMembersTTL  = 2 * time.Minute
	groupListRefresh = 5 * time.Minute
	groupListMaxAge  = 15 * time.Minute
	maxCachedGroups  = 1024
	groupFetchBudget = 30 * time.Second
)

// Group is one Slack user group of the workspace.
type Group struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Handle  string `json:"handle,omitempty"`
	Members int    `json:"members"`
}

// Directory answers the access engine's identity and membership questions from Slack.
type Directory struct {
	c       *Client
	teamID  string
	members *ttlcache.Keyed[string, []string]
	groups  *ttlcache.Cache[[]Group]
}

// NewDirectory returns a directory over the workspace the bot is installed in; teamID marks people of other workspaces as strangers.
func NewDirectory(c *Client, teamID string) *Directory {
	d := &Directory{c: c, teamID: teamID}
	d.members = ttlcache.NewKeyed(groupMembersTTL, maxCachedGroups, ttlcache.Detached(groupFetchBudget, d.fetchMembers))
	d.groups = ttlcache.New(groupListMaxAge, d.fetchGroups, ttlcache.RefreshAfter(groupListRefresh))
	return d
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
	ids, err := d.members.Get(ctx, groupID)
	if err != nil {
		return false, err
	}
	return slices.Contains(ids, slackID), nil
}

func (d *Directory) fetchMembers(ctx context.Context, groupID string) ([]string, error) {
	ids, err := d.c.api.GetUserGroupMembersContext(ctx, groupID)
	if err != nil {
		return nil, fmt.Errorf("slack user group %s: %w", groupID, err)
	}
	return ids, nil
}

func (d *Directory) InChannel(ctx context.Context, slackID, channelID string) (bool, error) {
	return d.c.IsChannelMember(ctx, channelID, slackID)
}

// Groups lists the workspace's enabled user groups by name.
func (d *Directory) Groups(ctx context.Context) ([]Group, error) {
	list, err := d.groups.Get(ctx)
	if err != nil {
		return nil, err
	}
	return slices.Clone(list), nil
}

func (d *Directory) fetchGroups(ctx context.Context) ([]Group, error) {
	list, err := d.c.api.GetUserGroupsContext(ctx, slacklib.GetUserGroupsOptionIncludeCount(true))
	if err != nil {
		return nil, fmt.Errorf("slack user groups: %w", err)
	}
	out := make([]Group, 0, len(list))
	for _, g := range list {
		out = append(out, Group{ID: g.ID, Name: g.Name, Handle: g.Handle, Members: g.UserCount})
	}
	slices.SortFunc(out, func(a, b Group) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}
