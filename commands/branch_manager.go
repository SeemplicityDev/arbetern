package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
)

// ErrDuplicateOpenPR is returned by CommitAndPR when an equivalent pull request is already open; nothing was created.
var ErrDuplicateOpenPR = errors.New("duplicate guard: a similar open PR already exists")

// BranchOwnership knows which branches a session's conversation created, in any of its sessions, and whether its writes may open pull requests.
type BranchOwnership interface {
	Owns(ctx context.Context, owner, repo, branch string) (bool, error)
	MayOpen() error
	Record(ctx context.Context, owner, repo, branch string) error
}

// ActiveBranchInfo is a branch and pull request opened during a session.
type ActiveBranchInfo struct {
	BranchName string `json:"branch"`
	BaseBranch string `json:"base"`
	PrURL      string `json:"pr_url"`
	// Into is the branch a write named that the pull request merges into instead; later writes naming it group here.
	Into string `json:"into,omitempty"`
}

// BranchManager groups a session's file writes per repository into one branch and pull request, writing only to branches its conversation created.
type BranchManager struct {
	ghClient       *github.Client
	activeBranches map[string]*ActiveBranchInfo
	created        map[string]bool
	ownership      BranchOwnership
}

// NewBranchManager creates a BranchManager with no active branches.
func NewBranchManager(ghClient *github.Client) *BranchManager {
	return &BranchManager{
		ghClient:       ghClient,
		activeBranches: make(map[string]*ActiveBranchInfo),
		created:        make(map[string]bool),
	}
}

func ownedKey(owner, repo, branch string) string {
	return strings.ToLower(owner+"/"+repo) + ":" + branch
}

func (bm *BranchManager) owns(ctx context.Context, owner, repo, branch string) (bool, error) {
	if bm.created[ownedKey(owner, repo, branch)] {
		return true, nil
	}
	if bm.ownership == nil {
		return false, nil
	}
	return bm.ownership.Owns(ctx, owner, repo, branch)
}

func (bm *BranchManager) mayOpen(owner, repo, branch string) error {
	if bm == nil || bm.ownership == nil {
		return nil
	}
	if err := bm.ownership.MayOpen(); err != nil {
		return fmt.Errorf("a pull request from %s in %s/%s cannot be opened here: %w", branch, owner, repo, err)
	}
	return nil
}

func (bm *BranchManager) noteCreated(ctx context.Context, owner, repo, branch string) {
	bm.created[ownedKey(owner, repo, branch)] = true
	if bm.ownership == nil {
		return
	}
	if err := bm.ownership.Record(ctx, owner, repo, branch); err != nil {
		branchLogger.Error("a branch could not be recorded as this conversation's", logs.RepoAttr(owner, repo), logs.BranchAttr(branch), logs.ErrAttr(err))
	}
}

// ActiveBranch returns the existing branch info for a repo, or nil.
func (bm *BranchManager) ActiveBranch(owner, repo string) *ActiveBranchInfo {
	return bm.activeBranches[owner+"/"+repo]
}

// WriteTarget is where one file write commits: onto Branch, which is first cut from From when From is set.
type WriteTarget struct {
	Branch string
	From   string
	Base   string
	PrURL  string
	// Into is the branch the write named but may not commit onto; the new pull request merges into it.
	Into string
}

// ReadFrom is the branch whose files the write starts from.
func (t WriteTarget) ReadFrom() string { return cmp.Or(t.From, t.Branch) }

// Target decides where a write commits, given the base new work starts from and the branch the write names, if any.
func (bm *BranchManager) Target(ctx context.Context, owner, repo, base, requested string) (WriteTarget, error) {
	requested = strings.TrimSpace(requested)
	if active := bm.resolveActiveBranch(ctx, owner, repo); active != nil && (requested == "" || requested == active.BranchName || requested == active.Into) {
		return WriteTarget{Branch: active.BranchName, Base: cmp.Or(active.BaseBranch, base), PrURL: active.PrURL, Into: active.Into}, nil
	}
	// Naming the base itself asks for a pull request into it, since one branch cannot be both head and base.
	if requested == "" || requested == base {
		return WriteTarget{Branch: github.GenerateBranchName(), From: base, Base: base}, nil
	}
	exists, err := bm.ghClient.BranchExists(ctx, owner, repo, requested)
	if err != nil {
		return WriteTarget{}, fmt.Errorf("checking whether branch %s exists: %w", requested, err)
	}
	if !exists {
		return WriteTarget{Branch: requested, From: base, Base: base}, nil
	}
	own, err := bm.owns(ctx, owner, repo, requested)
	if err != nil {
		return WriteTarget{}, fmt.Errorf("checking whether this conversation created branch %s: %w", requested, err)
	}
	if !own {
		return WriteTarget{Branch: github.GenerateBranchName(), From: requested, Base: requested, Into: requested}, nil
	}
	t := WriteTarget{Branch: requested, Base: base}
	switch pr, err := bm.ghClient.FindOpenPullRequestByHead(ctx, owner, repo, requested); {
	case err != nil:
		branchLogger.Warn("an open pull request could not be looked up for a branch", logs.BranchAttr(requested), logs.ErrAttr(err))
	case pr != nil:
		t.Base, t.PrURL = pr.BaseRef, pr.URL
	}
	return t, nil
}

// resolveActiveBranch returns the active branch for a repo, first dropping it
// if it no longer exists upstream. A thread session outlives the PR it opened,
// and merging that PR deletes its head branch — without this check every
// later read and commit in the thread retries against a branch GitHub has
// already removed and fails identically each time. Forgetting it here lets the
// caller fall back to opening a fresh branch and PR.
func (bm *BranchManager) resolveActiveBranch(ctx context.Context, owner, repo string) *ActiveBranchInfo {
	active := bm.ActiveBranch(owner, repo)
	if active == nil {
		return nil
	}
	exists, err := bm.ghClient.BranchExists(ctx, owner, repo, active.BranchName)
	if err != nil {
		// Inconclusive: keep the branch. A commit against a branch that really
		// is gone still recovers via the not-found fallback in CommitAndPR.
		branchLogger.Warn("a branch could not be verified, assuming it exists", logs.BranchAttr(active.BranchName), logs.ErrAttr(err))
		return active
	}
	if exists {
		return active
	}
	branchLogger.Info("the active branch no longer exists, so a new one is created", logs.BranchAttr(active.BranchName))
	bm.forget(owner + "/" + repo)
	return nil
}

// forget drops a repo's active branch so the next write starts a new branch
// instead of reusing a dead one.
func (bm *BranchManager) forget(repoKey string) {
	delete(bm.activeBranches, repoKey)
}

// Release stops treating branch as the repo's active branch, so later writes open a new pull request.
func (bm *BranchManager) Release(owner, repo, branch string) {
	if bm == nil {
		return
	}
	if active := bm.ActiveBranch(owner, repo); active != nil && active.BranchName == branch {
		bm.forget(owner + "/" + repo)
	}
}

// CommitResult is returned by CommitAndPR with the outcome of the operation.
type CommitResult struct {
	PrURL string
	IsNew bool // true if a new PR was created, false if committed to existing
	// Into is the branch the write named that the new pull request merges into, when the write could not commit onto it.
	Into     string
	LabelErr error
}

// CommitAndPR commits a file change where Target decided, cutting the branch and opening its pull request when it is new.
func (bm *BranchManager) CommitAndPR(
	ctx context.Context,
	owner, repo string,
	t WriteTarget,
	description, prBody, prTitleOverride string,
	prLabels, changedFiles []string,
	commitFn func(branch string) error,
) (*CommitResult, error) {
	repoKey := owner + "/" + repo

	if t.From == "" {
		result, err := bm.commitToExisting(ctx, owner, repo, t, description, prBody, prTitleOverride, prLabels, changedFiles, commitFn)
		if err != nil || result != nil {
			return result, err
		}
		// The branch was deleted between the existence check and the commit;
		// open a fresh branch and PR rather than failing.
		bm.forget(repoKey)
		t = WriteTarget{Branch: github.GenerateBranchName(), From: t.Base, Base: t.Base}
	}

	if err := bm.mayOpen(owner, repo, t.Branch); err != nil {
		return nil, err
	}
	prTitle, err := bm.prTitle(description, prTitleOverride)
	if err != nil {
		return nil, err
	}
	if err := bm.ensureNoDuplicatePR(ctx, owner, repo, t.Base, prTitle, prBody, changedFiles); err != nil {
		return nil, err
	}
	if prLabels, err = resolvePRLabels(ctx, bm.ghClient, owner, repo, prLabels); err != nil {
		return nil, err
	}
	if err := bm.ghClient.CreateBranch(ctx, owner, repo, t.From, t.Branch); err != nil {
		return nil, fmt.Errorf("creating branch: %w", err)
	}
	bm.noteCreated(ctx, owner, repo, t.Branch)
	if err := commitFn(t.Branch); err != nil {
		return nil, fmt.Errorf("committing file: %w", err)
	}
	prURL, err := bm.ghClient.CreatePullRequest(ctx, owner, repo, t.Base, t.Branch, prTitle, prBody)
	if err != nil {
		return nil, fmt.Errorf("changes committed to branch %s but PR creation failed: %w", t.Branch, err)
	}

	bm.remember(repoKey, &ActiveBranchInfo{BranchName: t.Branch, BaseBranch: t.Base, PrURL: prURL, Into: t.Into})
	branchLogger.Info("pull request created", logs.BranchAttr(t.Branch), baseAttr(t.Base), logs.URLAttr(prURL))
	return &CommitResult{PrURL: prURL, IsNew: true, Into: t.Into, LabelErr: labelPR(ctx, bm.ghClient, prURL, prLabels)}, nil
}

// A nil result with a nil error means the branch turned out to be gone and the caller should start a new one.
func (bm *BranchManager) commitToExisting(
	ctx context.Context,
	owner, repo string,
	t WriteTarget,
	description, prBody, prTitleOverride string,
	prLabels, changedFiles []string,
	commitFn func(branch string) error,
) (*CommitResult, error) {
	// Resolved before the commit so a rejected PR cannot leave a stray commit
	// on a branch nothing will review.
	var prTitle string
	if t.PrURL == "" {
		err := bm.mayOpen(owner, repo, t.Branch)
		if err != nil {
			return nil, err
		}
		if prTitle, err = bm.prTitle(description, prTitleOverride); err != nil {
			return nil, err
		}
		if err := bm.ensureNoDuplicatePR(ctx, owner, repo, t.Base, prTitle, prBody, changedFiles); err != nil {
			return nil, err
		}
		if prLabels, err = resolvePRLabels(ctx, bm.ghClient, owner, repo, prLabels); err != nil {
			return nil, err
		}
	}

	switch err := commitFn(t.Branch); {
	case err == nil:
	case github.IsMissingBranchError(err):
		branchLogger.Warn("a branch vanished during a commit, falling back to a new one", logs.BranchAttr(t.Branch))
		return nil, nil
	default:
		return nil, fmt.Errorf("committing to existing branch: %w", err)
	}

	result := &CommitResult{PrURL: t.PrURL}
	if t.PrURL == "" {
		prURL, err := bm.ghClient.CreatePullRequest(ctx, owner, repo, t.Base, t.Branch, prTitle, prBody)
		if err != nil {
			return nil, fmt.Errorf("changes committed to branch %s but PR creation failed: %w", t.Branch, err)
		}
		result = &CommitResult{PrURL: prURL, IsNew: true, Into: t.Into, LabelErr: labelPR(ctx, bm.ghClient, prURL, prLabels)}
		branchLogger.Info("pull request opened for an existing branch", logs.BranchAttr(t.Branch), logs.URLAttr(prURL))
	} else {
		branchLogger.Info("another commit on the branch of a pull request", logs.BranchAttr(t.Branch), logs.URLAttr(t.PrURL))
	}
	bm.remember(owner+"/"+repo, &ActiveBranchInfo{BranchName: t.Branch, BaseBranch: t.Base, PrURL: result.PrURL, Into: t.Into})
	return result, nil
}

func (bm *BranchManager) prTitle(description, prTitleOverride string) (string, error) {
	if title := strings.TrimSpace(prTitleOverride); title != "" {
		return title, nil
	}
	if strings.TrimSpace(description) == "" {
		return "", fmt.Errorf("refusing to open a pull request with no title: both pr_title and description are empty")
	}
	return description, nil
}

func (bm *BranchManager) ensureNoDuplicatePR(ctx context.Context, owner, repo, baseBranch, prTitle, prBody string, changedFiles []string) error {
	existing, err := bm.ghClient.FindSimilarOpenPullRequest(ctx, owner, repo, baseBranch, github.PRDuplicateCandidate{
		Title:        prTitle,
		Body:         prBody,
		ChangedFiles: changedFiles,
	})
	if err != nil {
		return fmt.Errorf("checking for similar open pull requests: %w", err)
	}
	if existing == nil {
		return nil
	}
	retry := fmt.Sprintf("retry this same write with pr_number=%d: the change goes on a new branch with a pull request into that pull request's branch %q, which this conversation did not create", existing.Number, existing.HeadRef)
	if own, err := bm.owns(ctx, owner, repo, existing.HeadRef); err == nil && own {
		retry = fmt.Sprintf("retry this same write with pr_number=%d to commit the change onto that pull request, which this conversation opened", existing.Number)
	}
	return fmt.Errorf("%w (%s, title %q). Do not open another one beside it: %s", ErrDuplicateOpenPR, existing.URL, existing.Title, retry)
}

func (bm *BranchManager) remember(repoKey string, info *ActiveBranchInfo) {
	bm.activeBranches[repoKey] = info
}
