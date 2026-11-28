package sessions

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/store"
)

const (
	// maxOwnedBranches bounds one conversation's record; past it, its oldest branches stop counting as its own.
	maxOwnedBranches = 200
	// A write loses a round only to another writer's successful one, so this many writers at once all land.
	recordAttempts = 8
)

type ownedBranch struct {
	Repo   string    `json:"repo"`
	Branch string    `json:"branch"`
	At     time.Time `json:"at"`
}

type ownedBranches struct {
	Conversation string        `json:"conversation"`
	Branches     []ownedBranch `json:"branches"`
}

func (d *ownedBranches) has(repo, branch string) bool {
	return slices.ContainsFunc(d.Branches, func(b ownedBranch) bool { return b.Repo == repo && b.Branch == branch })
}

func ownedRepo(owner, repo string) string { return strings.ToLower(owner + "/" + repo) }

// Conversation is what the branches a session creates belong to: its key, or the session itself when it has none.
func (s *Session) Conversation() string {
	if s.Key != "" {
		return s.Key
	}
	return s.ID
}

// RecordBranch notes that a session of the conversation created branch in owner/repo.
func (c *Controller) RecordBranch(ctx context.Context, conversation, owner, repo, branch string) error {
	if conversation == "" || owner == "" || repo == "" || branch == "" {
		return errors.New("sessions: a branch record needs a conversation, a repository and a branch")
	}
	r, at := ownedRepo(owner, repo), c.now().UTC()
	_, err := store.Merge(ctx, c.b, hashedKey(branchesPrefix, conversation), recordAttempts, func(d *ownedBranches) {
		d.Conversation = conversation
		if d.has(r, branch) {
			return
		}
		d.Branches = append(d.Branches, ownedBranch{Repo: r, Branch: branch, At: at})
		if over := len(d.Branches) - maxOwnedBranches; over > 0 {
			d.Branches = slices.Delete(d.Branches, 0, over)
		}
	})
	return err
}

// OwnsBranch reports whether a session of the conversation created branch in owner/repo; owner and repo compare without case.
func (c *Controller) OwnsBranch(ctx context.Context, conversation, owner, repo, branch string) (bool, error) {
	if conversation == "" {
		return false, nil
	}
	d, _, err := store.GetJSON[ownedBranches](ctx, c.b, hashedKey(branchesPrefix, conversation))
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return d.has(ownedRepo(owner, repo), branch), nil
}
