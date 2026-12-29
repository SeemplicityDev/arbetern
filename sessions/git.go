package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
)

// GitIntegration is the integration a session's git access counts as.
const GitIntegration = "github"

// The tools a session's git use is filed under in the audit log: a fetch is a clone, a fetch or a pull.
const (
	GitFetchTool = "git_fetch"
	GitPushTool  = "git_push"
)

// ConversationGit scopes a session by the access policy and lets it update only the branches its conversation created.
func (c *Controller) ConversationGit(auth Authorizer) func(context.Context, *Session) GitScope {
	return func(ctx context.Context, s *Session) GitScope {
		req := func(a access.Action, owner, repo string) access.Request {
			return access.Request{Integration: GitIntegration, Action: a, Resource: map[string]string{access.ResourceRepo: owner + "/" + repo}}
		}
		return GitScope{
			Read: func(owner, repo string) bool { return s.allowed(ctx, auth, req(access.Read, owner, repo)) },
			Push: func(owner, repo, branch string, created bool) error {
				if !s.allowed(ctx, auth, req(access.Write, owner, repo)) {
					return errors.New("you may not write to this repository")
				}
				if created {
					return nil
				}
				own, err := c.OwnsBranch(ctx, s.Conversation(), owner, repo, branch)
				switch {
				case err != nil:
					logger.Error("who created a branch could not be checked", logs.SessionAttr(s.ID), logs.RepoAttr(owner, repo), logs.BranchAttr(branch), logs.ErrAttr(err))
					return fmt.Errorf("whether %s was created in this conversation could not be checked; push again shortly", branch)
				case !own:
					return fmt.Errorf("%s was not created in this conversation, so this session may not push to it: push your commits to a new branch of your own and open a pull request into %s with open_pull_request", branch, branch)
				}
				return nil
			},
			Created: func(ctx context.Context, owner, repo, branch string) error {
				return c.RecordBranch(ctx, s.Conversation(), owner, repo, branch)
			},
		}
	}
}

func (s *Session) allowed(ctx context.Context, auth Authorizer, r access.Request) bool {
	if !s.Ceiling.Allows(r.Integration, r.Action) {
		return false
	}
	speaker := s.Speaker()
	if !auth.Authorize(ctx, speaker, r).Allow {
		return false
	}
	return speaker.ID == s.Opener.ID || auth.Authorize(ctx, s.Opener, r).Allow
}
