package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	gh "github.com/google/go-github/v93/github"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

type Client struct {
	api   *gh.Client
	token string
	app   *appAuth

	author *ttlcache.Cache[commitAuthor]
	repos  *ttlcache.Keyed[repoName, repoFacts]
}

type repoName struct{ owner, repo string }

type repoFacts struct {
	defaultBranch string
	public        bool
}

type commitAuthor struct{ name, email string }

const (
	commitAuthorTTL = 24 * time.Hour
	repoFactsTTL    = 10 * time.Minute
	maxCachedRepos  = 1024
)

// apiTimeout bounds every GitHub call. go-github defaults to a client with no
// timeout, and most calls here run under a turn context that has no deadline
// either, so a connection that stalls mid-response would hold a tool call — and
// the person waiting on it — open indefinitely.
const apiTimeout = 60 * time.Second

func NewClient(token string) *Client {
	api, err := gh.NewClient(gh.WithAuthToken(token), gh.WithTimeout(apiTimeout))
	if err != nil {
		// WithAuthToken only fails on an empty token, which is a
		// configuration error the caller has already validated.
		logger.Error("the client could not be set up", logs.ErrAttr(err))
		api, _ = gh.NewClient(gh.WithTimeout(apiTimeout))
	}
	return (&Client{api: api, token: token}).withCaches()
}

// NewAppClient authenticates as a GitHub App installation, so GitHub shows the App's bot account as the author of everything arbetern does.
func NewAppClient(cfg AppConfig) (*Client, error) {
	app, err := newAppAuth(cfg)
	if err != nil {
		return nil, err
	}
	api, err := gh.NewClient(gh.WithTransport(bearer(app.Token)), gh.WithTimeout(apiTimeout))
	if err != nil {
		return nil, err
	}
	return (&Client{api: api, app: app}).withCaches(), nil
}

func (c *Client) withCaches() *Client {
	c.author = ttlcache.New(commitAuthorTTL, c.fetchCommitAuthor)
	c.repos = ttlcache.NewKeyed(repoFactsTTL, maxCachedRepos, ttlcache.Detached(apiTimeout, c.fetchRepo))
	return c
}

// IsApp reports whether the client authenticates as a GitHub App installation.
func (c *Client) IsApp() bool { return c.app != nil }

// Token returns the credential the client sends GitHub: the configured token, or the App installation's current one.
func (c *Client) Token(ctx context.Context) (string, error) {
	if c.app != nil {
		return c.app.Token(ctx)
	}
	return c.token, nil
}

// AppPermissions returns the permissions the GitHub App installation grants, such as "contents": "write".
func (c *Client) AppPermissions(ctx context.Context) (map[string]string, error) {
	if c.app == nil {
		return nil, errors.New("GitHub access uses a token, not a GitHub App")
	}
	if _, err := c.app.Token(ctx); err != nil {
		return nil, err
	}
	return c.app.permissions(), nil
}

// CommitAuthor returns the name and email that attribute a commit to the GitHub App's bot account, or empty strings with a token.
func (c *Client) CommitAuthor(ctx context.Context) (name, email string, err error) {
	if c.app == nil {
		return "", "", nil
	}
	a, err := c.author.Get(ctx)
	return a.name, a.email, err
}

func (c *Client) fetchCommitAuthor(ctx context.Context) (commitAuthor, error) {
	login, err := c.app.login(ctx)
	if err != nil {
		return commitAuthor{}, err
	}
	user, _, err := c.api.Users.Get(ctx, login)
	if err != nil {
		return commitAuthor{}, fmt.Errorf("failed to read the GitHub App's bot account: %w", err)
	}
	return commitAuthor{name: login, email: fmt.Sprintf("%d+%s@users.noreply.github.com", user.GetID(), login)}, nil
}

func (c *Client) GetAuthenticatedUser(ctx context.Context) (string, error) {
	if c.app != nil {
		return c.app.login(ctx)
	}
	user, _, err := c.api.Users.Get(ctx, "")
	if err != nil {
		return "", fmt.Errorf("failed to get authenticated user: %w", err)
	}
	return user.GetLogin(), nil
}

// GetGrantedScopes queries the GitHub API and returns the OAuth scopes
// the configured token actually has (read from the X-OAuth-Scopes header).
func (c *Client) GetGrantedScopes(ctx context.Context) ([]string, error) {
	_, resp, err := c.api.Users.Get(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("failed to query GitHub API: %w", err)
	}
	raw := resp.Header.Get("X-OAuth-Scopes")
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	scopes := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			scopes = append(scopes, s)
		}
	}
	return scopes, nil
}

func (c *Client) ResolveOwner(ctx context.Context) (string, error) {
	if c.app != nil {
		return c.app.owner(ctx)
	}
	user, _, err := c.api.Users.Get(ctx, "")
	if err != nil {
		return "", fmt.Errorf("failed to resolve owner: %w", err)
	}

	orgs, _, err := c.api.Organizations.List(ctx, "", nil)
	if err == nil && len(orgs) > 0 {
		return orgs[0].GetLogin(), nil
	}

	return user.GetLogin(), nil
}

// maxDirEntriesInError bounds the sibling names listed in a "that path is a
// directory" error, which is returned to the model as a tool result.
const maxDirEntriesInError = 20

func (c *Client) GetFileContent(ctx context.Context, owner, repo, path, branch string) (string, string, error) {
	opts := &gh.RepositoryContentGetOptions{Ref: branch}
	file, dir, _, err := c.api.Repositories.GetContents(ctx, owner, repo, path, opts)
	if err != nil {
		return "", "", fmt.Errorf("failed to get file %s: %w", path, err)
	}

	// GitHub does not treat a directory as an error: err is nil, file is nil, and
	// the entries arrive in dir. Listing them lets the model retry with a real
	// path instead of the same one.
	if file == nil {
		if len(dir) > 0 {
			names := make([]string, 0, min(len(dir), maxDirEntriesInError))
			for _, e := range dir[:min(len(dir), maxDirEntriesInError)] {
				names = append(names, e.GetName())
			}
			more := ""
			if len(dir) > maxDirEntriesInError {
				more = fmt.Sprintf(" (+%d more)", len(dir)-maxDirEntriesInError)
			}
			return "", "", fmt.Errorf("%s is a directory, not a file; it contains: %s%s — retry with one of these paths",
				path, strings.Join(names, ", "), more)
		}
		return "", "", fmt.Errorf("failed to get file %s: GitHub returned no content for this path (it may be a submodule or a symlink)", path)
	}

	// GetContent decodes per the response's own encoding rather than assuming
	// base64: files over 1 MB arrive as encoding "none", where a hand-rolled
	// decode silently yields "" instead of erroring — and the read-then-write
	// tools would commit that emptiness over the real file.
	content, err := file.GetContent()
	if err != nil {
		return "", "", fmt.Errorf("failed to read file content for %s: %w", path, err)
	}

	return content, file.GetSHA(), nil
}

// GetDefaultBranch returns a repository's default branch, up to 10 minutes old.
func (c *Client) GetDefaultBranch(ctx context.Context, owner, repo string) (string, error) {
	facts, err := c.repos.Get(ctx, repoName{owner, repo})
	return facts.defaultBranch, err
}

// CurrentDefaultBranch reads a repository's default branch from GitHub, for a caller that keeps the answer.
func (c *Client) CurrentDefaultBranch(ctx context.Context, owner, repo string) (string, error) {
	name := repoName{owner, repo}
	facts, err := c.fetchRepo(ctx, name)
	if err == nil {
		c.repos.Set(name, facts)
	}
	return facts.defaultBranch, err
}

// IsPublic reports whether anyone can read a repository, up to 10 minutes old.
func (c *Client) IsPublic(ctx context.Context, owner, repo string) (bool, error) {
	facts, err := c.repos.Get(ctx, repoName{owner, repo})
	return facts.public, err
}

func (c *Client) fetchRepo(ctx context.Context, name repoName) (repoFacts, error) {
	r, _, err := c.api.Repositories.Get(ctx, name.owner, name.repo)
	if err != nil {
		return repoFacts{}, fmt.Errorf("failed to get repository %s/%s: %w", name.owner, name.repo, err)
	}
	return repoFacts{defaultBranch: r.GetDefaultBranch(), public: !r.GetPrivate()}, nil
}

// BranchExists reports whether a branch still exists. A branch that is gone is
// an expected state rather than a failure — GitHub deletes merged PR head
// branches — so a 404 returns (false, nil) and only genuine API failures error.
func (c *Client) BranchExists(ctx context.Context, owner, repo, branch string) (bool, error) {
	_, resp, err := c.api.Git.GetRef(ctx, owner, repo, "refs/heads/"+branch)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return false, nil
		}
		return false, fmt.Errorf("failed to check branch %s: %w", branch, err)
	}
	return true, nil
}

// BranchNames lists branches whose names start with prefix, the first page of them.
func (c *Client) BranchNames(ctx context.Context, owner, repo, prefix string) ([]string, error) {
	refs, resp, err := c.api.Git.ListMatchingRefs(ctx, owner, repo, "heads/"+prefix)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to list branches starting with %s: %w", prefix, err)
	}
	names := make([]string, 0, len(refs))
	for _, ref := range refs {
		names = append(names, strings.TrimPrefix(ref.GetRef(), "refs/heads/"))
	}
	return names, nil
}

// IsMissingBranchError reports whether err is GitHub rejecting a write because
// the target branch does not exist. The status code alone is not enough: a 404
// from the contents API also covers a missing repo or path, so the branch has
// to be named in the message.
func IsMissingBranchError(err error) bool {
	var ghErr *gh.ErrorResponse
	if !errors.As(err, &ghErr) {
		return false
	}
	if ghErr.Response != nil &&
		ghErr.Response.StatusCode != http.StatusNotFound &&
		ghErr.Response.StatusCode != http.StatusUnprocessableEntity {
		return false
	}
	msg := strings.ToLower(ghErr.Message)
	return strings.Contains(msg, "branch") && strings.Contains(msg, "not found")
}

// IsNotFound reports whether err is a GitHub 404 or 410 response.
func IsNotFound(err error) bool {
	var ghErr *gh.ErrorResponse
	if !errors.As(err, &ghErr) || ghErr.Response == nil {
		return false
	}
	return ghErr.Response.StatusCode == http.StatusNotFound || ghErr.Response.StatusCode == http.StatusGone
}

func (c *Client) CreateBranch(ctx context.Context, owner, repo, baseBranch, newBranch string) error {
	ref, _, err := c.api.Git.GetRef(ctx, owner, repo, "refs/heads/"+baseBranch)
	if err != nil {
		return fmt.Errorf("failed to get ref for %s: %w", baseBranch, err)
	}

	_, _, err = c.api.Git.CreateRef(ctx, owner, repo, gh.CreateRef{
		Ref: "refs/heads/" + newBranch,
		SHA: ref.GetObject().GetSHA(),
	})
	if err != nil {
		return fmt.Errorf("failed to create branch %s: %w", newBranch, err)
	}
	return nil
}

func (c *Client) UpdateFile(ctx context.Context, owner, repo, path, branch, message string, content []byte, sha string) error {
	opts := &gh.RepositoryContentFileOptions{
		Message: new(message),
		Content: content,
		Branch:  new(branch),
		SHA:     new(sha),
	}

	_, _, err := c.api.Repositories.UpdateFile(ctx, owner, repo, path, opts)
	if err != nil {
		return fmt.Errorf("failed to update file %s: %w", path, err)
	}
	return nil
}

// CreateFile creates a new file in a GitHub repository. Unlike UpdateFile, no
// SHA is required because the file does not exist yet.
func (c *Client) CreateFile(ctx context.Context, owner, repo, path, branch, message string, content []byte) error {
	opts := &gh.RepositoryContentFileOptions{
		Message: new(message),
		Content: content,
		Branch:  new(branch),
	}

	_, _, err := c.api.Repositories.CreateFile(ctx, owner, repo, path, opts)
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", path, err)
	}
	return nil
}

func (c *Client) DeleteFile(ctx context.Context, owner, repo, path, branch, message, sha string) error {
	opts := &gh.RepositoryContentFileOptions{
		Message: new(message),
		Branch:  new(branch),
		SHA:     new(sha),
	}

	_, _, err := c.api.Repositories.DeleteFile(ctx, owner, repo, path, opts)
	if err != nil {
		return fmt.Errorf("failed to delete file %s: %w", path, err)
	}
	return nil
}

// MoveFile renames a file in a single commit that reuses its blob, so git records a rename rather than an add plus a delete.
func (c *Client) MoveFile(ctx context.Context, owner, repo, branch, fromPath, toPath, message string) error {
	ref, _, err := c.api.Git.GetRef(ctx, owner, repo, "refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("failed to get ref for %s: %w", branch, err)
	}
	headSHA := ref.GetObject().GetSHA()
	head, _, err := c.api.Git.GetCommit(ctx, owner, repo, headSHA)
	if err != nil {
		return fmt.Errorf("failed to get commit %s: %w", headSHA, err)
	}
	baseTree := head.GetTree().GetSHA()
	trees := map[string][]*gh.TreeEntry{}

	src, err := c.lookupTreeEntry(ctx, owner, repo, baseTree, fromPath, trees)
	if err != nil {
		return err
	}
	if src == nil || src.GetType() != "blob" {
		return fmt.Errorf("%s is not a file on branch %s", fromPath, branch)
	}
	dst, err := c.lookupTreeEntry(ctx, owner, repo, baseTree, toPath, trees)
	if err != nil {
		return err
	}
	if dst != nil {
		return fmt.Errorf("%s already exists on branch %s", toPath, branch)
	}

	tree, _, err := c.api.Git.CreateTree(ctx, owner, repo, baseTree, []*gh.TreeEntry{
		{Path: new(toPath), Mode: src.Mode, Type: new("blob"), SHA: src.SHA},
		{Path: new(fromPath), Mode: src.Mode, Type: new("blob")},
	})
	if err != nil {
		return fmt.Errorf("failed to create tree moving %s to %s: %w", fromPath, toPath, err)
	}
	commit, _, err := c.api.Git.CreateCommit(ctx, owner, repo, gh.Commit{
		Message: new(message),
		Tree:    &gh.Tree{SHA: tree.SHA},
		Parents: []*gh.Commit{{SHA: new(headSHA)}},
	}, nil)
	if err != nil {
		return fmt.Errorf("failed to create commit moving %s to %s: %w", fromPath, toPath, err)
	}
	if _, _, err := c.api.Git.UpdateRef(ctx, owner, repo, "refs/heads/"+branch, gh.UpdateRef{SHA: commit.GetSHA()}); err != nil {
		return fmt.Errorf("failed to update branch %s: %w", branch, err)
	}
	return nil
}

// ErrFileChanged means a file is no longer as it was read, so nothing was committed.
var ErrFileChanged = errors.New("a file changed since it was read")

// FileChange is one file a commit writes or deletes; Blob is the blob the file has now, empty for a file that must not exist yet.
type FileChange struct {
	Path    string
	Content string
	Delete  bool
	Blob    string
}

const commitAttempts = 3

// CommitFiles writes every change onto branch as one commit, keeping the mode of each file that exists.
func (c *Client) CommitFiles(ctx context.Context, owner, repo, branch, message string, changes []FileChange) error {
	for attempt := 1; ; attempt++ {
		err := c.commitFiles(ctx, owner, repo, branch, message, changes)
		if err == nil || attempt == commitAttempts || !isNotFastForward(err) {
			return err
		}
		logger.Info("a branch moved during a commit, building it again", logs.RepoAttr(owner, repo), logs.BranchAttr(branch))
	}
}

func (c *Client) commitFiles(ctx context.Context, owner, repo, branch, message string, changes []FileChange) error {
	ref, _, err := c.api.Git.GetRef(ctx, owner, repo, "refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("failed to get ref for %s: %w", branch, err)
	}
	headSHA := ref.GetObject().GetSHA()
	head, _, err := c.api.Git.GetCommit(ctx, owner, repo, headSHA)
	if err != nil {
		return fmt.Errorf("failed to get commit %s: %w", headSHA, err)
	}
	baseTree := head.GetTree().GetSHA()
	trees := map[string][]*gh.TreeEntry{}
	entries := make([]*gh.TreeEntry, 0, len(changes))
	for _, ch := range changes {
		cur, err := c.lookupTreeEntry(ctx, owner, repo, baseTree, ch.Path, trees)
		if err != nil {
			return err
		}
		switch {
		case cur != nil && cur.GetType() != "blob":
			return fmt.Errorf("%s is not a file on branch %s", ch.Path, branch)
		case ch.Blob == "" && cur != nil:
			return fmt.Errorf("%w: %s already exists on branch %s", ErrFileChanged, ch.Path, branch)
		case ch.Blob != "" && cur.GetSHA() != ch.Blob:
			return fmt.Errorf("%w: %s changed on branch %s", ErrFileChanged, ch.Path, branch)
		}
		mode := "100644"
		if cur != nil {
			mode = cur.GetMode()
		}
		entry := &gh.TreeEntry{Path: new(ch.Path), Mode: new(mode), Type: new("blob")}
		if !ch.Delete {
			entry.Content = new(ch.Content)
		}
		entries = append(entries, entry)
	}
	tree, _, err := c.api.Git.CreateTree(ctx, owner, repo, baseTree, entries)
	if err != nil {
		return fmt.Errorf("failed to create the tree of the commit: %w", err)
	}
	commit, _, err := c.api.Git.CreateCommit(ctx, owner, repo, gh.Commit{
		Message: new(message),
		Tree:    &gh.Tree{SHA: tree.SHA},
		Parents: []*gh.Commit{{SHA: new(headSHA)}},
	}, nil)
	if err != nil {
		return fmt.Errorf("failed to create the commit: %w", err)
	}
	if _, _, err := c.api.Git.UpdateRef(ctx, owner, repo, "refs/heads/"+branch, gh.UpdateRef{SHA: commit.GetSHA()}); err != nil {
		return fmt.Errorf("failed to update branch %s: %w", branch, err)
	}
	return nil
}

func isNotFastForward(err error) bool {
	return IsRefused(err) && strings.Contains(strings.ToLower(err.Error()), "fast forward")
}

func (c *Client) lookupTreeEntry(ctx context.Context, owner, repo, treeSHA, path string, trees map[string][]*gh.TreeEntry) (*gh.TreeEntry, error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		listing, ok := trees[treeSHA]
		if !ok {
			tree, _, err := c.api.Git.GetTree(ctx, owner, repo, treeSHA, false)
			if err != nil {
				return nil, fmt.Errorf("failed to read tree for %s: %w", path, err)
			}
			listing = tree.Entries
			trees[treeSHA] = listing
		}
		var found *gh.TreeEntry
		for _, e := range listing {
			if e.GetPath() == part {
				found = e
				break
			}
		}
		if found == nil {
			return nil, nil
		}
		if i == len(parts)-1 {
			return found, nil
		}
		if found.GetType() != "tree" {
			return nil, nil
		}
		treeSHA = found.GetSHA()
	}
	return nil, nil
}

func (c *Client) CreatePullRequest(ctx context.Context, owner, repo, baseBranch, headBranch, title, body string) (string, error) {
	return c.createPullRequest(ctx, owner, repo, baseBranch, headBranch, title, body, false)
}

// CreateDraftPullRequest opens a draft pull request, or a regular one in a repository whose plan has no drafts.
func (c *Client) CreateDraftPullRequest(ctx context.Context, owner, repo, baseBranch, headBranch, title, body string) (string, error) {
	return c.createPullRequest(ctx, owner, repo, baseBranch, headBranch, title, body, true)
}

func (c *Client) createPullRequest(ctx context.Context, owner, repo, baseBranch, headBranch, title, body string, draft bool) (string, error) {
	pr := gh.CreatePullRequest{
		Title: new(title),
		Body:  new(body),
		Head:  headBranch,
		Base:  baseBranch,
	}
	if draft {
		pr.Draft = new(true)
	}

	created, _, err := c.api.PullRequests.Create(ctx, owner, repo, pr)
	if draft && IsRefused(err) && strings.Contains(strings.ToLower(err.Error()), "draft") {
		pr.Draft = nil
		created, _, err = c.api.PullRequests.Create(ctx, owner, repo, pr)
	}
	if err != nil {
		return "", fmt.Errorf("failed to create pull request: %w", err)
	}

	// Best-effort: request GitHub Copilot as a reviewer. This silently
	// no-ops if Copilot code review is not enabled for the repo (e.g. the
	// plan doesn't include it, the org has it disabled, or the PR is from
	// a fork) — we never fail the PR creation because of it.
	c.requestCopilotReviewer(ctx, owner, repo, created.GetNumber())

	return created.GetHTMLURL(), nil
}

// requestCopilotReviewer best-effort-requests the GitHub Copilot bot as a
// reviewer on an existing pull request. Errors are logged and swallowed: we
// never fail PR creation because Copilot couldn't be added.
//
// GitHub Copilot code review is a Bot, not a User, so it cannot be requested
// through the normal `reviewers` list with its bot login
// (`copilot-pull-request-reviewer[bot]`) — the REST endpoint returns 422
// "Could not resolve to a User with the username ...". GitHub special-cases
// the literal string "Copilot" in the REST request-reviewers endpoint for
// repos where Copilot code review is enabled, so we try that first.
//
// If that also fails (older GHES, Copilot not available on the plan, not
// enabled at the org/repo level, or the PAT lacks `pull_request: write` /
// `repo` scope), we fall back to the GraphQL `requestReviews` mutation
// which resolves the Copilot actor by bot login and requests review that
// way. Any remaining error is logged with the raw response body.
func (c *Client) requestCopilotReviewer(ctx context.Context, owner, repo string, number int) {
	if number == 0 {
		return
	}
	// Attempt 1: REST with the magic "Copilot" login.
	req := gh.ReviewersRequest{Reviewers: []string{"Copilot"}}
	_, resp, err := c.api.PullRequests.RequestReviewers(ctx, owner, repo, number, req)
	if err == nil {
		logger.Info("requested a Copilot review", logs.RepoAttr(owner, repo), logs.PullRequestAttr(number), apiAttr("rest"))
		return
	}
	restStatus, restBody := describeHTTPError(resp, err)
	logger.Warn("a Copilot review could not be requested", logs.RepoAttr(owner, repo), logs.PullRequestAttr(number), apiAttr("rest"), logs.DetailAttr(restStatus), responseBodyAttr(restBody))

	// Attempt 2: GraphQL fallback.
	if err := c.requestCopilotReviewerGraphQL(ctx, owner, repo, number); err != nil {
		logger.Warn("a Copilot review could not be requested", logs.RepoAttr(owner, repo), logs.PullRequestAttr(number), apiAttr("graphql"), logs.ErrAttr(err))
		return
	}
	logger.Info("requested a Copilot review", logs.RepoAttr(owner, repo), logs.PullRequestAttr(number), apiAttr("graphql"))
}

// describeHTTPError extracts a short status + body from a go-github response,
// handling nil-resp cases.
func describeHTTPError(resp *gh.Response, err error) (status, body string) {
	if resp == nil || resp.Response == nil {
		return "no response", err.Error()
	}
	status = resp.Status
	if resp.Body != nil {
		b, _ := io.ReadAll(resp.Body)
		body = strings.TrimSpace(string(b))
		if len(body) > 500 {
			body = text.TruncatePlain(body, 500) + "…"
		}
	}
	if body == "" {
		body = err.Error()
	}
	return status, body
}

// requestCopilotReviewerGraphQL resolves the Copilot bot actor for the repo
// and requests its review via the GraphQL `requestReviews` mutation. Returns
// nil on success.
func (c *Client) requestCopilotReviewerGraphQL(ctx context.Context, owner, repo string, number int) error {
	// Step 1: resolve PR node ID + the Copilot bot's suggested-reviewer id.
	// Copilot surfaces in pullRequest.suggestedReviewers when available for
	// that repo; if it's not present, Copilot is simply not enabled here.
	query := `query($owner:String!,$repo:String!,$num:Int!){
	  repository(owner:$owner,name:$repo){
	    pullRequest(number:$num){
	      id
	      suggestedReviewers { reviewer { __typename login ... on Bot { id } ... on User { id } } }
	    }
	  }
	}`
	queryVars := map[string]any{"owner": owner, "repo": repo, "num": number}
	queryResp := struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ID                 string `json:"id"`
					SuggestedReviewers []struct {
						Reviewer struct {
							TypeName string `json:"__typename"`
							Login    string `json:"login"`
							ID       string `json:"id"`
						} `json:"reviewer"`
					} `json:"suggestedReviewers"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}{}
	if err := c.graphql(ctx, query, queryVars, &queryResp); err != nil {
		return fmt.Errorf("resolve PR/copilot node ids: %w", err)
	}
	if len(queryResp.Errors) > 0 {
		return fmt.Errorf("graphql errors: %s", queryResp.Errors[0].Message)
	}
	prID := queryResp.Data.Repository.PullRequest.ID
	if prID == "" {
		return fmt.Errorf("pull request node id not found")
	}
	var copilotID string
	for _, s := range queryResp.Data.Repository.PullRequest.SuggestedReviewers {
		if strings.EqualFold(s.Reviewer.Login, "copilot-pull-request-reviewer") ||
			strings.EqualFold(s.Reviewer.Login, "Copilot") {
			copilotID = s.Reviewer.ID
			break
		}
	}
	if copilotID == "" {
		return fmt.Errorf("copilot bot not in suggestedReviewers — code review likely not enabled for this repo")
	}

	// Step 2: request Copilot as reviewer.
	mutation := `mutation($prId:ID!,$uids:[ID!]!){
	  requestReviews(input:{pullRequestId:$prId,userIds:$uids,union:true}){
	    clientMutationId
	  }
	}`
	mutVars := map[string]any{"prId": prID, "uids": []string{copilotID}}
	mutResp := struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}{}
	if err := c.graphql(ctx, mutation, mutVars, &mutResp); err != nil {
		return fmt.Errorf("requestReviews mutation: %w", err)
	}
	if len(mutResp.Errors) > 0 {
		return fmt.Errorf("graphql errors: %s", mutResp.Errors[0].Message)
	}
	return nil
}

// graphql POSTs a query + variables to GitHub's GraphQL endpoint using the
// same authenticated HTTP client the REST API uses, and decodes the response
// into out.
func (c *Client) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	payload := map[string]any{"query": query, "variables": vars}
	buf, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.github.com/graphql", strings.NewReader(string(buf)))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.api.Client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		snippet := string(body)
		if len(snippet) > 500 {
			snippet = text.TruncatePlain(snippet, 500) + "…"
		}
		return fmt.Errorf("graphql HTTP %d: %s", resp.StatusCode, snippet)
	}
	return json.Unmarshal(body, out)
}

// BranchPrefix starts every branch name arbetern generates.
const BranchPrefix = "arbetern/"

// GenerateBranchName returns a new branch name under BranchPrefix.
func GenerateBranchName() string {
	return fmt.Sprintf("%spatch-%d", BranchPrefix, time.Now().UnixMilli())
}

func (c *Client) SearchFiles(ctx context.Context, owner, repo, branch, pattern string) ([]string, error) {
	ref, _, err := c.api.Git.GetRef(ctx, owner, repo, "refs/heads/"+branch)
	if err != nil {
		return nil, fmt.Errorf("failed to get ref for %s: %w", branch, err)
	}
	tree, _, err := c.api.Git.GetTree(ctx, owner, repo, ref.Object.GetSHA(), true)
	if err != nil {
		return nil, fmt.Errorf("failed to get tree: %w", err)
	}

	lowerPattern := strings.ToLower(pattern)
	var matches []string
	for _, entry := range tree.Entries {
		path := entry.GetPath()
		if strings.Contains(strings.ToLower(path), lowerPattern) {
			matches = append(matches, path)
		}
	}

	// If the tree was truncated (very large repo), fall back to GitHub code search
	// to find files by path, which doesn't have the same size limitation.
	if tree.GetTruncated() && len(matches) == 0 {
		q := fmt.Sprintf("filename:%s repo:%s/%s", pattern, owner, repo)
		results, _, searchErr := c.api.Search.Code(ctx, q, &gh.SearchOptions{
			ListOptions: gh.ListOptions{PerPage: 100},
		})
		if searchErr == nil {
			for _, r := range results.CodeResults {
				matches = append(matches, r.GetPath())
			}
		}
	}

	return matches, nil
}

func (c *Client) GetDirectoryContents(ctx context.Context, owner, repo, path, branch string) ([]string, error) {
	opts := &gh.RepositoryContentGetOptions{Ref: branch}
	_, dir, _, err := c.api.Repositories.GetContents(ctx, owner, repo, path, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to get directory %s: %w", path, err)
	}
	if dir == nil {
		return nil, fmt.Errorf("path %s is not a directory", path)
	}
	var entries []string
	for _, entry := range dir {
		name := entry.GetPath()
		if entry.GetType() == "dir" {
			name += "/"
		}
		entries = append(entries, name)
	}
	return entries, nil
}

// CommitAt returns the commit ref points at, at no cost in rate limit while that is still known.
func (c *Client) CommitAt(ctx context.Context, owner, repo, ref, known string) (string, error) {
	sha, resp, err := c.api.Repositories.GetCommitSHA1(ctx, owner, repo, ref, known)
	switch {
	case resp != nil && resp.StatusCode == http.StatusNotModified:
		return known, nil
	case err != nil:
		return "", fmt.Errorf("failed to read the commit of %s: %w", ref, err)
	}
	return sha, nil
}

func (c *Client) ListOrgRepos(ctx context.Context, org string) ([]string, error) {
	var allRepos []string
	opts := &gh.RepositoryListByOrgOptions{
		ListOptions: gh.ListOptions{PerPage: 100},
	}
	for {
		repos, resp, err := c.api.Repositories.ListByOrg(ctx, org, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list repositories for org %s: %w", org, err)
		}
		for _, r := range repos {
			// Skip archived repos — they never receive commits, so
			// including them in activity digests just wastes API calls
			// and rate-limit budget. Same for disabled repos (blocked
			// by GitHub), which the caller can never read from.
			if r.GetArchived() || r.GetDisabled() {
				continue
			}
			allRepos = append(allRepos, r.GetFullName())
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return allRepos, nil
}

// OrgRepository is one of an organization's repositories and the branch its pull requests target.
type OrgRepository struct {
	Name          string
	DefaultBranch string
}

// ListOrgRepositories lists an organization's repositories that are neither archived nor disabled and that the token can push to.
func (c *Client) ListOrgRepositories(ctx context.Context, org string) ([]OrgRepository, error) {
	repos, err := c.orgRepos(ctx, org)
	if err != nil {
		return nil, err
	}
	var out []OrgRepository
	for _, r := range repos {
		// A token's listing reports the caller's permissions; one it cannot push to could never get a branch or a pull request.
		if c.app == nil && r.Permissions != nil && r.Permissions.Push != nil && !*r.Permissions.Push {
			continue
		}
		out = append(out, OrgRepository{Name: r.GetName(), DefaultBranch: r.GetDefaultBranch()})
	}
	return out, nil
}

// RepositoryFacts is what GitHub says a repository is.
type RepositoryFacts struct {
	// Name is owner/name.
	Name        string
	Description string
	Language    string
	PushedAt    time.Time
}

// DescribeRepositories says what each repository of an organization is, leaving out archived and disabled ones.
func (c *Client) DescribeRepositories(ctx context.Context, org string) ([]RepositoryFacts, error) {
	repos, err := c.orgRepos(ctx, org)
	if err != nil {
		return nil, err
	}
	out := make([]RepositoryFacts, 0, len(repos))
	for _, r := range repos {
		out = append(out, RepositoryFacts{
			Name: r.GetFullName(), Description: r.GetDescription(), Language: r.GetLanguage(), PushedAt: r.GetPushedAt().Time,
		})
	}
	return out, nil
}

// orgRepos lists the repositories of an organization that are neither archived nor disabled.
func (c *Client) orgRepos(ctx context.Context, org string) ([]*gh.Repository, error) {
	var all []*gh.Repository
	if c.app != nil {
		// An App reaches exactly the repositories it is installed on, with the same permissions on each.
		installed, err := c.installationRepos(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range installed {
			if strings.EqualFold(r.GetOwner().GetLogin(), org) {
				all = append(all, r)
			}
		}
	} else {
		opts := &gh.RepositoryListByOrgOptions{ListOptions: gh.ListOptions{PerPage: 100}}
		for {
			page, resp, err := c.api.Repositories.ListByOrg(ctx, org, opts)
			if err != nil {
				return nil, fmt.Errorf("failed to list repositories for org %s: %w", org, err)
			}
			all = append(all, page...)
			if resp.NextPage == 0 {
				break
			}
			opts.Page = resp.NextPage
		}
	}
	return slices.DeleteFunc(all, func(r *gh.Repository) bool { return r.GetArchived() || r.GetDisabled() }), nil
}

func (c *Client) installationRepos(ctx context.Context) ([]*gh.Repository, error) {
	var out []*gh.Repository
	opts := &gh.ListOptions{PerPage: 100}
	for {
		page, resp, err := c.api.Apps.ListRepos(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list the GitHub App's repositories: %w", err)
		}
		out = append(out, page.Repositories...)
		if resp.NextPage == 0 {
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}

func (c *Client) ListUserRepos(ctx context.Context) ([]string, error) {
	var allRepos []string
	if c.app != nil {
		repos, err := c.installationRepos(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range repos {
			allRepos = append(allRepos, r.GetFullName())
		}
		return allRepos, nil
	}
	opts := &gh.RepositoryListByAuthenticatedUserOptions{
		ListOptions: gh.ListOptions{PerPage: 100},
	}
	for {
		repos, resp, err := c.api.Repositories.ListByAuthenticatedUser(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list repositories: %w", err)
		}
		for _, r := range repos {
			allRepos = append(allRepos, r.GetFullName())
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return allRepos, nil
}

// RepoTeamAccess describes a team's grant on a single repository.
type RepoTeamAccess struct {
	// Slug is the GitHub team slug (e.g. "backend"); fully-qualified as
	// "<org>/<slug>" for display.
	Slug string `json:"slug"`
	// Name is the human-readable team name.
	Name string `json:"name"`
	// Permission is the highest-level role bound to this team on the
	// repository: "admin", "maintain", "push", "triage", or "pull".
	Permission string `json:"permission"`
}

// ListRepoTeams returns the teams that have been granted direct access to
// the given repository, along with their permission level. This mirrors
// the "Settings → Collaborators and teams → Direct access" tab in the
// GitHub UI. Requires a token with `read:org` (or `admin:org`) plus repo
// access, or a GitHub App with Administration read; users without admin on
// the repo may receive 403 from GitHub — surface the error verbatim rather
// than masking it.
func (c *Client) ListRepoTeams(ctx context.Context, owner, repo string) ([]RepoTeamAccess, error) {
	var out []RepoTeamAccess
	opts := &gh.ListOptions{PerPage: 100}
	for {
		teams, resp, err := c.api.Repositories.ListTeams(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list teams for %s/%s: %w", owner, repo, err)
		}
		for _, t := range teams {
			out = append(out, RepoTeamAccess{
				Slug:       t.GetSlug(),
				Name:       t.GetName(),
				Permission: t.GetPermission(),
			})
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}

// bulkConcurrency caps the number of in-flight GitHub API calls a Bulk* helper
// will issue at once. 8 is comfortably below GitHub's default secondary
// rate-limit threshold (~80 concurrent reqs) while still cutting wall-clock
// time by ~8× compared to a sequential loop.
const bulkConcurrency = 8

// FileFetchSpec is one entry in a GetFilesBulk request.
type FileFetchSpec struct {
	Repo   string `json:"repo"`
	Path   string `json:"path"`
	Branch string `json:"branch,omitempty"` // empty == default branch
}

// FileFetchResult mirrors FileFetchSpec and adds the fetched bytes / error.
// Exactly one of Content / Error is populated.
type FileFetchResult struct {
	Repo    string `json:"repo"`
	Path    string `json:"path"`
	Branch  string `json:"branch,omitempty"`
	Content string `json:"content,omitempty"`
	SHA     string `json:"sha,omitempty"`
	Error   string `json:"error,omitempty"`
}

// GetFilesBulk fetches many files in parallel (up to bulkConcurrency at a
// time). Per-file failures are captured in the result's Error field so the
// caller can render a partial answer; the function itself only returns an
// error if ctx is cancelled. Order of returned results matches the input.
func (c *Client) GetFilesBulk(ctx context.Context, owner string, specs []FileFetchSpec) ([]FileFetchResult, error) {
	results := make([]FileFetchResult, len(specs))
	sem := make(chan struct{}, bulkConcurrency)
	var wg sync.WaitGroup
	for i, spec := range specs {
		i, spec := i, spec
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			// Declared last so it runs first, before wg.Done releases Wait.
			defer safego.Recover("github: bulk file fetch")
			results[i] = FileFetchResult{Repo: spec.Repo, Path: spec.Path, Branch: spec.Branch}
			if ctx.Err() != nil {
				results[i].Error = ctx.Err().Error()
				return
			}
			content, sha, err := c.GetFileContent(ctx, owner, spec.Repo, spec.Path, spec.Branch)
			if err != nil {
				results[i].Error = err.Error()
				return
			}
			results[i].Content = content
			results[i].SHA = sha
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return results, err
	}
	return results, nil
}

// RepoTeamsBulkResult is one entry in the response of ListReposTeamsBulk.
// Exactly one of Teams / Error is populated.
type RepoTeamsBulkResult struct {
	Repo  string           `json:"repo"`
	Teams []RepoTeamAccess `json:"teams,omitempty"`
	Error string           `json:"error,omitempty"`
}

// ListReposTeamsBulk runs ListRepoTeams for many repos in parallel. Same
// fan-out and error semantics as GetFilesBulk.
func (c *Client) ListReposTeamsBulk(ctx context.Context, owner string, repos []string) ([]RepoTeamsBulkResult, error) {
	results := make([]RepoTeamsBulkResult, len(repos))
	sem := make(chan struct{}, bulkConcurrency)
	var wg sync.WaitGroup
	for i, repo := range repos {
		i, repo := i, repo
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer safego.Recover("github: bulk repo teams")
			results[i] = RepoTeamsBulkResult{Repo: repo}
			if ctx.Err() != nil {
				results[i].Error = ctx.Err().Error()
				return
			}
			teams, err := c.ListRepoTeams(ctx, owner, repo)
			if err != nil {
				results[i].Error = err.Error()
				return
			}
			results[i].Teams = teams
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return results, err
	}
	return results, nil
}

var workflowRunURLPattern = regexp.MustCompile(`https://github\.com/([^/]+)/([^/]+)/actions/runs/(\d+)`)

// prURLPattern matches GitHub PR URLs like https://github.com/owner/repo/pull/123
var prURLPattern = regexp.MustCompile(`https://github\.com/([^/]+)/([^/]+)/pull/(\d+)`)

// jiraKeyPattern matches a token that is a whole Jira issue key, like ABC-123.
var jiraKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]+-[1-9][0-9]*$`)

// ParsePRURL extracts owner, repo, and PR number from a GitHub PR URL.
func ParsePRURL(rawURL string) (owner, repo string, number int, err error) {
	matches := prURLPattern.FindStringSubmatch(rawURL)
	if len(matches) != 4 {
		return "", "", 0, fmt.Errorf("not a valid GitHub PR URL: %s", rawURL)
	}
	n, err := strconv.Atoi(matches[3])
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid PR number in URL: %w", err)
	}
	return matches[1], matches[2], n, nil
}

// PRSummary holds essential information about a pull request.
type PRSummary struct {
	Number int
	Title  string
	// State is GitHub's own state field, which is "closed" for both a merged
	// PR and an abandoned one. Merged tells the two apart; callers deciding
	// whether prior work landed must read it rather than inferring from State.
	State    string
	Merged   bool
	MergedAt time.Time
	// Repo is the "owner/name" the PR belongs to. Only set by searches that
	// span more than one repository, where the caller cannot infer it.
	Repo     string
	Author   string
	URL      string
	BaseRef  string
	HeadRef  string
	HeadRepo string
	HeadSHA  string
	Body     string
	Diff     string
	Files    []PRFile
	// Additions, Deletions and ChangedFiles are GitHub's totals for the PR; Files can list fewer.
	Additions    int
	Deletions    int
	ChangedFiles int
}

// PRFile is one file a pull request changes.
type PRFile struct {
	Name      string
	Status    string
	Additions int
	Deletions int
}

// GetPullRequestRefs fetches a PR's identity and refs without its file list or
// diff. Writes that target an existing PR only need its head branch and whether
// it is still open, and a large PR's diff costs several extra API calls.
func (c *Client) GetPullRequestRefs(ctx context.Context, owner, repo string, number int) (*PRSummary, error) {
	pr, _, err := c.api.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return nil, fmt.Errorf("failed to get PR #%d: %w", number, err)
	}
	return &PRSummary{
		Number:   number,
		Title:    pr.GetTitle(),
		State:    pr.GetState(),
		Merged:   pr.GetMerged(),
		Author:   pr.GetUser().GetLogin(),
		URL:      pr.GetHTMLURL(),
		BaseRef:  pr.GetBase().GetRef(),
		HeadRef:  pr.GetHead().GetRef(),
		HeadRepo: pr.GetHead().GetRepo().GetFullName(),
		Body:     pr.GetBody(),
	}, nil
}

// GetPullRequest fetches a PR's details and diff.
func (c *Client) GetPullRequest(ctx context.Context, owner, repo string, number int) (*PRSummary, error) {
	pr, _, err := c.api.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return nil, fmt.Errorf("failed to get PR #%d: %w", number, err)
	}

	summary := &PRSummary{
		Number:       number,
		Title:        pr.GetTitle(),
		State:        pr.GetState(),
		Merged:       pr.GetMerged(),
		MergedAt:     pr.GetMergedAt().Time,
		Author:       pr.GetUser().GetLogin(),
		URL:          pr.GetHTMLURL(),
		BaseRef:      pr.GetBase().GetRef(),
		HeadRef:      pr.GetHead().GetRef(),
		HeadSHA:      pr.GetHead().GetSHA(),
		Body:         pr.GetBody(),
		Additions:    pr.GetAdditions(),
		Deletions:    pr.GetDeletions(),
		ChangedFiles: pr.GetChangedFiles(),
	}

	// Get changed files with pagination.
	var diff strings.Builder
	opts := &gh.ListOptions{PerPage: 100}
	for {
		files, resp, err := c.api.PullRequests.ListFiles(ctx, owner, repo, number, opts)
		if err != nil {
			break
		}
		for _, f := range files {
			summary.Files = append(summary.Files, PRFile{Name: f.GetFilename(), Status: f.GetStatus(), Additions: f.GetAdditions(), Deletions: f.GetDeletions()})
			fmt.Fprintf(&diff, "--- %s (%s, +%d -%d)\n", f.GetFilename(), f.GetStatus(), f.GetAdditions(), f.GetDeletions())
			if patch := f.GetPatch(); patch != "" {
				diff.WriteString(patch)
				diff.WriteString("\n\n")
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	summary.Diff = diff.String()

	return summary, nil
}

// PRStateLabel renders a PR's state so merged and abandoned work are never
// conflated. GitHub reports both as "closed", and the difference decides
// whether prior work on a ticket actually landed.
func PRStateLabel(s *PRSummary) string {
	if s.Merged {
		return "merged"
	}
	if s.State == PRStateClosed {
		return "closed (not merged)"
	}
	return s.State
}

// FormatPRSummary turns a PRSummary into a readable string.
func FormatPRSummary(s *PRSummary, linesContaining string, fullDescription bool) string {
	var sb strings.Builder
	writePRHead(&sb, s, PRStateLabel(s), linesContaining, fullDescription)
	if len(s.Files) > 0 {
		fmt.Fprintf(&sb, "\nChanged files (%d):\n", len(s.Files))
		for _, f := range s.Files {
			fmt.Fprintf(&sb, "  • %s\n", f.Name)
		}
	}
	if s.Diff != "" {
		diff := s.Diff
		if len(diff) > 12000 {
			diff = text.TruncatePlain(diff, 12000) + "\n... (diff truncated)"
		}
		fmt.Fprintf(&sb, "\nDiff:\n%s\n", diff)
	}
	return sb.String()
}

// FormatPRBrief renders a PRSummary without its diff, listing each changed file's line counts and the PR's totals.
func FormatPRBrief(s *PRSummary, linesContaining string, fullDescription bool) string {
	state := PRStateLabel(s)
	if !s.MergedAt.IsZero() {
		state += " | Merged at: " + s.MergedAt.UTC().Format(time.RFC3339)
	}
	var sb strings.Builder
	writePRHead(&sb, s, state, linesContaining, fullDescription)
	fmt.Fprintf(&sb, "\nChanged files (%d, +%d -%d):\n", s.ChangedFiles, s.Additions, s.Deletions)
	for _, f := range s.Files {
		fmt.Fprintf(&sb, "  • %s (%s, +%d -%d)\n", f.Name, f.Status, f.Additions, f.Deletions)
	}
	if missing := s.ChangedFiles - len(s.Files); missing > 0 {
		fmt.Fprintf(&sb, "  • … %d more not listed\n", missing)
	}
	return sb.String()
}

const defaultDescriptionChars = 1000

func writePRHead(sb *strings.Builder, s *PRSummary, state, linesContaining string, fullDescription bool) {
	fmt.Fprintf(sb, "PR #%d: %s\n", s.Number, s.Title)
	fmt.Fprintf(sb, "Author: %s | State: %s\n", s.Author, state)
	if s.HeadRef != "" {
		// The head branch is what a follow-up write targets to land on this PR
		// instead of opening a new one, so it has to survive into the model's view.
		fmt.Fprintf(sb, "Head branch: %s -> base: %s\n", s.HeadRef, s.BaseRef)
	}
	fmt.Fprintf(sb, "URL: %s\n", s.URL)
	switch {
	case linesContaining != "":
		if lines := DescriptionLinesContaining(s.Body, linesContaining); len(lines) > 0 {
			fmt.Fprintf(sb, "\nDescription lines containing %q:\n%s\n", linesContaining, strings.Join(lines, "\n"))
		} else {
			fmt.Fprintf(sb, "\nDescription lines containing %q: none\n", linesContaining)
		}
	case s.Body != "":
		body := s.Body
		if !fullDescription {
			body = cutBody(body, defaultDescriptionChars)
		}
		fmt.Fprintf(sb, "\nDescription:\n%s\n", body)
	}
}

// DescriptionLinesContaining returns up to 3 lines of a PR description that contain needle, case-insensitively.
func DescriptionLinesContaining(body, needle string) []string {
	needle = strings.ToLower(needle)
	var out []string
	for _, line := range strings.Split(text.StripHTML(body), "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if !strings.Contains(strings.ToLower(line), needle) {
			continue
		}
		out = append(out, text.Truncate(line, 200))
		if len(out) == 3 {
			break
		}
	}
	return out
}

// CommitSummary holds essential information about a single commit.
type CommitSummary struct {
	SHA     string    `json:"sha"`
	Message string    `json:"message"` // first line only
	Author  string    `json:"author"`  // GitHub login if available, else committer name
	Date    time.Time `json:"date"`    // author date (commit timestamp)
	URL     string    `json:"url"`
}

// ListCommits returns commits for a repo, optionally restricted to a branch
// (sha), a path, and an author/time window. since and until may be zero to
// omit. When path is non-empty, only commits that touched that file or
// directory are returned. limit caps the number of commits returned (GitHub
// default PerPage=30; paginates up to 'limit', max 300).
func (c *Client) ListCommits(ctx context.Context, owner, repo, branch, author, path string, since, until time.Time, limit int) ([]CommitSummary, error) {
	if limit <= 0 {
		limit = 30
	}
	if limit > 300 {
		limit = 300
	}
	perPage := limit
	if perPage > 100 {
		perPage = 100
	}
	opts := &gh.CommitsListOptions{
		SHA:    branch,
		Path:   path,
		Author: author,
		ListOptions: gh.ListOptions{
			PerPage: perPage,
		},
	}
	if !since.IsZero() {
		opts.Since = since
	}
	if !until.IsZero() {
		opts.Until = until
	}

	var out []CommitSummary
	for {
		page, resp, err := c.api.Repositories.ListCommits(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list commits for %s/%s: %w", owner, repo, err)
		}
		for _, rc := range page {
			msg := rc.GetCommit().GetMessage()
			if idx := strings.IndexByte(msg, '\n'); idx >= 0 {
				msg = msg[:idx]
			}
			author := rc.GetAuthor().GetLogin()
			if author == "" {
				author = rc.GetCommit().GetAuthor().GetName()
			}
			out = append(out, CommitSummary{
				SHA:     rc.GetSHA(),
				Message: msg,
				Author:  author,
				Date:    rc.GetCommit().GetAuthor().GetDate().Time,
				URL:     rc.GetHTMLURL(),
			})
			if len(out) >= limit {
				return out, nil
			}
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}

// CommitFileChange describes one file touched by a commit, including its diff.
type CommitFileChange struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"` // added, modified, removed, renamed, …
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch"` // unified diff; may be empty for binary/large files
}

// CommitDetail holds a single commit plus its per-file changes (diffs).
type CommitDetail struct {
	SHA            string             `json:"sha"`
	Message        string             `json:"message"` // full commit message
	Author         string             `json:"author"`
	Date           time.Time          `json:"date"`
	URL            string             `json:"url"`
	TotalAdditions int                `json:"total_additions"`
	TotalDeletions int                `json:"total_deletions"`
	Files          []CommitFileChange `json:"files"`
}

// GetCommit returns the details of a single commit, including the per-file
// diffs (patches). When pathFilter is non-empty, only files whose path equals
// or is nested under pathFilter are returned (the totals still reflect the
// whole commit). This uses the authenticated GitHub API, so it works on
// private repositories.
func (c *Client) GetCommit(ctx context.Context, owner, repo, sha, pathFilter string) (*CommitDetail, error) {
	rc, _, err := c.api.Repositories.GetCommit(ctx, owner, repo, sha, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get commit %s for %s/%s: %w", sha, owner, repo, err)
	}
	author := rc.GetAuthor().GetLogin()
	if author == "" {
		author = rc.GetCommit().GetAuthor().GetName()
	}
	detail := &CommitDetail{
		SHA:            rc.GetSHA(),
		Message:        rc.GetCommit().GetMessage(),
		Author:         author,
		Date:           rc.GetCommit().GetAuthor().GetDate().Time,
		URL:            rc.GetHTMLURL(),
		TotalAdditions: rc.GetStats().GetAdditions(),
		TotalDeletions: rc.GetStats().GetDeletions(),
	}
	prefix := strings.TrimSuffix(pathFilter, "/")
	for _, f := range rc.Files {
		name := f.GetFilename()
		if prefix != "" && name != prefix && !strings.HasPrefix(name, prefix+"/") {
			continue
		}
		detail.Files = append(detail.Files, CommitFileChange{
			Filename:  name,
			Status:    f.GetStatus(),
			Additions: f.GetAdditions(),
			Deletions: f.GetDeletions(),
			Patch:     f.GetPatch(),
		})
	}
	return detail, nil
}
func (c *Client) ListPullRequests(ctx context.Context, owner, repo, state string, limit int) ([]PRSummary, error) {
	if state == "" {
		state = PRStateAll
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 200 {
		limit = 200
	}
	perPage := limit
	if perPage > 100 {
		perPage = 100
	}

	opts := &gh.PullRequestListOptions{
		State:       state,
		Sort:        "updated",
		Direction:   "desc",
		ListOptions: gh.ListOptions{PerPage: perPage},
	}

	var summaries []PRSummary
	for {
		prs, resp, err := c.api.PullRequests.List(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list PRs: %w", err)
		}
		for _, pr := range prs {
			summaries = append(summaries, PRSummary{
				Number: pr.GetNumber(),
				Title:  pr.GetTitle(),
				State:  pr.GetState(),
				// The list endpoint omits the `merged` boolean that Get
				// returns, so merged-ness comes from merged_at being set.
				Merged:  !pr.GetMergedAt().IsZero(),
				Author:  pr.GetUser().GetLogin(),
				URL:     pr.GetHTMLURL(),
				BaseRef: pr.GetBase().GetRef(),
				HeadRef: pr.GetHead().GetRef(),
			})
			if len(summaries) >= limit {
				return summaries, nil
			}
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return summaries, nil
}

const maxDuplicateGuardPRScan = 500

// PRDuplicateCandidate describes the intent of a new pull request that is
// about to be created. It is used to detect semantically similar open PRs.
type PRDuplicateCandidate struct {
	Title        string
	Body         string
	ChangedFiles []string
}

// FindSimilarOpenPullRequest scans open PRs (paginated) and returns a matching
// PR if one already exists on the same base branch. A match is one of:
//  1. normalized-equal title
//  2. overlapping Jira issue key(s) AND overlapping changed file path(s)
//
// This protects against duplicate PRs created with slightly different titles.
func (c *Client) FindSimilarOpenPullRequest(ctx context.Context, owner, repo, baseBranch string, candidate PRDuplicateCandidate) (*PRSummary, error) {
	needleTitle := normalizePRTitle(candidate.Title)
	candidateJiraKeys := extractJiraKeys(candidate.Title + "\n" + candidate.Body)
	candidateFiles := makeSet(candidate.ChangedFiles)

	opts := &gh.PullRequestListOptions{
		State:       PRStateOpen,
		Sort:        "updated",
		Direction:   "desc",
		ListOptions: gh.ListOptions{PerPage: 100},
	}

	seen := 0
	for {
		prs, resp, err := c.api.PullRequests.List(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list open PRs for duplicate guard: %w", err)
		}
		for _, pr := range prs {
			seen++
			if seen > maxDuplicateGuardPRScan {
				return nil, nil
			}
			if baseBranch != "" && pr.GetBase().GetRef() != baseBranch {
				continue
			}

			if needleTitle != "" && normalizePRTitle(pr.GetTitle()) == needleTitle {
				return &PRSummary{
					Number:  pr.GetNumber(),
					Title:   pr.GetTitle(),
					State:   pr.GetState(),
					Author:  pr.GetUser().GetLogin(),
					URL:     pr.GetHTMLURL(),
					BaseRef: pr.GetBase().GetRef(),
					HeadRef: pr.GetHead().GetRef(),
					Body:    pr.GetBody(),
				}, nil
			}

			if len(candidateJiraKeys) == 0 || len(candidateFiles) == 0 {
				continue
			}

			prJiraKeys := extractJiraKeys(pr.GetTitle() + "\n" + pr.GetBody())
			if !setsIntersect(candidateJiraKeys, prJiraKeys) {
				continue
			}

			prFiles, err := c.listPullRequestFiles(ctx, owner, repo, pr.GetNumber())
			if err != nil {
				return nil, fmt.Errorf("failed to list files for PR #%d during duplicate guard: %w", pr.GetNumber(), err)
			}
			if !setsIntersect(candidateFiles, makeSet(prFiles)) {
				continue
			}

			return &PRSummary{
				Number:  pr.GetNumber(),
				Title:   pr.GetTitle(),
				State:   pr.GetState(),
				Author:  pr.GetUser().GetLogin(),
				URL:     pr.GetHTMLURL(),
				BaseRef: pr.GetBase().GetRef(),
				HeadRef: pr.GetHead().GetRef(),
				Body:    pr.GetBody(),
			}, nil
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	return nil, nil
}

// FindOpenPullRequestByHead returns the open pull request whose head is the
// given branch, or nil when the branch has none. A branch carries at most one
// open PR, so the first match is the answer. It is how a follow-up change is
// routed onto a PR that already exists instead of opening another one.
func (c *Client) FindOpenPullRequestByHead(ctx context.Context, owner, repo, branch string) (*PRSummary, error) {
	opts := &gh.PullRequestListOptions{
		State:       PRStateOpen,
		Head:        owner + ":" + branch,
		ListOptions: gh.ListOptions{PerPage: 10},
	}
	prs, _, err := c.api.PullRequests.List(ctx, owner, repo, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to list open PRs for head %s: %w", branch, err)
	}
	for _, pr := range prs {
		if pr.GetHead().GetRef() != branch {
			continue
		}
		return &PRSummary{
			Number:  pr.GetNumber(),
			Title:   pr.GetTitle(),
			State:   pr.GetState(),
			Author:  pr.GetUser().GetLogin(),
			URL:     pr.GetHTMLURL(),
			BaseRef: pr.GetBase().GetRef(),
			HeadRef: pr.GetHead().GetRef(),
			Body:    pr.GetBody(),
		}, nil
	}
	return nil, nil
}

// FindOpenPullRequestByTitle scans open PRs (paginated) and returns a matching
// PR if one already exists on the same base branch with a normalized-equal
// title. This is used as a duplicate guard before creating a new PR.
func (c *Client) FindOpenPullRequestByTitle(ctx context.Context, owner, repo, baseBranch, title string) (*PRSummary, error) {
	return c.FindSimilarOpenPullRequest(ctx, owner, repo, baseBranch, PRDuplicateCandidate{Title: title})
}

func (c *Client) listPullRequestFiles(ctx context.Context, owner, repo string, number int) ([]string, error) {
	var files []string
	opts := &gh.ListOptions{PerPage: 100}
	for {
		page, resp, err := c.api.PullRequests.ListFiles(ctx, owner, repo, number, opts)
		if err != nil {
			return nil, err
		}
		for _, f := range page {
			if name := strings.TrimSpace(f.GetFilename()); name != "" {
				files = append(files, name)
			}
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return files, nil
}

func extractJiraKeys(s string) map[string]struct{} {
	out := make(map[string]struct{})
	tokens := strings.FieldsFunc(s, func(r rune) bool {
		return r != '-' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, token := range tokens {
		if jiraKeyPattern.MatchString(token) {
			out[token] = struct{}{}
		}
	}
	return out
}

func makeSet(items []string) map[string]struct{} {
	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		normalized := strings.TrimSpace(item)
		if normalized == "" {
			continue
		}
		out[normalized] = struct{}{}
	}
	return out
}

func setsIntersect(a, b map[string]struct{}) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	for k := range a {
		if _, ok := b[k]; ok {
			return true
		}
	}
	return false
}

func normalizePRTitle(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

// maxSearchPages bounds code-search pagination. The search API serves at most
// 1000 results, which is 10 pages at PerPage=100; the cap makes that a local
// invariant rather than a property we trust the remote NextPage to respect.
const maxSearchPages = 10

// searchRateLimitRetries is the number of extra attempts a single search page
// gets after a rate-limit rejection. The code-search endpoint has its own
// low per-minute quota plus a secondary abuse limit, and a workflow tick that
// searches for a dozen symbols in a row trips it routinely. Without a retry
// the rejection reaches the model as an error on an otherwise-valid query,
// which reads as "this code does not exist" — the wrong conclusion entirely.
const searchRateLimitRetries = 3

// searchRateLimitDelay is the fallback wait when a rate-limit error carries no
// usable reset time of its own.
const searchRateLimitDelay = 10 * time.Second

// searchRateLimitWait returns how long to wait before retrying a rate-limited
// search request, and whether the error is a rate limit at all. GitHub reports
// the two limits differently: the primary one as a RateLimitError carrying a
// reset timestamp, the secondary one as an AbuseRateLimitError carrying a
// retry-after duration.
func searchRateLimitWait(err error) (time.Duration, bool) {
	var abuse *gh.AbuseRateLimitError
	if errors.As(err, &abuse) {
		if abuse.RetryAfter != nil && *abuse.RetryAfter > 0 {
			return *abuse.RetryAfter, true
		}
		return searchRateLimitDelay, true
	}
	var rl *gh.RateLimitError
	if errors.As(err, &rl) {
		if d := time.Until(rl.Rate.Reset.Time); d > 0 {
			return d, true
		}
		return searchRateLimitDelay, true
	}
	return 0, false
}

// searchCodePage fetches one page of code-search results, retrying on the
// endpoint's rate limits. Waits longer than searchRateLimitCeiling are not
// slept through — the caller is inside a request with its own deadline, so a
// multi-minute quota reset is surfaced as an error instead.
func (c *Client) searchCodePage(ctx context.Context, q string, opts *gh.SearchOptions) (*gh.CodeSearchResult, *gh.Response, error) {
	const searchRateLimitCeiling = 60 * time.Second

	var lastErr error
	for attempt := 0; attempt <= searchRateLimitRetries; attempt++ {
		results, resp, err := c.api.Search.Code(ctx, q, opts)
		if err == nil {
			return results, resp, nil
		}
		lastErr = err

		wait, isRateLimit := searchRateLimitWait(err)
		if !isRateLimit || wait > searchRateLimitCeiling || attempt == searchRateLimitRetries {
			return nil, resp, err
		}
		logger.Warn("code search is rate limited, waiting", logs.AttemptAttr(attempt+1), logs.LimitAttr(searchRateLimitRetries), logs.DelayAttr(wait), logs.ErrAttr(err))
		select {
		case <-ctx.Done():
			return nil, resp, ctx.Err()
		case <-time.After(wait):
		}
	}
	return nil, nil, lastErr
}

// SearchCode searches for code content in a repository using the GitHub code search API.
// Paginates through all results (up to GitHub's 1000-result limit) and requests text-match fragments.
func (c *Client) SearchCode(ctx context.Context, owner, repo, query string) ([]CodeSearchResult, error) {
	q := fmt.Sprintf("%s repo:%s/%s", query, owner, repo)

	var allMatches []CodeSearchResult
	opts := &gh.SearchOptions{
		TextMatch:   true,
		ListOptions: gh.ListOptions{PerPage: 100},
	}

	for page := 0; page < maxSearchPages; page++ {
		results, resp, err := c.searchCodePage(ctx, q, opts)
		if err != nil {
			// If we already have some results and hit a secondary rate limit, return what we have.
			if len(allMatches) > 0 {
				break
			}
			return nil, fmt.Errorf("failed to search code: %w", err)
		}

		for _, r := range results.CodeResults {
			match := CodeSearchResult{
				File: r.GetPath(),
				Repo: r.GetRepository().GetFullName(),
				URL:  r.GetHTMLURL(),
			}
			for _, frag := range r.TextMatches {
				match.Fragments = append(match.Fragments, frag.GetFragment())
			}
			allMatches = append(allMatches, match)
		}

		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	return allMatches, nil
}

// SearchCodeOrg searches for code content across all repositories in a GitHub
// organization. This is much more efficient than calling SearchCode per-repo
// when the user wants to find usages across the entire org.
// Paginates through all results (up to GitHub's 1000-result limit) and requests text-match fragments.
func (c *Client) SearchCodeOrg(ctx context.Context, org, query string) ([]CodeSearchResult, error) {
	q := fmt.Sprintf("%s org:%s", query, org)

	var allMatches []CodeSearchResult
	opts := &gh.SearchOptions{
		TextMatch:   true,
		ListOptions: gh.ListOptions{PerPage: 100},
	}

	for page := 0; page < maxSearchPages; page++ {
		results, resp, err := c.searchCodePage(ctx, q, opts)
		if err != nil {
			if len(allMatches) > 0 {
				break
			}
			return nil, fmt.Errorf("failed to search code in org: %w", err)
		}

		for _, r := range results.CodeResults {
			match := CodeSearchResult{
				File: r.GetPath(),
				Repo: r.GetRepository().GetFullName(),
				URL:  r.GetHTMLURL(),
			}
			for _, frag := range r.TextMatches {
				match.Fragments = append(match.Fragments, frag.GetFragment())
			}
			allMatches = append(allMatches, match)
		}

		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	return allMatches, nil
}

// CodeSearchResult represents a single code search hit.
type CodeSearchResult struct {
	File      string
	Repo      string
	URL       string
	Fragments []string
}

func ParseWorkflowRunURL(rawURL string) (owner, repo string, runID int64, err error) {
	matches := workflowRunURLPattern.FindStringSubmatch(rawURL)
	if len(matches) != 4 {
		return "", "", 0, fmt.Errorf("not a valid GitHub Actions workflow run URL: %s", rawURL)
	}
	runID, err = strconv.ParseInt(matches[3], 10, 64)
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid run ID in URL: %w", err)
	}
	return matches[1], matches[2], runID, nil
}

type WorkflowRunSummary struct {
	RunID       int64
	Name        string
	Status      string
	Conclusion  string
	URL         string
	Jobs        []WorkflowJobSummary
	Annotations []WorkflowAnnotation
}

type WorkflowJobSummary struct {
	Name       string
	Status     string
	Conclusion string
	Steps      []WorkflowStepSummary
	LogContent string // Populated for failed jobs only.
}

type WorkflowStepSummary struct {
	Name       string
	Status     string
	Conclusion string
}

type WorkflowAnnotation struct {
	JobName string
	Level   string
	Message string
	Title   string
}

func (c *Client) GetWorkflowRunSummary(ctx context.Context, owner, repo string, runID int64) (*WorkflowRunSummary, error) {
	run, _, err := c.api.Actions.GetWorkflowRunByID(ctx, owner, repo, runID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workflow run %d: %w", runID, err)
	}

	summary := &WorkflowRunSummary{
		RunID:      runID,
		Name:       run.GetName(),
		Status:     run.GetStatus(),
		Conclusion: run.GetConclusion(),
		URL:        run.GetHTMLURL(),
	}

	jobs, err := c.listRunJobs(ctx, owner, repo, runID)
	if err != nil {
		return summary, err
	}

	details := c.jobDetails(ctx, owner, repo, jobs)
	for i, job := range jobs {
		js := WorkflowJobSummary{
			Name:       job.GetName(),
			Status:     job.GetStatus(),
			Conclusion: job.GetConclusion(),
			LogContent: details[i].log,
		}
		for _, step := range job.Steps {
			js.Steps = append(js.Steps, WorkflowStepSummary{
				Name:       step.GetName(),
				Status:     step.GetStatus(),
				Conclusion: step.GetConclusion(),
			})
		}
		summary.Jobs = append(summary.Jobs, js)
		for _, ann := range details[i].annotations {
			summary.Annotations = append(summary.Annotations, WorkflowAnnotation{
				JobName: job.GetName(),
				Level:   ann.GetAnnotationLevel(),
				Message: ann.GetMessage(),
				Title:   ann.GetTitle(),
			})
		}
	}

	return summary, nil
}

type jobDetail struct {
	log         string // failed jobs only
	annotations []*gh.CheckRunAnnotation
}

func (c *Client) jobDetails(ctx context.Context, owner, repo string, jobs []*gh.WorkflowJob) []jobDetail {
	details := make([]jobDetail, len(jobs))
	safego.Each("github: workflow job annotations", len(jobs), bulkConcurrency, func(i int) {
		if id := parseCheckRunID(jobs[i].GetCheckRunURL()); id != 0 {
			details[i].annotations, _, _ = c.api.Checks.ListCheckRunAnnotations(ctx, owner, repo, id, nil)
		}
	})
	safego.Each("github: workflow job log", len(jobs), jobLogsAtOnce, func(i int) {
		if jobs[i].GetConclusion() == "failure" {
			details[i].log, _ = c.getJobLogs(ctx, owner, repo, jobs[i].GetID())
		}
	})
	return details
}

func parseCheckRunID(checkRunURL string) int64 {
	if checkRunURL == "" {
		return 0
	}
	parts := strings.Split(checkRunURL, "/")
	if len(parts) == 0 {
		return 0
	}
	id, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil {
		return 0
	}
	return id
}

const (
	maxJobLogSize     = 16000
	maxJobLogDownload = 32 << 20
	jobLogsAtOnce     = 2 // each may hold maxJobLogDownload several times over in memory
)

// getJobLogs downloads the plain-text log for a specific job run.
// logDownloadClient fetches the signed log URLs the Actions API redirects to.
var logDownloadClient = &http.Client{Timeout: 60 * time.Second}

func (c *Client) getJobLogs(ctx context.Context, owner, repo string, jobID int64) (string, error) {
	raw, err := c.downloadJobLog(ctx, owner, repo, jobID)
	if err != nil {
		return "", err
	}
	return trimJobLog(raw, maxJobLogSize), nil
}

func (c *Client) downloadJobLog(ctx context.Context, owner, repo string, jobID int64) (string, error) {
	logURL, _, err := c.api.Actions.GetWorkflowJobLogs(ctx, owner, repo, jobID, 2)
	if err != nil {
		return "", fmt.Errorf("failed to get log URL for job %d: %w", jobID, err)
	}

	// The redirect target is a short-lived signed URL. Use the caller's context
	// and a bounded client so a stalled download cannot outlive the request.
	logReq, err := http.NewRequestWithContext(ctx, http.MethodGet, logURL.String(), nil)
	if err != nil {
		return "", fmt.Errorf("failed to build job log request: %w", err)
	}
	resp, err := logDownloadClient.Do(logReq)
	if err != nil {
		return "", fmt.Errorf("failed to download job logs: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJobLogDownload))
	if err != nil {
		return "", fmt.Errorf("failed to read job logs: %w", err)
	}
	return string(body), nil
}

// trimJobLog strips per-line timestamps and, when the log is longer than
// limit, keeps the tail plus a window around the first ##[error] marker so the
// failing step's output survives even when post-job steps follow it.
func trimJobLog(content string, limit int) string {
	content = cleanJobLog(content)
	if len(content) <= limit {
		return content
	}
	tailStart := len(content) - limit
	errAt := strings.Index(content, "##[error]")
	if errAt < 0 || errAt >= tailStart {
		return "... (log truncated, showing last portion) ...\n" + content[tailStart:]
	}
	winStart := lineStart(content, max(0, errAt-limit/4))
	winEnd := min(tailStart, winStart+limit/2)
	tailStart = len(content) - (limit - (winEnd - winStart))
	if tailStart <= winEnd {
		return "... (log truncated) ...\n" + content[winStart:]
	}
	return "... (log truncated) ...\n" + content[winStart:winEnd] +
		"\n... (skipped) ...\n" + content[lineStart(content, tailStart):]
}

func lineStart(s string, at int) int {
	if i := strings.LastIndexByte(s[:at], '\n'); i >= 0 {
		return i + 1
	}
	return 0
}

func FormatWorkflowRunSummary(s *WorkflowRunSummary) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Workflow Run: %s (ID: %d)\n", s.Name, s.RunID)
	fmt.Fprintf(&sb, "Status: %s | Conclusion: %s\n", s.Status, s.Conclusion)
	fmt.Fprintf(&sb, "URL: %s\n\n", s.URL)

	for _, job := range s.Jobs {
		icon := "+"
		if job.Conclusion == "failure" {
			icon = "X"
		}
		fmt.Fprintf(&sb, "[%s] Job: %s (%s)\n", icon, job.Name, job.Conclusion)
		for _, step := range job.Steps {
			stepIcon := " "
			switch step.Conclusion {
			case "failure":
				stepIcon = "X"
			case "success":
				stepIcon = "+"
			}
			fmt.Fprintf(&sb, "  [%s] %s (%s)\n", stepIcon, step.Name, step.Conclusion)
		}
		sb.WriteString("\n")
	}

	if len(s.Annotations) > 0 {
		sb.WriteString("Annotations:\n")
		for _, ann := range s.Annotations {
			level := strings.ToUpper(ann.Level)
			fmt.Fprintf(&sb, "  [%s] %s\n", level, ann.JobName)
			if ann.Title != "" {
				fmt.Fprintf(&sb, "    Title: %s\n", ann.Title)
			}
			fmt.Fprintf(&sb, "    Message: %s\n", ann.Message)
		}
	}

	for _, job := range s.Jobs {
		if job.LogContent != "" {
			fmt.Fprintf(&sb, "\n--- Logs for failed job '%s' ---\n%s\n", job.Name, job.LogContent)
		}
	}

	return sb.String()
}

// RerunFailedJobs re-runs only the failed jobs (and their dependents) in a workflow run.
func (c *Client) RerunFailedJobs(ctx context.Context, owner, repo string, runID int64) error {
	_, err := c.api.Actions.RerunFailedJobsByID(ctx, owner, repo, runID)
	if err != nil {
		return fmt.Errorf("failed to rerun failed jobs for run %d: %w", runID, err)
	}
	return nil
}

// RerunWorkflow re-runs an entire workflow run (all jobs).
func (c *Client) RerunWorkflow(ctx context.Context, owner, repo string, runID int64) error {
	_, err := c.api.Actions.RerunWorkflowByID(ctx, owner, repo, runID)
	if err != nil {
		return fmt.Errorf("failed to rerun workflow run %d: %w", runID, err)
	}
	return nil
}

// maxPRSearchResults bounds a single SearchPullRequests call. A ticket-key
// query matches a handful of PRs; anything past this is a query too broad to
// answer the "has this work already been attempted?" question it exists for.
const maxPRSearchResults = 50

// SearchPullRequests finds pull requests across every repository in an
// organization whose title or body matches text, newest-updated first.
//
// This exists because the per-repo ListPullRequests path cannot answer the
// question callers actually have — "is there already a PR for this work item?".
// That question is org-wide (the code for one item may live in any repo) and
// unbounded in time (an attempt from weeks ago still counts), whereas a
// per-repo listing has to guess the repo up front and only sees a recent
// window of it. It also matches on body text, which a listing does not carry.
func (c *Client) SearchPullRequests(ctx context.Context, org, text, state string) ([]PRSummary, error) {
	q := fmt.Sprintf("%s type:pr org:%s", text, org)
	switch state {
	case PRStateOpen, PRStateClosed:
		q += " state:" + state
	case "merged":
		q += " is:merged"
	}

	opts := &gh.SearchOptions{
		Sort:        "updated",
		Order:       "desc",
		ListOptions: gh.ListOptions{PerPage: 100},
	}
	results, _, err := c.api.Search.Issues(ctx, q, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to search pull requests: %w", err)
	}

	summaries := make([]PRSummary, 0, len(results.Issues))
	for _, issue := range results.Issues {
		if len(summaries) >= maxPRSearchResults {
			break
		}
		owner, repo, number, err := ParsePRURL(issue.GetHTMLURL())
		if err != nil {
			continue
		}
		summaries = append(summaries, PRSummary{
			Number: number,
			Title:  issue.GetTitle(),
			State:  issue.GetState(),
			// The issue-search representation of a PR reports merged-ness only
			// through the nested pull_request object's merged_at.
			Merged: issue.PullRequestLinks != nil && !issue.PullRequestLinks.GetMergedAt().IsZero(),
			Author: issue.GetUser().GetLogin(),
			URL:    issue.GetHTMLURL(),
			Body:   issue.GetBody(),
			Repo:   fmt.Sprintf("%s/%s", owner, repo),
		})
	}
	return summaries, nil
}
