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

const groupMembersTTL = 2 * time.Minute

type groupMembers struct {
	ids     []string
	fetched time.Time
}

// Directory answers the access engine's identity and membership questions from Slack.
type Directory struct {
	c      *Client
	teamID string

	mu     sync.Mutex
	groups map[string]groupMembers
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
