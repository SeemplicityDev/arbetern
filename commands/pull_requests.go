package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/llm"
)

const githubAttachments = "Each is listed under the text with a link to it in arbetern's console, which opens for people signed in there; a public repository takes none."

const pullRequestParams = `"repo":{"type":"string","description":"Repository name (without owner)"},
	"number":{"type":"integer","description":"Pull request number"},
	"url":{"type":"string","description":"Full GitHub PR URL (alternative to repo+number)."}`

type pullRequestArgs struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

type pullRequestRef struct {
	owner, repo string
	number      int
}

func (r pullRequestRef) String() string {
	return fmt.Sprintf("PR #%d in %s/%s", r.number, r.owner, r.repo)
}

func reviewFollowUpTools() []llm.Tool {
	return []llm.Tool{
		functionTool(ToolGetPullRequestComments,
			"Read the comments on a GitHub pull request: conversation comments, reviews and inline review comments, from people and from bots such as AI reviewers and CI. Returns each one's author, kind, date, URL and body, newest first; an inline comment also shows its thread's id, which reply_to_review_comment and resolve_review_threads take, and whether the thread is open or resolved. Pass author to read a single account's comments, such as a review bot's summary.",
			`{"type":"object","properties":{`+pullRequestParams+`,
				"author":{"type":"string","description":"Optional GitHub login whose comments and reviews to keep, e.g. 'github-actions[bot]'. A bot matches with or without its [bot] suffix."},
				"unresolved_only":{"type":"boolean","description":"Default false. true keeps only the inline comments whose thread nobody has resolved, the ones still waiting for an answer or a fix."},
				"max_chars":{"type":"integer","description":"Most characters shown of each body (default 3000). A longer body is cut and marked with its full length; ask again with a larger value to read more of it."}
			},"required":[]}`),
		functionTool(ToolReplyToReviewComment,
			"Answer an inline review comment on a pull request in its own thread: what was changed for it and in which commit, or why nothing was. Push a change before you report it. A review's summary and a conversation comment have no thread; answer those with comment_on_pull_request.",
			`{"type":"object","properties":{`+pullRequestParams+`,
				"thread_id":{"type":"integer","description":"The comment's thread id, as get_pull_request_comments shows it."},
				"body":{"type":"string","description":"The reply, in GitHub Markdown"},
				`+attachmentsParam(githubAttachments)+`
			},"required":["thread_id","body"]}`),
		functionTool(ToolResolveReviewThreads,
			"Mark inline review threads of a pull request as resolved, once what each asks for is fixed and pushed, or answered in the thread. Only threads a bot started, such as an AI reviewer, are resolved; a thread a person started stays open for that person.",
			`{"type":"object","properties":{`+pullRequestParams+`,
				"thread_ids":{"type":"array","minItems":1,"maxItems":100,"items":{"type":"integer"},"description":"The threads' ids, as get_pull_request_comments shows them."}
			},"required":["thread_ids"]}`),
		functionTool(ToolUpdatePullRequest,
			"Change the title or the description of a pull request YOU opened, for example when a later push made them wrong. Pull requests anyone else opened are refused; post the corrected text on those with comment_on_pull_request.",
			`{"type":"object","properties":{`+pullRequestParams+`,
				"title":{"type":"string","description":"The new title. Omit it to keep the current one."},
				"body":{"type":"string","description":"The whole new description. It replaces the current one, so read all of that with get_pull_request and full_description: true first, and change only what is wrong. The line naming who asked is kept for you. Omit it to keep the current description."},
				`+attachmentsParam(githubAttachments+" They go under the new description, so pass body with them and leave an earlier list of them out of it.")+`
			},"required":[]}`),
	}
}

func (h *GeneralHandler) locatePullRequest(ctx context.Context, a pullRequestArgs) (pullRequestRef, string) {
	owner, err := h.ghClient.ResolveOwner(ctx)
	if err != nil {
		return pullRequestRef{}, fmt.Sprintf("Error resolving owner: %v", err)
	}
	if a.URL != "" {
		if owner, a.Repo, a.Number, err = github.ParsePRURL(a.URL); err != nil {
			return pullRequestRef{}, fmt.Sprintf("Error parsing PR URL: %v", err)
		}
	}
	if a.Repo == "" || a.Number <= 0 {
		return pullRequestRef{}, "Error: pass repo and number, or url."
	}
	return pullRequestRef{owner: owner, repo: a.Repo, number: a.Number}, ""
}

func (h *GeneralHandler) readPullRequestComments(ctx context.Context, channelID, userID, argsJSON string) string {
	args, errMsg := parseToolArgs[struct {
		pullRequestArgs
		Author         string `json:"author"`
		UnresolvedOnly bool   `json:"unresolved_only"`
		MaxChars       int    `json:"max_chars"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg
	}
	pr, errMsg := h.locatePullRequest(ctx, args.pullRequestArgs)
	if errMsg != "" {
		return errMsg
	}
	items, err := h.ghClient.PullRequestComments(ctx, pr.owner, pr.repo, pr.number)
	if err != nil {
		return fmt.Sprintf("Error reading PR comments: %v", err)
	}
	callLogger(userID, channelID).Info("read the comments and reviews of a pull request", logs.CountAttr(len(items)), logs.RepoAttr(pr.owner, pr.repo), logs.PullRequestAttr(pr.number))
	var threads []github.ReviewThread
	note := ""
	if slices.ContainsFunc(items, func(it github.DiscussionItem) bool { return it.Thread() != 0 }) {
		threads, err = h.ghClient.ReviewThreads(ctx, pr.owner, pr.repo, pr.number)
		switch {
		case err != nil && args.UnresolvedOnly:
			return fmt.Sprintf("Error reading which review threads are resolved: %v", err)
		case err != nil:
			note = fmt.Sprintf("Which review threads are resolved could not be read: %v\n\n", err)
		}
	}
	if args.UnresolvedOnly {
		if items = github.InOpenThreads(items, threads); len(items) == 0 {
			return fmt.Sprintf("No open review threads on %s.", pr)
		}
	}
	author := strings.TrimPrefix(strings.TrimSpace(args.Author), "@")
	return note + github.FormatPRComments(fmt.Sprintf("%s/%s#%d", pr.owner, pr.repo, pr.number), items, threads, author, args.MaxChars)
}

func (h *GeneralHandler) replyToReviewComment(ctx context.Context, channelID, userID, argsJSON string) string {
	args, errMsg := parseToolArgs[struct {
		pullRequestArgs
		ThreadID    flexInt  `json:"thread_id"`
		Body        string   `json:"body"`
		Attachments []string `json:"attachments"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg
	}
	body := strings.TrimSpace(args.Body)
	if args.ThreadID <= 0 || body == "" {
		return "Error: thread_id and body are required; get_pull_request_comments shows the thread id of each inline comment."
	}
	pr, errMsg := h.locatePullRequest(ctx, args.pullRequestArgs)
	if errMsg != "" {
		return errMsg
	}
	files, errMsg := h.repoAttachments(ctx, pr.owner, pr.repo, args.Attachments)
	if errMsg != "" {
		return errMsg
	}
	url, err := h.ghClient.ReplyToReviewComment(ctx, pr.owner, pr.repo, pr.number, int64(args.ThreadID), github.SignComment(body+files, h.repoMark(ctx, pr.owner, pr.repo, userID)))
	if err != nil {
		return fmt.Sprintf("Error replying in thread %d of %s: %v", args.ThreadID, pr, err)
	}
	callLogger(userID, channelID).Info("replied in a review thread", reviewThreadAttr(int64(args.ThreadID)), logs.RepoAttr(pr.owner, pr.repo), logs.PullRequestAttr(pr.number))
	return fmt.Sprintf("Reply posted in thread %d of %s: %s", args.ThreadID, pr, url)
}

func (h *GeneralHandler) resolveReviewThreads(ctx context.Context, channelID, userID, argsJSON string) string {
	args, errMsg := parseToolArgs[struct {
		pullRequestArgs
		ThreadIDs []flexInt `json:"thread_ids"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg
	}
	if len(args.ThreadIDs) == 0 {
		return "Error: thread_ids is empty; get_pull_request_comments shows the thread id of each inline comment."
	}
	pr, errMsg := h.locatePullRequest(ctx, args.pullRequestArgs)
	if errMsg != "" {
		return errMsg
	}
	threads, err := h.ghClient.ReviewThreads(ctx, pr.owner, pr.repo, pr.number)
	if err != nil {
		return fmt.Sprintf("Error reading the review threads of %s: %v", pr, err)
	}
	byID := make(map[int64]github.ReviewThread, len(threads))
	for _, t := range threads {
		byID[t.ID] = t
	}
	var settled []int64
	var left []string
	for _, id := range args.ThreadIDs {
		t, ok := byID[int64(id)]
		switch {
		case !ok:
			left = append(left, fmt.Sprintf("%d: not a review thread of this pull request", id))
		case t.Resolved:
			left = append(left, fmt.Sprintf("%d: already resolved", id))
		case !t.Bot:
			left = append(left, fmt.Sprintf("%d: %s started it and resolves it", id, cmp.Or(t.Author, "a person")))
		default:
			settled = append(settled, t.ID)
		}
	}
	resolved, err := h.ghClient.ResolveReviewThreads(ctx, pr.owner, pr.repo, pr.number, settled)
	if err != nil {
		return fmt.Sprintf("Error resolving review threads of %s (%d of %d done): %v", pr, resolved, len(settled), err)
	}
	callLogger(userID, channelID).Info("resolved review threads", succeededAttr(resolved), logs.CountAttr(len(args.ThreadIDs)), logs.RepoAttr(pr.owner, pr.repo), logs.PullRequestAttr(pr.number))
	out := fmt.Sprintf("Review threads resolved on %s: %d.", pr, resolved)
	if len(left) > 0 {
		out += "\nLeft as they were:\n- " + strings.Join(left, "\n- ")
	}
	return out
}

func (h *GeneralHandler) updatePullRequest(ctx context.Context, channelID, userID, argsJSON string) string {
	args, errMsg := parseToolArgs[struct {
		pullRequestArgs
		Title       string   `json:"title"`
		Body        string   `json:"body"`
		Attachments []string `json:"attachments"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg
	}
	title, body := strings.TrimSpace(args.Title), strings.TrimSpace(args.Body)
	if title == "" && body == "" {
		return "Error: pass title, body or both."
	}
	if body == "" && len(args.Attachments) > 0 {
		return "Error: 'attachments' are listed under the new description, so pass body with them."
	}
	ref, errMsg := h.locatePullRequest(ctx, args.pullRequestArgs)
	if errMsg != "" {
		return errMsg
	}
	files, errMsg := h.repoAttachments(ctx, ref.owner, ref.repo, args.Attachments)
	if errMsg != "" {
		return errMsg
	}
	body += files
	pr, err := h.ghClient.GetPullRequestRefs(ctx, ref.owner, ref.repo, ref.number)
	if err != nil {
		return fmt.Sprintf("Error reading %s: %v", ref, err)
	}
	own, err := h.ghClient.OpenedBySelf(ctx, pr.Author, pr.Body)
	if err != nil {
		return fmt.Sprintf("Error checking who opened %s: %v", ref, err)
	}
	if !own {
		return fmt.Sprintf("Error: %s (author %s) was not opened by you, so it was left as it is. Only pull requests you opened, whose description carries your marker, can be edited; post the corrected text with comment_on_pull_request.", ref, pr.Author)
	}
	opened := github.ParseMark(pr.Body)
	if opened.Source == origin.Project {
		return fmt.Sprintf("Error: %s belongs to a project, which keeps its title and description itself, so it was left as it is. A person can ask for the change in a comment on the pull request; a project session passes it to report_outcome.", ref)
	}
	if body != "" {
		// A marker that records nothing reads as a request from Slack, as an unset source does.
		if opened.IsZero() {
			opened.Source = origin.Slack
		}
		opened.Console = h.appURL
		body = github.Sign(body, h.ghClient.MarkFor(ctx, ref.owner, ref.repo, opened))
	}
	if err := h.ghClient.EditPullRequest(ctx, ref.owner, ref.repo, ref.number, title, body); err != nil {
		return fmt.Sprintf("Error updating %s: %v", ref, err)
	}
	callLogger(userID, channelID).Info("updated a pull request", logs.RepoAttr(ref.owner, ref.repo), logs.PullRequestAttr(ref.number), titleChangedAttr(title != ""), descriptionChangedAttr(body != ""))
	changed := "title and description"
	switch {
	case body == "":
		changed = "title"
	case title == "":
		changed = "description"
	}
	return fmt.Sprintf("Updated the %s of %s: %s", changed, ref, pr.URL)
}

func pullRequestTools() []llm.Tool {
	return []llm.Tool{
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolOpenPullRequest,
				Description: "Open a pull request for a branch you have already pushed. It creates no commits and no branches: commit and push from the checkout first. When the branch already has an open pull request, that one is returned and no second one is opened.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"head":{"type":"string","description":"The pushed branch that holds the change"},
						"base":{"type":"string","description":"Branch to merge into. Defaults to the repository's default branch."},
						"title":{"type":"string","description":"Pull request title"},
						"body":{"type":"string","description":"Description for the reviewer: what changed and why. A line naming who asked is added for you."},
						"draft":{"type":"boolean","description":"Open as a draft. Default false."},
						"labels":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"Labels for the pull request, by name, such as ones the person or the repository's conventions ask for. Each must already exist in the repository; none is created."},
						` + attachmentsParam(githubAttachments) + `
					},
					"required":["repo","head","title"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolCommentOnPullRequest,
				Description: "Post a comment in a pull request's conversation, for example to answer a reviewer or to report what a later push changed. It does not comment on a line of the diff.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"number":{"type":"integer","description":"Pull request number"},
						"url":{"type":"string","description":"Full GitHub PR URL (alternative to repo+number)."},
						"body":{"type":"string","description":"The comment, in GitHub Markdown"},
						` + attachmentsParam(githubAttachments) + `
					},
					"required":["body"]
				}`),
			},
		},
	}
}
