package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/llm"
)

// maxFileContentLen is the character limit for file content returned by the
// get_file_content tool. Files longer than this are truncated with a warning.
const maxFileContentLen = 32000

func (h *GeneralHandler) githubTools() []llm.Tool {
	tools := []llm.Tool{
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListOrgRepos,
				Description: "List all repositories in the GitHub organization that the bot has access to. Use ONLY when the user explicitly asks to list/discover repos, or when no repository was provided and repo discovery is required.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListUserRepos,
				Description: "List all repositories the bot's GitHub credentials can access. Use ONLY when the user explicitly asks to list/discover repos, or when no repository was provided and repo discovery is required.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListRepoTeams,
				Description: "List the GitHub teams that have direct access to a repository, with each team's permission level (admin, maintain, push, triage, or pull). This mirrors Settings → Collaborators and teams → Direct access in the GitHub UI. Use this to answer 'who can trigger / merge / admin <repo>'. Requires read:org on the bot's token, or the Administration read permission on its GitHub App, plus access to the repo; a 403 from GitHub usually means that permission is missing or the repo is private to another team. For more than ~3 repos, prefer `list_repo_teams_bulk` instead (parallel fetch).",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"}
					},
					"required":["repo"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListRepoTeamsBulk,
				Description: "Parallel version of list_repo_teams. Pass an array of repo names (without owner); GitHub is queried with up to 8 concurrent requests and a single combined response is returned. Per-repo errors (404 for missing-admin, etc.) are reported inline alongside the successful entries — they do NOT abort the whole call. Use this whenever you need teams for more than a handful of repos at once; calling list_repo_teams in a loop is strictly slower.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repos":{"type":"array","items":{"type":"string"},"description":"List of repository names (without owner). Duplicates are deduplicated server-side."}
					},
					"required":["repos"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetFilesBulk,
				Description: "Parallel version of get_file_content. Pass an array of {repo, path, branch?} specs; GitHub is queried with up to 8 concurrent requests and a single combined response is returned. Per-file errors are reported inline alongside the successful entries — they do NOT abort the whole call. Use this whenever you need more than a handful of files at once; calling get_file_content in a loop is strictly slower. Each file is independently truncated to 32000 chars.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"files":{
							"type":"array",
							"description":"List of files to fetch.",
							"items":{
								"type":"object",
								"properties":{
									"repo":{"type":"string","description":"Repository name (without owner)"},
									"path":{"type":"string","description":"File path within the repo"},
									"branch":{"type":"string","description":"Optional branch, tag or commit SHA (default: the repo's default branch)"}
								},
								"required":["repo","path"]
							}
						}
					},
					"required":["files"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetFileContent,
				Description: "Read the content of a file from a GitHub repository. A whole-file read is truncated at 32000 chars, so when you already know roughly WHERE in the file to look — a stack-trace frame, a 'file.py:235' reference, a symbol you located with search_code — pass start_line/end_line to read that window instead. The window is padded with surrounding context and line-numbered, and it reaches regions past the truncation cut that a whole-file read cannot show.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"path":{"type":"string","description":"File path within the repository"},
						"branch":{"type":"string","description":"A branch, a tag or a commit SHA (optional, uses the default branch if empty)"},
						"start_line":{"type":"integer","description":"Optional 1-indexed first line to return. When set, only this window is returned (padded with ~30 lines of context on each side and line-numbered) instead of the file head. Use this for a cited line number; a stale line number is clamped, not rejected."},
						"end_line":{"type":"integer","description":"Optional 1-indexed last line to return (inclusive). Defaults to start_line when omitted. The returned window is capped at 800 lines."}
					},
					"required":["repo","path"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetRepoDefaultBranch,
				Description: "Get the default branch name of a repository.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"}
					},
					"required":["repo"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetAuthenticatedUser,
				Description: "Get the GitHub username of the authenticated bot user.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolResolveOwner,
				Description: "Resolve the GitHub organization or user that owns repositories.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSearchFiles,
				Description: "Search for files in a repository by name or path pattern. Returns all file paths containing the search term. Use this FIRST when looking for a specific file — it is much faster than navigating directories one by one.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"pattern":{"type":"string","description":"Search term to match against file paths (case-insensitive, e.g. 'services.yaml' or 'amplify/main.tf')"},
						"branch":{"type":"string","description":"Branch name (optional, uses default branch if empty)"}
					},
					"required":["repo","pattern"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListDirectory,
				Description: "List the files and subdirectories at a path in a GitHub repository. Use this when get_file_content fails because a path is a directory, or when you need to discover what files exist under a path.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"path":{"type":"string","description":"Directory path within the repository"},
						"branch":{"type":"string","description":"Branch name (optional, uses default branch if empty)"}
					},
					"required":["repo","path"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolCommitFiles,
				Description: "Commit a complete change to a GitHub repository as ONE commit: every file it adds, edits or deletes, in a single call. Use it for any change that touches more than one file (a new chart or service with its templates and values, a feature and its config, one setting across several files): the pull request then opens with the whole change, so its checks run on finished work and reviewers see all of it at once. Read every file you will edit before the call; each old_content must be copied exactly from the current file. Without pr_number, pr_url or branch_name it opens a new pull request, or adds the commit to the one this session already opened in the repository. Pass pr_number or pr_url to add the commit to an open pull request (review feedback, a failing check); the same rules as modify_file decide which branch it lands on. Nothing is written when any change cannot be applied.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"changes":{"type":"array","minItems":1,"maxItems":100,"description":"Every file of the change, applied in order. Each item is exactly one of: a new file (path and content), an edit (path, old_content and new_content; several edits of one file apply one after another), or a deletion (path and delete: true).","items":{
							"type":"object",
							"properties":{
								"path":{"type":"string","description":"File path within the repository"},
								"content":{"type":"string","description":"Full content of a new file. The path must not exist yet."},
								"old_content":{"type":"string","description":"Exact text to replace in the current file, with 3-5 surrounding lines so it matches once"},
								"new_content":{"type":"string","description":"The text that replaces old_content"},
								"delete":{"type":"boolean","description":"true deletes the file at path"}
							},
							"required":["path"]
						}},
						"description":{"type":"string","description":"What the change does as a whole: the commit message, and the pull request title when pr_title is empty"},
						"pr_title":{"type":"string","description":"OPTIONAL pull request title, used verbatim. Only honoured when this call opens the pull request."},
						"pr_body":{"type":"string","description":"OPTIONAL Markdown body for the pull request: the ticket, what changed and why, how it was checked. Only honoured when this call opens the pull request."},
						"labels":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"OPTIONAL labels for the pull request, by name, such as ones the person or the repository's conventions ask for. Each must already exist in the repository; none is created. Only honoured when this call opens the pull request."},
						"pr_number":{"type":"integer","description":"OPTIONAL number of an open pull request this change belongs to, for every follow-up round on it. A pull request this conversation opened gets the commit on its branch; any other gets a new pull request into its branch. Leave empty to start a new pull request."},
						"pr_url":{"type":"string","description":"OPTIONAL URL of an open pull request (https://github.com/<owner>/<repo>/pull/<n>), instead of pr_number."},
						"branch_name":{"type":"string","description":"OPTIONAL head branch for the pull request. Leave empty to use this session's branch in the repository, or a new generated one. A new name opens a separate pull request for an independent change; an existing branch is committed onto only when this conversation created it."},
						"branch":{"type":"string","description":"BASE branch the pull request targets. LEAVE EMPTY in almost all cases: the repository's default branch is used."}
					},
					"required":["repo","changes","description"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolModifyFile,
				Description: "Modify a file in a GitHub repository using a safe find-and-replace approach. Provide the exact text to find (old_content) and the replacement text (new_content). The tool reads the FULL file from GitHub, performs the replacement, then commits the change and opens a PR for it. To change a pull request that is ALREADY open (review feedback, requested changes, a follow-up fix), pass pr_number or pr_url — when this conversation opened that PR the commit lands on its branch and NO new PR is opened; any other PR gets a new PR into it (see pr_number). It changes ONE file: a change that touches several files goes in ONE commit_files call, so its pull request opens complete. Later writes for the SAME repository that omit branch_name join this session's pull request there. To open a SEPARATE PR for an independent fix in the same repository, pass a distinct branch_name (with its own pr_title and pr_body); see branch_name. IMPORTANT: old_content must be an exact substring of the current file — include enough surrounding lines (3-5) will ensure a unique match. Only the matched section is replaced; the rest of the file is preserved.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"path":{"type":"string","description":"File path within the repository"},
						"old_content":{"type":"string","description":"The exact text in the current file to find and replace. Include 3-5 surrounding context lines to ensure a unique match."},
						"new_content":{"type":"string","description":"The replacement text that will replace old_content."},
						"description":{"type":"string","description":"Short description of what was changed (used as commit message and as the PR title when pr_title is not provided)"},
						"pr_body":{"type":"string","description":"OPTIONAL full Markdown body for the pull request. Use this to give reviewers real context (Jira/ticket link, summary of the change, testing notes, applicable skills). Only the call that OPENS a PR establishes its body — later calls that group into that same PR ignore pr_body. Pass a fresh pr_body on the first call of each new branch_name. When omitted, a short generic attribution line is used."},
						"pr_title":{"type":"string","description":"OPTIONAL full PR title. When provided, used VERBATIM as the PR title. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it. Pass a fresh pr_title on the first call of each new branch_name. Leave empty to use the description as the title."},
						"labels":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"OPTIONAL labels for the PR, by name, such as ones the person or the repository's conventions ask for. Each must already exist in the repository; none is created. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it."},
						"pr_number":{"type":"integer","description":"OPTIONAL number of an EXISTING open pull request this change belongs to. Use this for every follow-up round on a PR that is already open — review feedback, requested changes, CI fixes, 'also change X'. A PR this conversation opened gets the commit on its branch. Any other PR is never written to: the change goes on a new branch cut from its branch, with a new PR into it, and later writes naming the same PR join that new PR. The file is read from the PR's branch, so old_content must match the PR's current version of the file. Leave empty only when this change should start a NEW pull request."},
						"pr_url":{"type":"string","description":"OPTIONAL full URL of an existing open pull request (https://github.com/<owner>/<repo>/pull/<n>) — the same targeting as pr_number, for when you have the URL rather than the number. Pass only one of pr_number / pr_url. The PR must belong to the repo being changed and must still be open; who opened it decides where the change goes, as for pr_number."},
						"branch_name":{"type":"string","description":"OPTIONAL custom HEAD branch name for the PR (e.g. 'ENG-1234/fix-timeout'). This argument controls PR grouping. Omit it, or repeat the branch name of the MOST RECENT PR opened for this repo, to add this file to that PR. Pass a NEW distinct name to open a separate branch and PR instead — that is how you ship one PR per independent fix in a single repo. Each new branch is cut from the base branch, so separate fixes never stack on one another. Write all files of one fix consecutively before starting the next fix's branch. Leave empty on every call to use the platform's auto-generated unique branch name. Any valid git branch name works, including one the person or the repository's conventions ask for. A name that ALREADY exists on the remote is committed onto only when this conversation created that branch; any other existing branch is never written to: the change goes on a new branch cut from it, with a PR into it."},
						"branch":{"type":"string","description":"BASE branch the PR should be opened against (typically the repo's default branch — main/master). LEAVE EMPTY in almost all cases; the platform auto-resolves the default branch AND auto-generates a unique head branch per run. Only set this if you specifically need to target a long-lived non-default base like 'develop' or 'release/*'. Never pass a head branch from list_pull_requests or a prior PR — those are generated for one pull request each and will be ignored."}
					},
					"required":["repo","path","old_content","new_content","description"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolCreateFile,
				Description: "Create a NEW file in a GitHub repository. Use this when you need to add a file that does not yet exist (e.g. a new YAML config, a new workflow, a new script). The tool commits the new file and opens a PR for it; pass pr_number or pr_url to add the file to a pull request that is already open instead of opening another one. It adds ONE file: a change that adds or touches several files goes in ONE commit_files call, so its pull request opens complete. Later writes for the SAME repository that omit branch_name join this session's pull request there; pass a distinct branch_name to open a separate PR per independent fix (see branch_name). Do NOT use this for files that already exist — use modify_file instead. Do NOT use this with delete_file to rename or move a file — use move_file so the PR shows a rename.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"path":{"type":"string","description":"File path to create within the repository (e.g. 'maintenance/db-maintenance.yaml', '.github/workflows/db-maintenance.yml')"},
						"content":{"type":"string","description":"The full content of the new file."},
						"description":{"type":"string","description":"Short description of what was added (used as commit message and as the PR title when pr_title is not provided)"},
						"pr_body":{"type":"string","description":"OPTIONAL full Markdown body for the pull request. Use this to give reviewers real context (Jira/ticket link, summary, testing notes). Only the call that OPENS a PR establishes its body; later calls that group into that same PR ignore pr_body. Pass a fresh pr_body on the first call of each new branch_name."},
						"pr_title":{"type":"string","description":"OPTIONAL full PR title. When provided, used VERBATIM as the PR title. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it. Pass a fresh pr_title on the first call of each new branch_name. Leave empty to use the description as the title."},
						"labels":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"OPTIONAL labels for the PR, by name, such as ones the person or the repository's conventions ask for. Each must already exist in the repository; none is created. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it."},
						"pr_number":{"type":"integer","description":"OPTIONAL number of an EXISTING open pull request this change belongs to. Use this for every follow-up round on a PR that is already open — review feedback, requested changes, CI fixes, 'also change X'. A PR this conversation opened gets the commit on its branch. Any other PR is never written to: the change goes on a new branch cut from its branch, with a new PR into it, and later writes naming the same PR join that new PR. The file must not already exist on the PR's branch. Leave empty only when this change should start a NEW pull request."},
						"pr_url":{"type":"string","description":"OPTIONAL full URL of an existing open pull request (https://github.com/<owner>/<repo>/pull/<n>) — the same targeting as pr_number, for when you have the URL rather than the number. Pass only one of pr_number / pr_url. The PR must belong to the repo being changed and must still be open; who opened it decides where the change goes, as for pr_number."},
						"branch_name":{"type":"string","description":"OPTIONAL custom HEAD branch name for the PR. This argument controls PR grouping. Omit it, or repeat the branch name of the MOST RECENT PR opened for this repo, to add this file to that PR. Pass a NEW distinct name to open a separate branch and PR instead — that is how you ship one PR per independent fix in a single repo. Each new branch is cut from the base branch. Write all files of one fix consecutively before starting the next fix's branch. Leave empty on every call to use the platform's auto-generated unique branch name. Any valid git branch name works, including one the person or the repository's conventions ask for. A name that ALREADY exists on the remote is committed onto only when this conversation created that branch; any other existing branch is never written to: the change goes on a new branch cut from it, with a PR into it."},
						"branch":{"type":"string","description":"BASE branch the PR should target. LEAVE EMPTY in almost all cases — the platform resolves the repo default branch and auto-generates the head branch. Do not pass an existing PR head branch here."}
					},
					"required":["repo","path","content","description"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDeleteFile,
				Description: "Delete an EXISTING file from a GitHub repository. Use this when a file should be removed entirely (e.g. its content was merged into another file, or it is obsolete) — never empty a file with modify_file as a substitute for deleting it. The tool commits the deletion and opens a PR for it; pass pr_number or pr_url to delete the file on a pull request that is already open instead of opening another one. It deletes ONE file: a change that touches several files goes in ONE commit_files call. Later writes for the SAME repository that omit branch_name join this session's pull request there; pass a distinct branch_name to open a separate PR per independent fix (see branch_name). Only files can be deleted, not directories. To rename or move a file, use move_file instead of create_file + delete_file.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"path":{"type":"string","description":"Path of the file to delete within the repository"},
						"description":{"type":"string","description":"Short description of why the file is removed (used as commit message and as the PR title when pr_title is not provided)"},
						"pr_body":{"type":"string","description":"OPTIONAL full Markdown body for the pull request. Only the call that OPENS a PR establishes its body; later calls that group into that same PR ignore pr_body. Pass a fresh pr_body on the first call of each new branch_name."},
						"pr_title":{"type":"string","description":"OPTIONAL full PR title. When provided, used VERBATIM as the PR title. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it. Leave empty to use the description as the title."},
						"labels":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"OPTIONAL labels for the PR, by name, such as ones the person or the repository's conventions ask for. Each must already exist in the repository; none is created. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it."},
						"pr_number":{"type":"integer","description":"OPTIONAL number of an EXISTING open pull request this deletion belongs to. Use this for every follow-up round on a PR that is already open. A PR this conversation opened gets the commit on its branch. Any other PR is never written to: the change goes on a new branch cut from its branch, with a new PR into it, and later writes naming the same PR join that new PR. The file must exist on the PR's branch. Leave empty only when this change should start a NEW pull request."},
						"pr_url":{"type":"string","description":"OPTIONAL full URL of an existing open pull request (https://github.com/<owner>/<repo>/pull/<n>) — the same targeting as pr_number, for when you have the URL rather than the number. Pass only one of pr_number / pr_url. The PR must belong to the repo being changed and must still be open; who opened it decides where the change goes, as for pr_number."},
						"branch_name":{"type":"string","description":"OPTIONAL custom HEAD branch name for the PR. This argument controls PR grouping. Omit it, or repeat the branch name of the MOST RECENT PR opened for this repo, to add this deletion to that PR. Pass a NEW distinct name to open a separate branch and PR instead. Each new branch is cut from the base branch. Leave empty on every call to use the platform's auto-generated unique branch name. Any valid git branch name works. A name that ALREADY exists on the remote is committed onto only when this conversation created that branch; any other existing branch gets a new branch cut from it, with a PR into it."},
						"branch":{"type":"string","description":"BASE branch the PR should target. LEAVE EMPTY in almost all cases — the platform resolves the repo default branch and auto-generates the head branch. Do not pass an existing PR head branch here."}
					},
					"required":["repo","path","description"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolMoveFile,
				Description: "Rename or move an EXISTING file in a GitHub repository, like `git mv`. The file keeps its content and history and the PR shows it as renamed — ALWAYS use this for renames and moves instead of create_file + delete_file. To also change the content, call move_file first, then modify_file on the new path in the same PR. The tool commits the move and opens a PR for it; pass pr_number or pr_url to move the file on a pull request that is already open instead of opening another one. Later writes for the SAME repository that omit branch_name join this session's pull request there; pass a distinct branch_name to open a separate PR per independent fix (see branch_name). Only files can be moved, not directories, and new_path must not already exist.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"path":{"type":"string","description":"Current path of the file within the repository"},
						"new_path":{"type":"string","description":"New path for the file within the repository"},
						"description":{"type":"string","description":"Short description of the rename (used as commit message and as the PR title when pr_title is not provided)"},
						"pr_body":{"type":"string","description":"OPTIONAL full Markdown body for the pull request. Only the call that OPENS a PR establishes its body; later calls that group into that same PR ignore pr_body. Pass a fresh pr_body on the first call of each new branch_name."},
						"pr_title":{"type":"string","description":"OPTIONAL full PR title. When provided, used VERBATIM as the PR title. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it. Leave empty to use the description as the title."},
						"labels":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"OPTIONAL labels for the PR, by name, such as ones the person or the repository's conventions ask for. Each must already exist in the repository; none is created. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it."},
						"pr_number":{"type":"integer","description":"OPTIONAL number of an EXISTING open pull request this move belongs to. Use this for every follow-up round on a PR that is already open. A PR this conversation opened gets the commit on its branch. Any other PR is never written to: the change goes on a new branch cut from its branch, with a new PR into it, and later writes naming the same PR join that new PR. The file must exist at path on the PR's branch. Leave empty only when this change should start a NEW pull request."},
						"pr_url":{"type":"string","description":"OPTIONAL full URL of an existing open pull request (https://github.com/<owner>/<repo>/pull/<n>) — the same targeting as pr_number, for when you have the URL rather than the number. Pass only one of pr_number / pr_url. The PR must belong to the repo being changed and must still be open; who opened it decides where the change goes, as for pr_number."},
						"branch_name":{"type":"string","description":"OPTIONAL custom HEAD branch name for the PR. This argument controls PR grouping. Omit it, or repeat the branch name of the MOST RECENT PR opened for this repo, to add this move to that PR. Pass a NEW distinct name to open a separate branch and PR instead. Each new branch is cut from the base branch. Leave empty on every call to use the platform's auto-generated unique branch name. Any valid git branch name works. A name that ALREADY exists on the remote is committed onto only when this conversation created that branch; any other existing branch gets a new branch cut from it, with a PR into it."},
						"branch":{"type":"string","description":"BASE branch the PR should target. LEAVE EMPTY in almost all cases — the platform resolves the repo default branch and auto-generates the head branch. Do not pass an existing PR head branch here."}
					},
					"required":["repo","path","new_path","description"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolRegexReplaceFile,
				Description: "Bulk-replace all matches of a SIMPLE regex pattern in a file. Best for uniform single-line replacements across a whole file (e.g. 'change all image.tag to latest'). Do NOT use for scoped/structural changes in a specific section — use modify_file instead for those. Keep patterns short and per-line. Avoid complex multi-line regex with (?:.|\\n)*? or lookaheads — if you need those, use modify_file. The tool reads the FULL file from GitHub, applies a Go RE2 regex replacement on ALL matches, commits, and opens a PR; pass pr_number or pr_url to commit onto a pull request that is already open instead of opening another one. Later writes for the same repo that omit branch_name join this session's pull request there; pass a distinct branch_name to open a separate PR per independent fix (see branch_name). Replacement supports $1, $2 for captured groups.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"path":{"type":"string","description":"File path within the repository"},
						"pattern":{"type":"string","description":"Go (RE2) regular expression to match. Use capturing groups for partial replacements (e.g. '(tag:\\s*)\\S+' to capture the 'tag: ' prefix)."},
						"replacement":{"type":"string","description":"Replacement string. Use $1, $2, etc. to reference captured groups (e.g. '${1}latest')."},
						"description":{"type":"string","description":"Short description of what was changed (used as commit message and as the PR title when pr_title is not provided)"},
						"pr_body":{"type":"string","description":"OPTIONAL full Markdown body for the pull request. Use this to give reviewers real context. Only the call that OPENS a PR establishes its body; later calls that group into that same PR ignore pr_body. Pass a fresh pr_body on the first call of each new branch_name."},
						"pr_title":{"type":"string","description":"OPTIONAL full PR title. When provided, used VERBATIM as the PR title. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it. Pass a fresh pr_title on the first call of each new branch_name. Leave empty to use the description as the title."},
						"labels":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"OPTIONAL labels for the PR, by name, such as ones the person or the repository's conventions ask for. Each must already exist in the repository; none is created. Only honored on the call that OPENS a PR; later calls that group into that same PR ignore it."},
						"pr_number":{"type":"integer","description":"OPTIONAL number of an EXISTING open pull request this change belongs to. Use this for every follow-up round on a PR that is already open — review feedback, requested changes, CI fixes, 'also change X'. A PR this conversation opened gets the commit on its branch. Any other PR is never written to: the change goes on a new branch cut from its branch, with a new PR into it, and later writes naming the same PR join that new PR. The pattern is matched against the PR's current version of the file. Leave empty only when this change should start a NEW pull request."},
						"pr_url":{"type":"string","description":"OPTIONAL full URL of an existing open pull request (https://github.com/<owner>/<repo>/pull/<n>) — the same targeting as pr_number, for when you have the URL rather than the number. Pass only one of pr_number / pr_url. The PR must belong to the repo being changed and must still be open; who opened it decides where the change goes, as for pr_number."},
						"branch_name":{"type":"string","description":"OPTIONAL custom HEAD branch name for the PR. This argument controls PR grouping. Omit it, or repeat the branch name of the MOST RECENT PR opened for this repo, to add this file to that PR. Pass a NEW distinct name to open a separate branch and PR instead — that is how you ship one PR per independent fix in a single repo. Each new branch is cut from the base branch. Write all files of one fix consecutively before starting the next fix's branch. Leave empty on every call to use the platform's auto-generated unique branch name. Any valid git branch name works, including one the person or the repository's conventions ask for. A name that ALREADY exists on the remote is committed onto only when this conversation created that branch; any other existing branch is never written to: the change goes on a new branch cut from it, with a PR into it."},
						"branch":{"type":"string","description":"BASE branch the PR should target. LEAVE EMPTY in almost all cases — the platform resolves the repo default branch and auto-generates the head branch. Do not pass an existing PR head branch here."}
					},
					"required":["repo","path","pattern","replacement","description"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetPullRequest,
				Description: "Get details, changed files, diff, and CI check results of a GitHub pull request by number or URL. Use this to analyze what a PR changed, understand code patterns introduced or removed, and find old/new usage patterns. Failed and pending checks are listed with their URLs; pass a failed GitHub Actions check's URL to get_workflow_run for its logs. To triage pull requests by their description and size, pass include_diff: false for a fraction of the output, and fetch the diff only for the ones whose code you need to read. For its comments and reviews use get_pull_request_comments.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"number":{"type":"integer","description":"Pull request number (e.g., 123)"},
						"url":{"type":"string","description":"Full GitHub PR URL (alternative to repo+number). If provided, repo and number are extracted from it."},
						"include_diff":{"type":"boolean","description":"Default true. false leaves out the diff and the CI checks, and adds the merge time, each changed file's added and deleted line counts, and the totals."},
						"full_description":{"type":"boolean","description":"Default false: a description longer than 1000 characters is cut there and marked with its full length. true shows all of it."},
						"description_lines_containing":{"type":"string","description":"Shows the description lines that contain this text (case-insensitive, up to 3) instead of the description, e.g. 'risk' for a declared risk line."}
					},
					"required":[]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListPullRequests,
				Description: "List recent pull requests in a repository, newest-updated first. Useful for browsing recent activity in a repo you already know. Do NOT use this to answer 'does a PR for <ticket/issue key> already exist?' — the default limit only covers the most recent handful of PRs in one repo, and it does not match on PR body text. Use search_pull_requests for that.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"state":{"type":"string","description":"Filter by state: 'open', 'closed', or 'all' (default: 'all')"},
						"limit":{"type":"integer","description":"Maximum number of PRs to return (default: 10, max: 200). The default is a small recent window — raise it when you are looking for something older than the last few PRs."}
					},
					"required":["repo"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSearchPullRequests,
				Description: "Search pull requests across ALL repositories in the GitHub organization by text in their title or body, in a single call. This is the right tool for 'has a PR already been opened for this ticket/issue?': pass the ticket key (e.g. 'ABC-1234') and it finds the PR wherever it lives and however long ago it was opened, which list_pull_requests cannot do (it needs the repo up front and only sees a recent window of it). Each result reports merged separately from state, so a merged PR is never confused with an abandoned one.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"text":{"type":"string","description":"Text to match in the PR title or body — typically a ticket key or a distinctive phrase. Supports GitHub search qualifiers (e.g. 'in:title', 'repo:name', 'author:login')."},
						"state":{"type":"string","description":"Optional filter: 'open', 'closed', 'merged', or omit for all states."}
					},
					"required":["text"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolFindOpenPullRequests,
				Description: "Find the OPEN pull requests of one or more repositories that match structured filters, in a single call: whose review they are waiting on (people or teams), who opened them, their labels and draft state. Use it for review queues ('which PRs are waiting on alice or the backend team?') and for open PRs by an author across several repos. A review request is pending until that reviewer submits a review, so someone who already reviewed no longer matches; a request made to a team matches requested_teams only, never its members' logins. Different filters must all match, while the values inside one filter are alternatives. Each result has the repo, number, title, author, created and updated times, base branch, draft flag, pending reviewers and teams, labels, URL and the start of the description, or with description_lines_containing the description lines that contain a given text. For text search across the organization use search_pull_requests; for a PR's changed files and diff use get_pull_request.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repos":{"type":"array","items":{"type":"string"},"description":"Repository names (without owner) to look in."},
						"requested_reviewers":{"type":"array","items":{"type":"string"},"description":"GitHub logins. Keeps pull requests with a pending review request to any of them."},
						"requested_teams":{"type":"array","items":{"type":"string"},"description":"Team slugs ('backend' or 'org/backend'). Keeps pull requests with a pending review request to any of these teams. Given together with requested_reviewers, a pull request matching either list is kept."},
						"authors":{"type":"array","items":{"type":"string"},"description":"GitHub logins. Keeps pull requests opened by any of them."},
						"labels":{"type":"array","items":{"type":"string"},"description":"Keeps pull requests carrying any of these labels."},
						"draft":{"type":"boolean","description":"false leaves drafts out, true keeps only drafts. Omit to keep both."},
						"sort":{"type":"string","enum":["created","updated"],"description":"'created' (default): oldest first. 'updated': most recently updated first."},
						"limit":{"type":"integer","description":"Maximum pull requests to return (default 50, max 200)."},
						"description_lines_containing":{"type":"string","description":"Shows each pull request's description lines that contain this text (case-insensitive, up to 3) instead of the description's start, e.g. 'risk' for a declared risk line. Use it when one line of each description is all you need, rather than a get_pull_request per pull request."}
					},
					"required":["repos"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListCommits,
				Description: "List commits in a repository, optionally filtered by branch, path, author, and a time window. Use this for daily/weekly activity digests (pass since=YYYY-MM-DDT00:00:00Z and until=YYYY-MM-DDT23:59:59Z for one UTC day), or to find the latest/most recent commit that touched a specific file or directory (pass 'path' and limit=1). Returns the full 40-char SHA, first line of commit message, author login, author date, and commit URL. If 'branch' is omitted, the repo's default branch is used — so this captures direct-to-default pushes that never went through a PR, in addition to merge/squash commits from merged PRs. This uses the authenticated GitHub integration, so it works on private repositories (unlike http_get).",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)."},
						"branch":{"type":"string","description":"Branch, tag, or SHA to list commits from. Defaults to the repo's default branch."},
						"path":{"type":"string","description":"Only return commits that touched this file or directory path (e.g. 'src/api' or 'config/settings.yaml'). Combine with limit=1 to get the latest commit affecting that path."},
						"author":{"type":"string","description":"GitHub login or email to filter by author."},
						"since":{"type":"string","description":"ISO-8601 timestamp (e.g. '2026-04-21T00:00:00Z'). Only commits on or after this moment are returned."},
						"until":{"type":"string","description":"ISO-8601 timestamp. Only commits on or before this moment are returned."},
						"limit":{"type":"integer","description":"Maximum number of commits to return (default 30, max 300)."}
					},
					"required":["repo"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetCommit,
				Description: "Get the details of a single commit by SHA, including the per-file diffs (patches), file statuses (added/modified/removed/renamed), and per-file and total addition/deletion counts. Use this after list_commits when you need to see WHAT changed in a commit — e.g. to summarize a diff. Optionally pass 'path' to return only the changes to a specific file or directory (the totals still reflect the whole commit). This uses the authenticated GitHub integration, so it works on private repositories (unlike http_get).",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)."},
						"sha":{"type":"string","description":"The commit SHA (full or abbreviated) to fetch."},
						"path":{"type":"string","description":"Optional. Return only files at or under this path (e.g. 'terragrunt/modules/aws/roles/github.tf'). Omit to return every file in the commit."}
					},
					"required":["repo","sha"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSearchCode,
				Description: "Search for code content within a GitHub repository. Unlike search_files (which matches file names/paths), this searches inside file contents. Use this to find usages of functions, classes, patterns, imports, or any code string across the entire repository. Returns matching files with code fragments showing the context around each match.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"query":{"type":"string","description":"Code search query. Can include the code pattern to find (e.g., 'db.session', 'SessionLocal()', 'def create_session'). Supports GitHub code search qualifiers like 'language:python', 'path:src/', 'extension:py'."}
					},
					"required":["repo","query"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSearchCodeOrg,
				Description: "Search for code content across ALL repositories in the GitHub organization in a single call. Use this instead of search_code when the user asks to find usages, secrets, patterns, or code across multiple repos, the entire org, or 'every repo'. This is MUCH faster and more complete than calling search_code repo by repo. Returns matching files grouped by repository with code fragments.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"query":{"type":"string","description":"Code search query. The pattern to find across all org repos (e.g., 'clickhouse_connection', 'get_aws_secret'). Supports GitHub code search qualifiers like 'language:python', 'path:src/', 'extension:py'."}
					},
					"required":["query"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetWorkflowRun,
				Description: "Fetch details and logs for a GitHub Actions workflow run. Use this PROACTIVELY whenever you see a failed CI/CD notification, a GitHub Actions URL, or the user mentions a build/deploy/pipeline failure. Returns the run status, jobs, steps, annotations, and actual log output for any failed jobs so you can diagnose the root cause. When you only have a pull request, get_pull_request lists its failed checks with their run URLs. With job and contains it returns instead the lines of that one job's log that contain the given texts, whatever the job's conclusion: use it to quote what a job did, such as the package versions a passing build resolved.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"url":{"type":"string","description":"Full GitHub Actions workflow run URL (e.g., 'https://github.com/org/repo/actions/runs/12345'). Extract this from channel context messages — look for 'View Workflow Run' button URLs or similar links."},
						"job":{"type":"string","description":"Part of one job's name, such as 'build' or 'test'; needs contains"},
						"contains":{"type":"array","items":{"type":"string"},"description":"With job: up to 8 texts; a log line is returned when it contains any of them, ignoring case"}
					},
					"required":["url"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolRerunFailedJobs,
				Description: "Re-run only the failed jobs (and their dependent jobs) in a GitHub Actions workflow run. This is equivalent to clicking 'Re-run failed jobs' in the GitHub Actions UI. Use this when the user asks to retry, rerun, or re-trigger a failed workflow. Only works on completed runs that have at least one failed job.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"url":{"type":"string","description":"Full GitHub Actions workflow run URL (e.g., 'https://github.com/org/repo/actions/runs/12345')."}
					},
					"required":["url"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolRerunWorkflow,
				Description: "Re-run an entire GitHub Actions workflow run (all jobs, not just failed ones). This is equivalent to clicking 'Re-run all jobs' in the GitHub Actions UI. Use this when the user wants to completely re-trigger a workflow from scratch.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"url":{"type":"string","description":"Full GitHub Actions workflow run URL (e.g., 'https://github.com/org/repo/actions/runs/12345')."}
					},
					"required":["url"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolClosePullRequest,
				Description: "Close a pull request YOU opened, without merging it, and delete its head branch. Use it when the user asks to close, cancel, drop or abandon a pull request of yours. Pull requests anyone else opened are refused. The head branch is deleted only when every commit on it beyond the base branch is yours and no other open pull request uses it; otherwise it is kept and the result says why. Calling it on a PR that is already closed or merged only cleans up its branch.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"number":{"type":"integer","description":"Pull request number"},
						"url":{"type":"string","description":"Full GitHub PR URL (alternative to repo+number)."},
						"comment":{"type":"string","description":"Optional comment posted on the pull request before it is closed, such as why it is no longer needed."},
						"delete_branch":{"type":"boolean","description":"Default true. false closes the pull request and keeps its head branch."}
					},
					"required":[]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDeleteBranch,
				Description: "Delete a branch YOU created, such as one left behind by a pull request of yours that was closed or merged. Refused for the default branch, a branch with an open pull request from it or into it, and a branch with commits beyond its base that someone else wrote. To close one of your pull requests and remove its branch, use close_pull_request instead.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"repo":{"type":"string","description":"Repository name (without owner)"},
						"branch":{"type":"string","description":"Branch name"}
					},
					"required":["repo","branch"]
				}`),
			},
		},
	}
	tools = append(tools, pullRequestTools()...)
	tools = append(tools, reviewFollowUpTools()...)
	return tools
}

func (h *GeneralHandler) executeGitHubTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolListOrgRepos:
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		repos, err := h.ghClient.ListOrgRepos(ctx, owner)
		if err != nil {
			return fmt.Sprintf("Error listing org repos: %v", err), true
		}
		if len(repos) == 0 {
			return fmt.Sprintf("No repositories found for organization %s.", owner), true
		}
		callLogger(userID, channelID).Info("listed the repositories of an organization", logs.CountAttr(len(repos)), ownerAttr(owner))
		return fmt.Sprintf("Organization: %s\nRepositories (%d):\n%s", owner, len(repos), strings.Join(repos, "\n")), true

	case ToolListUserRepos:
		repos, err := h.ghClient.ListUserRepos(ctx)
		if err != nil {
			return fmt.Sprintf("Error listing user repos: %v", err), true
		}
		if len(repos) == 0 {
			return "No repositories found for the authenticated user.", true
		}
		callLogger(userID, channelID).Info("listed the repositories of the user", logs.CountAttr(len(repos)))
		return fmt.Sprintf("Repositories (%d):\n%s", len(repos), strings.Join(repos, "\n")), true

	case ToolListRepoTeams:
		args, errMsg := parseToolArgs[struct {
			Repo string `json:"repo"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		teams, err := h.ghClient.ListRepoTeams(ctx, owner, args.Repo)
		if err != nil {
			return fmt.Sprintf("Error listing teams for %s/%s: %v", owner, args.Repo, err), true
		}
		if len(teams) == 0 {
			return fmt.Sprintf("No teams have direct access to %s/%s.", owner, args.Repo), true
		}
		lines := make([]string, 0, len(teams))
		for _, t := range teams {
			lines = append(lines, fmt.Sprintf("- @%s/%s (%s) — permission: %s", owner, t.Slug, t.Name, t.Permission))
		}
		callLogger(userID, channelID).Info("listed the teams of a repository", logs.CountAttr(len(teams)), logs.RepoAttr(owner, args.Repo))
		return fmt.Sprintf("Teams with direct access to %s/%s (%d):\n%s", owner, args.Repo, len(teams), strings.Join(lines, "\n")), true

	case ToolListRepoTeamsBulk:
		args, errMsg := parseToolArgs[struct {
			Repos []string `json:"repos"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		// Dedupe + drop empties so the LLM can be sloppy.
		seen := make(map[string]bool, len(args.Repos))
		repos := make([]string, 0, len(args.Repos))
		for _, r := range args.Repos {
			r = strings.TrimSpace(r)
			if r == "" || seen[r] {
				continue
			}
			seen[r] = true
			repos = append(repos, r)
		}
		if len(repos) == 0 {
			return "Error: list_repo_teams_bulk requires a non-empty `repos` array.", true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		results, err := h.ghClient.ListReposTeamsBulk(ctx, owner, repos)
		if err != nil {
			return fmt.Sprintf("Error listing teams in bulk: %v", err), true
		}
		var sb strings.Builder
		okCount, errCount := 0, 0
		for _, r := range results {
			if r.Error != "" {
				errCount++
				fmt.Fprintf(&sb, "\n=== %s/%s — ERROR: %s ===\n", owner, r.Repo, r.Error)
				continue
			}
			okCount++
			if len(r.Teams) == 0 {
				fmt.Fprintf(&sb, "\n=== %s/%s (no teams with direct access) ===\n", owner, r.Repo)
				continue
			}
			fmt.Fprintf(&sb, "\n=== %s/%s (%d teams) ===\n", owner, r.Repo, len(r.Teams))
			for _, t := range r.Teams {
				fmt.Fprintf(&sb, "- @%s/%s (%s) — permission: %s\n", owner, t.Slug, t.Name, t.Permission)
			}
		}
		callLogger(userID, channelID).Info("listed the teams of several repositories", succeededAttr(okCount), failedAttr(errCount), logs.CountAttr(len(repos)))
		return fmt.Sprintf("Bulk list_repo_teams: %d ok, %d errors (of %d repos):%s", okCount, errCount, len(repos), sb.String()), true

	case ToolGetFilesBulk:
		args, errMsg := parseToolArgs[struct {
			Files []github.FileFetchSpec `json:"files"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		// Drop entries missing repo or path so a single bad entry doesn't
		// abort the whole call (kept consistent with get_file_content's
		// empty-arg guard).
		clean := make([]github.FileFetchSpec, 0, len(args.Files))
		for _, f := range args.Files {
			if strings.TrimSpace(f.Repo) == "" || strings.TrimSpace(f.Path) == "" {
				continue
			}
			clean = append(clean, f)
		}
		if len(clean) == 0 {
			return "Error: get_files_bulk requires a non-empty `files` array where every entry has both `repo` and `path`.", true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		results, err := h.ghClient.GetFilesBulk(ctx, owner, clean)
		if err != nil {
			return fmt.Sprintf("Error fetching files in bulk: %v", err), true
		}
		var sb strings.Builder
		okCount, errCount := 0, 0
		for _, r := range results {
			if r.Error != "" {
				errCount++
				fmt.Fprintf(&sb, "\n=== %s:%s — ERROR: %s ===\n", r.Repo, r.Path, r.Error)
				continue
			}
			okCount++
			content := r.Content
			if len(content) > maxFileContentLen {
				totalLen := len(content)
				content = text.TruncatePlain(content, maxFileContentLen) + fmt.Sprintf(
					"\n... (TRUNCATED — %d of %d chars shown)",
					maxFileContentLen, totalLen)
			}
			fmt.Fprintf(&sb, "\n=== %s:%s ===\n%s\n", r.Repo, r.Path, content)
		}
		callLogger(userID, channelID).Info("fetched several files", succeededAttr(okCount), failedAttr(errCount), logs.CountAttr(len(clean)))
		return fmt.Sprintf("Bulk get_file_content: %d ok, %d errors (of %d files):%s", okCount, errCount, len(clean), sb.String()), true

	case ToolGetFileContent:
		args, errMsg := parseToolArgs[struct {
			Repo      string `json:"repo"`
			Path      string `json:"path"`
			Branch    string `json:"branch"`
			StartLine int    `json:"start_line"`
			EndLine   int    `json:"end_line"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, branch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		content, _, err := h.ghClient.GetFileContent(ctx, owner, args.Repo, args.Path, branch)
		if err != nil {
			hint := ""
			if strings.Contains(err.Error(), "404") {
				hint = " This path may be a directory, or it may be nested under a provider subdirectory (e.g. aws/, azure/). Try list_directory on the parent path to discover the correct structure, then read the files you need."
			}
			return fmt.Sprintf("Error reading file: %v.%s", err, hint), true
		}
		if args.StartLine > 0 || args.EndLine > 0 {
			return sliceFileLines(args.Path, content, args.StartLine, args.EndLine), true
		}
		if len(content) > maxFileContentLen {
			totalLen := len(content)
			content = text.TruncatePlain(content, maxFileContentLen) + fmt.Sprintf(
				"\n... (TRUNCATED — showing %d of %d chars, %.0f%% of file hidden, %d lines total. "+
					"To read the hidden part, call get_file_content again on this same path with "+
					"start_line/end_line covering the region you need — do NOT conclude the code is absent "+
					"just because it is past this cut.)",
				maxFileContentLen, totalLen, float64(totalLen-maxFileContentLen)/float64(totalLen)*100,
				strings.Count(content, "\n")+1)
		}
		return content, true

	case ToolGetRepoDefaultBranch:
		args, errMsg := parseToolArgs[struct {
			Repo string `json:"repo"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		branch, err := h.ghClient.GetDefaultBranch(ctx, owner, args.Repo)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		return fmt.Sprintf("Default branch for %s: %s", args.Repo, branch), true

	case ToolGetAuthenticatedUser:
		user, err := h.ghClient.GetAuthenticatedUser(ctx)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		return fmt.Sprintf("Authenticated as: %s", user), true

	case ToolResolveOwner:
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		return fmt.Sprintf("Resolved owner: %s", owner), true

	case ToolSearchFiles:
		args, errMsg := parseToolArgs[struct {
			Repo    string `json:"repo"`
			Pattern string `json:"pattern"`
			Branch  string `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, branch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		matches, err := h.ghClient.SearchFiles(ctx, owner, args.Repo, branch, args.Pattern)
		if err != nil {
			return fmt.Sprintf("Error searching files: %v", err), true
		}
		if len(matches) == 0 {
			return fmt.Sprintf("No files matching '%s' found in %s.", args.Pattern, args.Repo), true
		}
		callLogger(userID, channelID).Info("searched files", logs.RepoAttr("", args.Repo), logs.QueryAttr(args.Pattern), logs.CountAttr(len(matches)))
		if len(matches) > 50 {
			matches = matches[:50]
			return fmt.Sprintf("Found %d+ matches (showing first 50):\n%s", len(matches), strings.Join(matches, "\n")), true
		}
		return fmt.Sprintf("Found %d matches:\n%s", len(matches), strings.Join(matches, "\n")), true

	case ToolListDirectory:
		args, errMsg := parseToolArgs[struct {
			Repo   string `json:"repo"`
			Path   string `json:"path"`
			Branch string `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, branch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		entries, err := h.ghClient.GetDirectoryContents(ctx, owner, args.Repo, args.Path, branch)
		if err != nil {
			return fmt.Sprintf("Error listing directory: %v", err), true
		}
		callLogger(userID, channelID).Info("listed a directory", logs.RepoAttr("", args.Repo), logs.BranchAttr(branch), logs.PathAttr(args.Path), logs.CountAttr(len(entries)))
		return fmt.Sprintf("Contents of %s/%s:\n%s", args.Repo, args.Path, strings.Join(entries, "\n")), true

	case ToolCommitFiles:
		return h.commitFiles(ctx, channelID, userID, argsJSON), true

	case ToolModifyFile:
		args, errMsg := parseToolArgs[struct {
			Repo        string   `json:"repo"`
			Path        string   `json:"path"`
			OldContent  string   `json:"old_content"`
			NewContent  string   `json:"new_content"`
			Description string   `json:"description"`
			PRBody      string   `json:"pr_body"`
			PRTitle     string   `json:"pr_title"`
			Labels      []string `json:"labels"`
			BranchName  string   `json:"branch_name"`
			PRNumber    int      `json:"pr_number"`
			PRURL       string   `json:"pr_url"`
			Branch      string   `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if errMsg := requireDescription(args.Description); errMsg != "" {
			return errMsg, true
		}
		owner, baseBranch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		target, errMsg := h.writeTarget(ctx, owner, args.Repo, baseBranch, args.BranchName, args.PRNumber, args.PRURL)
		if errMsg != "" {
			return errMsg, true
		}

		readBranch := target.ReadFrom()
		fullContent, fileSHA, err := h.ghClient.GetFileContent(ctx, owner, args.Repo, args.Path, readBranch)
		if err != nil {
			return fmt.Sprintf("Error reading current file: %v", err), true
		}
		if !strings.Contains(fullContent, args.OldContent) {
			return "Error: old_content not found in the file. Make sure old_content is an exact substring of the current file (including whitespace and indentation). Re-read the file with get_file_content and try again.", true
		}
		occurrences := strings.Count(fullContent, args.OldContent)
		if occurrences > 1 {
			return fmt.Sprintf("Error: old_content matches %d locations in the file. Include more surrounding context lines to make it unique.", occurrences), true
		}
		updatedContent := strings.Replace(fullContent, args.OldContent, args.NewContent, 1)
		if updatedContent == fullContent {
			return "Error: old_content and new_content produce identical file content. The replacement is a no-op — double-check that new_content differs from old_content.", true
		}
		// Reject changes whose only effect is whitespace (trailing newline, spaces,
		// blank lines). A scheduled auto-fix workflow that submits a whitespace-only
		// PR is almost always the model giving up after its real replacement
		// failed, and it pollutes the repo with useless PRs.
		if stripWhitespace(updatedContent) == stripWhitespace(fullContent) {
			return "Error: the only effective change is whitespace (trailing newline / spaces / blank lines). " +
				"This is rejected because it is not a real code change. " +
				"Re-read the file with get_file_content, then submit a modify_file with a substantive content difference.", true
		}

		prBody := h.prBody(ctx, owner, args.Repo, userID, args.PRBody, "Change: "+args.Description)
		result, err := h.branchMgr.CommitAndPR(ctx, owner, args.Repo, target, args.Description, prBody, args.PRTitle, args.Labels, []string{args.Path},
			func(branch string) error {
				commitMsg := args.Description
				return h.ghClient.UpdateFile(ctx, owner, args.Repo, args.Path, branch, commitMsg, []byte(updatedContent), fileSHA)
			})
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		callLogger(userID, channelID).Info("file changed through a pull request", logs.ToolAttr(ToolModifyFile), logs.URLAttr(result.PrURL), createdAttr(result.IsNew))
		if result.IsNew {
			return fmt.Sprintf("Pull request created: %s", result.PrURL) + intoNote(result) + labelNote(result.LabelErr), true
		}
		return fmt.Sprintf("Changes committed to existing PR: %s", result.PrURL), true

	case ToolCreateFile:
		args, errMsg := parseToolArgs[struct {
			Repo        string   `json:"repo"`
			Path        string   `json:"path"`
			Content     string   `json:"content"`
			Description string   `json:"description"`
			PRBody      string   `json:"pr_body"`
			PRTitle     string   `json:"pr_title"`
			Labels      []string `json:"labels"`
			BranchName  string   `json:"branch_name"`
			PRNumber    int      `json:"pr_number"`
			PRURL       string   `json:"pr_url"`
			Branch      string   `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if errMsg := requireDescription(args.Description); errMsg != "" {
			return errMsg, true
		}
		owner, baseBranch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		target, errMsg := h.writeTarget(ctx, owner, args.Repo, baseBranch, args.BranchName, args.PRNumber, args.PRURL)
		if errMsg != "" {
			return errMsg, true
		}

		prBody := h.prBody(ctx, owner, args.Repo, userID, args.PRBody, fmt.Sprintf("Change: %s\nNew file: `%s`", args.Description, args.Path))
		result, err := h.branchMgr.CommitAndPR(ctx, owner, args.Repo, target, args.Description, prBody, args.PRTitle, args.Labels, []string{args.Path},
			func(branch string) error {
				commitMsg := args.Description
				return h.ghClient.CreateFile(ctx, owner, args.Repo, args.Path, branch, commitMsg, []byte(args.Content))
			})
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		callLogger(userID, channelID).Info("file changed through a pull request", logs.ToolAttr(ToolCreateFile), logs.URLAttr(result.PrURL), createdAttr(result.IsNew))
		if result.IsNew {
			return fmt.Sprintf("File created and pull request opened: %s", result.PrURL) + intoNote(result) + labelNote(result.LabelErr), true
		}
		return fmt.Sprintf("File created and committed to existing PR: %s", result.PrURL), true

	case ToolDeleteFile:
		args, errMsg := parseToolArgs[struct {
			Repo        string   `json:"repo"`
			Path        string   `json:"path"`
			Description string   `json:"description"`
			PRBody      string   `json:"pr_body"`
			PRTitle     string   `json:"pr_title"`
			Labels      []string `json:"labels"`
			BranchName  string   `json:"branch_name"`
			PRNumber    int      `json:"pr_number"`
			PRURL       string   `json:"pr_url"`
			Branch      string   `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if errMsg := requireDescription(args.Description); errMsg != "" {
			return errMsg, true
		}
		owner, baseBranch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		target, errMsg := h.writeTarget(ctx, owner, args.Repo, baseBranch, args.BranchName, args.PRNumber, args.PRURL)
		if errMsg != "" {
			return errMsg, true
		}

		readBranch := target.ReadFrom()
		_, fileSHA, err := h.ghClient.GetFileContent(ctx, owner, args.Repo, args.Path, readBranch)
		if err != nil {
			return fmt.Sprintf("Error reading file to delete: %v", err), true
		}

		prBody := h.prBody(ctx, owner, args.Repo, userID, args.PRBody, fmt.Sprintf("Change: %s\nDeleted file: `%s`", args.Description, args.Path))
		result, err := h.branchMgr.CommitAndPR(ctx, owner, args.Repo, target, args.Description, prBody, args.PRTitle, args.Labels, []string{args.Path},
			func(branch string) error {
				commitMsg := args.Description
				return h.ghClient.DeleteFile(ctx, owner, args.Repo, args.Path, branch, commitMsg, fileSHA)
			})
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		callLogger(userID, channelID).Info("file changed through a pull request", logs.ToolAttr(ToolDeleteFile), logs.URLAttr(result.PrURL), createdAttr(result.IsNew))
		if result.IsNew {
			return fmt.Sprintf("File deleted and pull request opened: %s", result.PrURL) + intoNote(result) + labelNote(result.LabelErr), true
		}
		return fmt.Sprintf("File deleted and committed to existing PR: %s", result.PrURL), true

	case ToolMoveFile:
		args, errMsg := parseToolArgs[struct {
			Repo        string   `json:"repo"`
			Path        string   `json:"path"`
			NewPath     string   `json:"new_path"`
			Description string   `json:"description"`
			PRBody      string   `json:"pr_body"`
			PRTitle     string   `json:"pr_title"`
			Labels      []string `json:"labels"`
			BranchName  string   `json:"branch_name"`
			PRNumber    int      `json:"pr_number"`
			PRURL       string   `json:"pr_url"`
			Branch      string   `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if errMsg := requireDescription(args.Description); errMsg != "" {
			return errMsg, true
		}
		fromPath := strings.Trim(args.Path, "/")
		toPath := strings.Trim(args.NewPath, "/")
		if fromPath == "" || toPath == "" {
			return "Error: path and new_path are both required.", true
		}
		if fromPath == toPath {
			return "Error: new_path is the same as path; nothing to move.", true
		}
		owner, baseBranch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		target, errMsg := h.writeTarget(ctx, owner, args.Repo, baseBranch, args.BranchName, args.PRNumber, args.PRURL)
		if errMsg != "" {
			return errMsg, true
		}

		readBranch := target.ReadFrom()
		if _, _, err := h.ghClient.GetFileContent(ctx, owner, args.Repo, fromPath, readBranch); err != nil {
			return fmt.Sprintf("Error reading file to move: %v", err), true
		}
		if _, _, err := h.ghClient.GetFileContent(ctx, owner, args.Repo, toPath, readBranch); err == nil {
			return fmt.Sprintf("Error: %s already exists; move_file will not overwrite it.", toPath), true
		}

		prBody := h.prBody(ctx, owner, args.Repo, userID, args.PRBody, fmt.Sprintf("Change: %s\nRenamed: `%s` → `%s`", args.Description, fromPath, toPath))
		result, err := h.branchMgr.CommitAndPR(ctx, owner, args.Repo, target, args.Description, prBody, args.PRTitle, args.Labels, []string{fromPath, toPath},
			func(branch string) error {
				commitMsg := args.Description
				return h.ghClient.MoveFile(ctx, owner, args.Repo, branch, fromPath, toPath, commitMsg)
			})
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		callLogger(userID, channelID).Info("file changed through a pull request", logs.ToolAttr(ToolMoveFile), logs.URLAttr(result.PrURL), createdAttr(result.IsNew))
		if result.IsNew {
			return fmt.Sprintf("File moved to %s and pull request opened: %s", toPath, result.PrURL) + intoNote(result) + labelNote(result.LabelErr), true
		}
		return fmt.Sprintf("File moved to %s and committed to existing PR: %s", toPath, result.PrURL), true

	case ToolRegexReplaceFile:
		args, errMsg := parseToolArgs[struct {
			Repo        string   `json:"repo"`
			Path        string   `json:"path"`
			Pattern     string   `json:"pattern"`
			Replacement string   `json:"replacement"`
			Description string   `json:"description"`
			PRBody      string   `json:"pr_body"`
			PRTitle     string   `json:"pr_title"`
			Labels      []string `json:"labels"`
			BranchName  string   `json:"branch_name"`
			PRNumber    int      `json:"pr_number"`
			PRURL       string   `json:"pr_url"`
			Branch      string   `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if errMsg := requireDescription(args.Description); errMsg != "" {
			return errMsg, true
		}
		re, err := regexp.Compile(args.Pattern)
		if err != nil {
			return fmt.Sprintf("Error compiling regex pattern: %v", err), true
		}
		owner, baseBranch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
		if errMsg != "" {
			return errMsg, true
		}
		target, errMsg := h.writeTarget(ctx, owner, args.Repo, baseBranch, args.BranchName, args.PRNumber, args.PRURL)
		if errMsg != "" {
			return errMsg, true
		}

		readBranch := target.ReadFrom()
		fullContent, fileSHA, err := h.ghClient.GetFileContent(ctx, owner, args.Repo, args.Path, readBranch)
		if err != nil {
			return fmt.Sprintf("Error reading current file: %v", err), true
		}

		updatedContent := re.ReplaceAllString(fullContent, args.Replacement)
		if updatedContent == fullContent {
			return "Error: regex pattern matched nothing in the file. Double-check the pattern and try again.", true
		}
		matches := len(re.FindAllStringIndex(fullContent, -1))
		callLogger(userID, channelID).Info("pattern matched in a file", logs.CountAttr(matches), logs.QueryAttr(args.Pattern), logs.RepoAttr("", args.Repo), logs.PathAttr(args.Path))

		prBody := h.prBody(ctx, owner, args.Repo, userID, args.PRBody, fmt.Sprintf("Change: %s\nPattern: `%s` → `%s`\nMatches replaced: %d", args.Description, args.Pattern, args.Replacement, matches))
		result, err := h.branchMgr.CommitAndPR(ctx, owner, args.Repo, target, args.Description, prBody, args.PRTitle, args.Labels, []string{args.Path},
			func(branch string) error {
				commitMsg := args.Description
				return h.ghClient.UpdateFile(ctx, owner, args.Repo, args.Path, branch, commitMsg, []byte(updatedContent), fileSHA)
			})
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		callLogger(userID, channelID).Info("file changed through a pull request", logs.ToolAttr(ToolRegexReplaceFile), logs.URLAttr(result.PrURL), createdAttr(result.IsNew), logs.CountAttr(matches))
		if result.IsNew {
			return fmt.Sprintf("Replaced %d matches. Pull request created: %s", matches, result.PrURL) + intoNote(result) + labelNote(result.LabelErr), true
		}
		return fmt.Sprintf("Replaced %d matches. Changes committed to existing PR: %s", matches, result.PrURL), true

	case ToolGetPullRequest:
		args, errMsg := parseToolArgs[struct {
			Repo            string `json:"repo"`
			Number          int    `json:"number"`
			URL             string `json:"url"`
			IncludeDiff     *bool  `json:"include_diff"`
			FullDescription bool   `json:"full_description"`
			LinesContaining string `json:"description_lines_containing"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		// If a URL was provided, extract owner/repo/number from it.
		if args.URL != "" {
			prOwner, prRepo, prNum, parseErr := github.ParsePRURL(args.URL)
			if parseErr != nil {
				return fmt.Sprintf("Error parsing PR URL: %v", parseErr), true
			}
			owner = prOwner
			args.Repo = prRepo
			args.Number = prNum
		}
		if args.Number == 0 {
			return "Error: PR number or URL is required.", true
		}
		pr, err := h.ghClient.GetPullRequest(ctx, owner, args.Repo, args.Number)
		if err != nil {
			return fmt.Sprintf("Error getting PR: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a pull request", logs.RepoAttr(owner, args.Repo), logs.PullRequestAttr(args.Number))
		linesContaining := strings.TrimSpace(args.LinesContaining)
		if args.IncludeDiff != nil && !*args.IncludeDiff {
			return github.FormatPRBrief(pr, linesContaining, args.FullDescription), true
		}
		out := github.FormatPRSummary(pr, linesContaining, args.FullDescription)
		if pr.HeadSHA != "" {
			if checks, err := h.ghClient.ChecksForRef(ctx, owner, args.Repo, pr.HeadSHA); err != nil {
				out += fmt.Sprintf("\nCI checks could not be read: %v\n", err)
			} else {
				out += "\n" + github.FormatChecks(pr.HeadSHA, checks) + "\n"
			}
		}
		return out, true

	case ToolGetPullRequestComments:
		return h.readPullRequestComments(ctx, channelID, userID, argsJSON), true

	case ToolReplyToReviewComment:
		return h.replyToReviewComment(ctx, channelID, userID, argsJSON), true

	case ToolResolveReviewThreads:
		return h.resolveReviewThreads(ctx, channelID, userID, argsJSON), true

	case ToolUpdatePullRequest:
		return h.updatePullRequest(ctx, channelID, userID, argsJSON), true

	case ToolListPullRequests:
		args, errMsg := parseToolArgs[struct {
			Repo  string `json:"repo"`
			State string `json:"state"`
			Limit int    `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		prs, err := h.ghClient.ListPullRequests(ctx, owner, args.Repo, args.State, args.Limit)
		if err != nil {
			return fmt.Sprintf("Error listing PRs: %v", err), true
		}
		if len(prs) == 0 {
			return fmt.Sprintf("No pull requests found in %s (state: %s).", args.Repo, args.State), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Pull Requests in %s (%d):\n", args.Repo, len(prs))
		for i := range prs {
			pr := &prs[i]
			fmt.Fprintf(&sb, "  • #%d %s (%s) by %s — %s\n", pr.Number, pr.Title, github.PRStateLabel(pr), pr.Author, pr.URL)
		}
		callLogger(userID, channelID).Info("listed pull requests", logs.CountAttr(len(prs)), logs.RepoAttr("", args.Repo))
		return sb.String(), true

	case ToolSearchPullRequests:
		args, errMsg := parseToolArgs[struct {
			Text  string `json:"text"`
			State string `json:"state"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Text) == "" {
			return "Error: text is required.", true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		prs, err := h.ghClient.SearchPullRequests(ctx, owner, args.Text, args.State)
		if err != nil {
			return fmt.Sprintf("Error searching pull requests: %v", err), true
		}
		if len(prs) == 0 {
			return fmt.Sprintf("No pull requests in org '%s' match %q%s. No prior PR exists for this text.",
				owner, args.Text, stateSuffix(args.State)), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Pull requests matching %q across org '%s'%s (%d):\n", args.Text, owner, stateSuffix(args.State), len(prs))
		for i := range prs {
			pr := &prs[i]
			fmt.Fprintf(&sb, "  • %s#%d %s — %s — by %s — %s\n",
				pr.Repo, pr.Number, pr.Title, github.PRStateLabel(pr), pr.Author, pr.URL)
		}
		callLogger(userID, channelID).Info("searched the pull requests of an organization", ownerAttr(owner), logs.QueryAttr(args.Text), logs.CountAttr(len(prs)))
		return sb.String(), true

	case ToolFindOpenPullRequests:
		args, errMsg := parseToolArgs[struct {
			Repos              []string `json:"repos"`
			RequestedReviewers []string `json:"requested_reviewers"`
			RequestedTeams     []string `json:"requested_teams"`
			Authors            []string `json:"authors"`
			Labels             []string `json:"labels"`
			Draft              *bool    `json:"draft"`
			Sort               string   `json:"sort"`
			Limit              int      `json:"limit"`
			LinesContaining    string   `json:"description_lines_containing"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		repos := bareGitHubNames(args.Repos)
		if len(repos) == 0 {
			return "Error: repos is required.", true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		results, err := h.ghClient.ListOpenPullRequestsBulk(ctx, owner, repos)
		if err != nil {
			return fmt.Sprintf("Error listing open pull requests: %v", err), true
		}
		filter := github.OpenPRFilter{
			Reviewers: bareGitHubNames(args.RequestedReviewers),
			Teams:     bareGitHubNames(args.RequestedTeams),
			Authors:   bareGitHubNames(args.Authors),
			Draft:     args.Draft,
		}
		for _, l := range args.Labels {
			if l = strings.TrimSpace(l); l != "" {
				filter.Labels = append(filter.Labels, l)
			}
		}
		var prs []github.OpenPullRequest
		var unread, truncated []string
		for _, r := range results {
			if r.Error != "" {
				unread = append(unread, fmt.Sprintf("%s (%s)", r.Repo, r.Error))
				continue
			}
			if r.Truncated {
				truncated = append(truncated, r.Repo)
			}
			for _, pr := range r.PRs {
				if filter.Match(pr) {
					prs = append(prs, pr)
				}
			}
		}
		if len(unread) == len(results) {
			return "Error: no repository could be read: " + strings.Join(unread, "; "), true
		}
		byUpdated := args.Sort == "updated"
		slices.SortStableFunc(prs, func(a, b github.OpenPullRequest) int {
			if byUpdated {
				return b.UpdatedAt.Compare(a.UpdatedAt)
			}
			return a.CreatedAt.Compare(b.CreatedAt)
		})
		limit := args.Limit
		if limit <= 0 {
			limit = 50
		}
		callLogger(userID, channelID).Info("found open pull requests", logs.CountAttr(len(prs)), reposAttr(len(repos)), unreadableAttr(len(unread)))
		return formatOpenPRs(owner, prs, min(limit, 200), byUpdated, strings.TrimSpace(args.LinesContaining), len(results)-len(unread), unread, truncated), true

	case ToolListCommits:
		args, errMsg := parseToolArgs[struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
			Path   string `json:"path"`
			Author string `json:"author"`
			Since  string `json:"since"`
			Until  string `json:"until"`
			Limit  int    `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.Repo == "" {
			return "Error: repo is required.", true
		}
		var since, until time.Time
		if args.Since != "" {
			t, err := time.Parse(time.RFC3339, args.Since)
			if err != nil {
				return fmt.Sprintf("Error: invalid since timestamp %q (want RFC3339 like 2026-04-21T00:00:00Z): %v", args.Since, err), true
			}
			since = t
		}
		if args.Until != "" {
			t, err := time.Parse(time.RFC3339, args.Until)
			if err != nil {
				return fmt.Sprintf("Error: invalid until timestamp %q (want RFC3339 like 2026-04-21T23:59:59Z): %v", args.Until, err), true
			}
			until = t
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		commits, err := h.ghClient.ListCommits(ctx, owner, args.Repo, args.Branch, args.Author, args.Path, since, until, args.Limit)
		if err != nil {
			return fmt.Sprintf("Error listing commits: %v", err), true
		}
		if len(commits) == 0 {
			return fmt.Sprintf("No commits found in %s (branch=%q, path=%q, author=%q, since=%q, until=%q).", args.Repo, args.Branch, args.Path, args.Author, args.Since, args.Until), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Commits in %s (%d):\n", args.Repo, len(commits))
		for _, cm := range commits {
			fmt.Fprintf(&sb, "  • %s %s — @%s (%s) %s\n", cm.SHA, cm.Message, cm.Author, cm.Date.UTC().Format(time.RFC3339), cm.URL)
		}
		callLogger(userID, channelID).Info("listed commits", logs.CountAttr(len(commits)), logs.RepoAttr("", args.Repo))
		return sb.String(), true

	case ToolGetCommit:
		args, errMsg := parseToolArgs[struct {
			Repo string `json:"repo"`
			SHA  string `json:"sha"`
			Path string `json:"path"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.Repo == "" || args.SHA == "" {
			return "Error: repo and sha are required.", true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		detail, err := h.ghClient.GetCommit(ctx, owner, args.Repo, args.SHA, args.Path)
		if err != nil {
			return fmt.Sprintf("Error getting commit: %v", err), true
		}
		msg := detail.Message
		if idx := strings.IndexByte(msg, '\n'); idx >= 0 {
			msg = msg[:idx]
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Commit %s in %s\n", detail.SHA, args.Repo)
		fmt.Fprintf(&sb, "Author: @%s  Date: %s\n", detail.Author, detail.Date.UTC().Format(time.RFC3339))
		fmt.Fprintf(&sb, "URL: %s\n", detail.URL)
		fmt.Fprintf(&sb, "Subject: %s\n", msg)
		fmt.Fprintf(&sb, "Totals: +%d / -%d across the whole commit\n", detail.TotalAdditions, detail.TotalDeletions)
		if args.Path != "" {
			fmt.Fprintf(&sb, "Files (filtered to path %q): %d\n", args.Path, len(detail.Files))
		} else {
			fmt.Fprintf(&sb, "Files: %d\n", len(detail.Files))
		}
		if len(detail.Files) == 0 {
			sb.WriteString("(no matching files in this commit)\n")
		}
		for _, f := range detail.Files {
			fmt.Fprintf(&sb, "\n• %s (%s) +%d / -%d\n", f.Filename, f.Status, f.Additions, f.Deletions)
			if f.Patch != "" {
				patch := f.Patch
				const maxPatch = 6000
				if len(patch) > maxPatch {
					patch = text.TruncatePlain(patch, maxPatch) + "\n… (patch truncated)"
				}
				fmt.Fprintf(&sb, "%s\n", patch)
			} else {
				sb.WriteString("(no textual diff available — binary or too large)\n")
			}
		}
		callLogger(userID, channelID).Info("fetched a commit", commitAttr(detail.SHA), logs.RepoAttr("", args.Repo), logs.CountAttr(len(detail.Files)))
		return sb.String(), true

	case ToolSearchCode:
		args, errMsg := parseToolArgs[struct {
			Repo  string `json:"repo"`
			Query string `json:"query"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		results, err := h.ghClient.SearchCode(ctx, owner, args.Repo, args.Query)
		if err != nil {
			return fmt.Sprintf("Error searching code: %v", err), true
		}
		if len(results) == 0 {
			return fmt.Sprintf("No code matches found for '%s' in %s. Try different search terms, broader patterns, or check if the repository name is correct.", args.Query, args.Repo), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Code search results for '%s' in %s (%d matches):\n", args.Query, args.Repo, len(results))
		for _, r := range results {
			fmt.Fprintf(&sb, "\n• %s\n  %s\n", r.File, r.URL)
			for _, frag := range r.Fragments {
				fmt.Fprintf(&sb, "  ```\n  %s\n  ```\n", frag)
			}
		}
		callLogger(userID, channelID).Info("searched code", logs.RepoAttr("", args.Repo), logs.QueryAttr(args.Query), logs.CountAttr(len(results)))
		return sb.String(), true

	case ToolSearchCodeOrg:
		args, errMsg := parseToolArgs[struct {
			Query string `json:"query"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		results, err := h.ghClient.SearchCodeOrg(ctx, owner, args.Query)
		if err != nil {
			return fmt.Sprintf("Error searching code across org: %v", err), true
		}
		if len(results) == 0 {
			return fmt.Sprintf("No code matches found for '%s' across the org. Try different search terms or broader patterns.", args.Query), true
		}
		// Group results by repo for a clear summary.
		repoResults := make(map[string][]github.CodeSearchResult)
		var repoOrder []string
		for _, r := range results {
			if _, seen := repoResults[r.Repo]; !seen {
				repoOrder = append(repoOrder, r.Repo)
			}
			repoResults[r.Repo] = append(repoResults[r.Repo], r)
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Code search results for '%s' across org '%s' (%d matches in %d repos):\n", args.Query, owner, len(results), len(repoOrder))
		for _, repo := range repoOrder {
			hits := repoResults[repo]
			fmt.Fprintf(&sb, "\n=== %s (%d matches) ===\n", repo, len(hits))
			for _, r := range hits {
				fmt.Fprintf(&sb, "  • %s\n    %s\n", r.File, r.URL)
				for _, frag := range r.Fragments {
					fmt.Fprintf(&sb, "    ```\n    %s\n    ```\n", frag)
				}
			}
		}
		callLogger(userID, channelID).Info("searched the code of an organization", ownerAttr(owner), logs.QueryAttr(args.Query), logs.CountAttr(len(results)), reposAttr(len(repoOrder)))
		return sb.String(), true

	case ToolGetWorkflowRun:
		args, errMsg := parseToolArgs[struct {
			URL      string   `json:"url"`
			Job      string   `json:"job"`
			Contains []string `json:"contains"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, repo, runID, err := github.ParseWorkflowRunURL(args.URL)
		if err != nil {
			return fmt.Sprintf("Error parsing workflow run URL: %v", err), true
		}
		if strings.TrimSpace(args.Job) != "" || len(args.Contains) > 0 {
			if strings.TrimSpace(args.Job) == "" || len(args.Contains) == 0 || len(args.Contains) > github.MaxJobLogTerms {
				return fmt.Sprintf("Error: job and contains go together: name one job and 1 to %d texts to look for in its log.", github.MaxJobLogTerms), true
			}
			lines, err := h.ghClient.WorkflowJobLogLines(ctx, owner, repo, runID, args.Job, args.Contains)
			if err != nil {
				return fmt.Sprintf("Error reading the job log: %v", err), true
			}
			callLogger(userID, channelID).Info("searched the log of a job", ciJobAttr(lines.Job), logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(runID), logs.CountAttr(lines.Matched))
			return github.FormatJobLogLines(args.URL, args.Contains, lines), true
		}
		callLogger(userID, channelID).Info("fetching a workflow run", logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(runID))
		summary, err := h.ghClient.GetWorkflowRunSummary(ctx, owner, repo, runID)
		if err != nil {
			return fmt.Sprintf("Error fetching workflow run: %v", err), true
		}
		result := github.FormatWorkflowRunSummary(summary)
		callLogger(userID, channelID).Info("fetched a workflow run", logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(runID), logs.OutcomeAttr(summary.Conclusion))
		return result, true

	case ToolRerunFailedJobs:
		args, errMsg := parseToolArgs[struct {
			URL string `json:"url"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, repo, runID, err := github.ParseWorkflowRunURL(args.URL)
		if err != nil {
			return fmt.Sprintf("Error parsing workflow run URL: %v", err), true
		}
		callLogger(userID, channelID).Info("re-running the failed jobs of a workflow run", logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(runID))
		if err := h.ghClient.RerunFailedJobs(ctx, owner, repo, runID); err != nil {
			return fmt.Sprintf("Error rerunning failed jobs: %v", err), true
		}
		callLogger(userID, channelID).Info("re-run of failed jobs triggered", logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(runID))
		return fmt.Sprintf("Successfully triggered re-run of failed jobs for workflow run %d in %s/%s. The run is now in progress: %s", runID, owner, repo, args.URL), true

	case ToolRerunWorkflow:
		args, errMsg := parseToolArgs[struct {
			URL string `json:"url"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, repo, runID, err := github.ParseWorkflowRunURL(args.URL)
		if err != nil {
			return fmt.Sprintf("Error parsing workflow run URL: %v", err), true
		}
		callLogger(userID, channelID).Info("re-running a whole workflow run", logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(runID))
		if err := h.ghClient.RerunWorkflow(ctx, owner, repo, runID); err != nil {
			return fmt.Sprintf("Error rerunning workflow: %v", err), true
		}
		callLogger(userID, channelID).Info("re-run of a whole workflow run triggered", logs.RepoAttr(owner, repo), logs.WorkflowRunAttr(runID))
		return fmt.Sprintf("Successfully triggered full re-run of workflow run %d in %s/%s. All jobs will run again: %s", runID, owner, repo, args.URL), true

	case ToolClosePullRequest:
		args, errMsg := parseToolArgs[struct {
			Repo         string `json:"repo"`
			Number       int    `json:"number"`
			URL          string `json:"url"`
			Comment      string `json:"comment"`
			DeleteBranch *bool  `json:"delete_branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		if args.URL != "" {
			prOwner, prRepo, prNum, parseErr := github.ParsePRURL(args.URL)
			if parseErr != nil {
				return fmt.Sprintf("Error parsing PR URL: %v", parseErr), true
			}
			owner, args.Repo, args.Number = prOwner, prRepo, prNum
		}
		if args.Repo == "" || args.Number <= 0 {
			return "Error: pass repo and number, or url.", true
		}
		pr, err := h.ghClient.GetPullRequestRefs(ctx, owner, args.Repo, args.Number)
		if err != nil {
			return fmt.Sprintf("Error reading PR: %v", err), true
		}
		own, err := h.ghClient.OpenedBySelf(ctx, pr.Author, pr.Body)
		if err != nil {
			return fmt.Sprintf("Error checking who opened PR #%d: %v", args.Number, err), true
		}
		if !own {
			return fmt.Sprintf("Error: PR #%d in %s/%s (author %s) was not opened by you, so it was left as it is. Only pull requests you opened, whose description carries your marker, can be closed.", args.Number, owner, args.Repo, pr.Author), true
		}

		var sb strings.Builder
		if pr.State == github.PRStateOpen {
			if comment := strings.TrimSpace(args.Comment); comment != "" {
				comment = github.SignComment(comment, h.repoMark(ctx, owner, args.Repo, userID))
				if _, err := h.ghClient.CommentOnPullRequest(ctx, owner, args.Repo, args.Number, comment); err != nil {
					fmt.Fprintf(&sb, "The comment could not be posted: %v\n", err)
				}
			}
			if err := h.ghClient.ClosePullRequest(ctx, owner, args.Repo, args.Number); err != nil {
				return fmt.Sprintf("Error closing PR #%d: %v", args.Number, err), true
			}
			callLogger(userID, channelID).Info("closed a pull request", logs.RepoAttr(owner, args.Repo), logs.PullRequestAttr(args.Number))
			fmt.Fprintf(&sb, "Closed PR #%d in %s/%s without merging: %s\n", args.Number, owner, args.Repo, pr.URL)
		} else {
			fmt.Fprintf(&sb, "PR #%d in %s/%s was already %s: %s\n", args.Number, owner, args.Repo, github.PRStateLabel(pr), pr.URL)
		}
		h.branchMgr.Release(owner, args.Repo, pr.HeadRef)

		if args.DeleteBranch != nil && !*args.DeleteBranch {
			fmt.Fprintf(&sb, "Branch %s was kept, as asked.", pr.HeadRef)
			return sb.String(), true
		}
		if !strings.EqualFold(pr.HeadRepo, owner+"/"+args.Repo) {
			fmt.Fprintf(&sb, "Branch %s was kept: it is not a branch of %s/%s.", pr.HeadRef, owner, args.Repo)
			return sb.String(), true
		}
		switch kept, err := h.ghClient.DeleteOwnBranch(ctx, owner, args.Repo, pr.HeadRef, pr.BaseRef); {
		case err != nil:
			fmt.Fprintf(&sb, "Branch %s could not be deleted: %v", pr.HeadRef, err)
		case kept != "":
			fmt.Fprintf(&sb, "Branch %s was kept: %s.", pr.HeadRef, kept)
		default:
			callLogger(userID, channelID).Info("deleted a branch", logs.RepoAttr(owner, args.Repo), logs.BranchAttr(pr.HeadRef))
			fmt.Fprintf(&sb, "Deleted branch %s.", pr.HeadRef)
		}
		return sb.String(), true

	case ToolDeleteBranch:
		args, errMsg := parseToolArgs[struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		branch := strings.TrimPrefix(strings.TrimSpace(args.Branch), "refs/heads/")
		if args.Repo == "" || branch == "" {
			return "Error: repo and branch are required.", true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		kept, err := h.ghClient.DeleteOwnBranch(ctx, owner, args.Repo, branch, "")
		if err != nil {
			return fmt.Sprintf("Error deleting branch %s: %v", branch, err), true
		}
		if kept != "" {
			return fmt.Sprintf("Error: branch %s in %s/%s was not deleted: %s.", branch, owner, args.Repo, kept), true
		}
		h.branchMgr.Release(owner, args.Repo, branch)
		callLogger(userID, channelID).Info("deleted a branch", logs.RepoAttr(owner, args.Repo), logs.BranchAttr(branch))
		return fmt.Sprintf("Deleted branch %s in %s/%s.", branch, owner, args.Repo), true

	case ToolOpenPullRequest:
		args, errMsg := parseToolArgs[struct {
			Repo        string   `json:"repo"`
			Head        string   `json:"head"`
			Base        string   `json:"base"`
			Title       string   `json:"title"`
			Body        string   `json:"body"`
			Draft       bool     `json:"draft"`
			Labels      []string `json:"labels"`
			Attachments []string `json:"attachments"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		head := strings.TrimPrefix(strings.TrimSpace(args.Head), "refs/heads/")
		title := strings.TrimSpace(args.Title)
		if args.Repo == "" || head == "" || title == "" {
			return "Error: repo, head and title are required.", true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		base := strings.TrimPrefix(strings.TrimSpace(args.Base), "refs/heads/")
		if base == "" {
			if base, err = h.ghClient.GetDefaultBranch(ctx, owner, args.Repo); err != nil {
				return fmt.Sprintf("Error resolving the default branch: %v", err), true
			}
		}
		if strings.EqualFold(head, base) {
			return fmt.Sprintf("Error: head and base are both %s; push the change to its own branch first.", base), true
		}
		if err := h.branchMgr.mayOpen(owner, args.Repo, head); err != nil {
			return fmt.Sprintf("Error: %v.", err), true
		}
		pushed, err := h.ghClient.BranchExists(ctx, owner, args.Repo, head)
		if err != nil {
			return fmt.Sprintf("Error checking branch %s: %v", head, err), true
		}
		if !pushed {
			return fmt.Sprintf("Error: branch %s does not exist in %s/%s. Push it first, then open the pull request.", head, owner, args.Repo), true
		}
		existing, err := h.ghClient.FindOpenPullRequestByHead(ctx, owner, args.Repo, head)
		if err != nil {
			return fmt.Sprintf("Error checking for an open pull request on %s: %v", head, err), true
		}
		if existing != nil {
			said := fmt.Sprintf("Branch %s already has an open pull request: %s. Later pushes to the branch update it.", head, existing.URL)
			if len(args.Attachments) > 0 {
				said += " The files were not linked there: pass them in 'attachments' to comment_on_pull_request."
			}
			return said, true
		}
		labels, err := resolvePRLabels(ctx, h.ghClient, owner, args.Repo, args.Labels)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		files, errMsg := h.repoAttachments(ctx, owner, args.Repo, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		body := h.prBody(ctx, owner, args.Repo, userID, cmp.Or(strings.TrimSpace(args.Body), "Change: "+title)+files, "")
		open := h.ghClient.CreatePullRequest
		if args.Draft {
			open = h.ghClient.CreateDraftPullRequest
		}
		prURL, err := open(ctx, owner, args.Repo, base, head, title, body)
		if err != nil {
			return fmt.Sprintf("Error opening the pull request: %v", err), true
		}
		callLogger(userID, channelID).Info("opened a pull request", logs.URLAttr(prURL), logs.BranchAttr(head), baseAttr(base), draftAttr(args.Draft))
		return fmt.Sprintf("Pull request created: %s", prURL) + labelNote(labelPR(ctx, h.ghClient, prURL, labels)), true

	case ToolCommentOnPullRequest:
		args, errMsg := parseToolArgs[struct {
			Repo        string   `json:"repo"`
			Number      int      `json:"number"`
			URL         string   `json:"url"`
			Body        string   `json:"body"`
			Attachments []string `json:"attachments"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		owner, err := h.ghClient.ResolveOwner(ctx)
		if err != nil {
			return fmt.Sprintf("Error resolving owner: %v", err), true
		}
		if args.URL != "" {
			prOwner, prRepo, prNum, parseErr := github.ParsePRURL(args.URL)
			if parseErr != nil {
				return fmt.Sprintf("Error parsing PR URL: %v", parseErr), true
			}
			owner, args.Repo, args.Number = prOwner, prRepo, prNum
		}
		body := strings.TrimSpace(args.Body)
		if args.Repo == "" || args.Number <= 0 || body == "" {
			return "Error: pass body with repo and number, or with url.", true
		}
		files, errMsg := h.repoAttachments(ctx, owner, args.Repo, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		commentURL, err := h.ghClient.CommentOnPullRequest(ctx, owner, args.Repo, args.Number, github.SignComment(body+files, h.repoMark(ctx, owner, args.Repo, userID)))
		if err != nil {
			return fmt.Sprintf("Error commenting on PR #%d: %v", args.Number, err), true
		}
		callLogger(userID, channelID).Info("commented on a pull request", logs.RepoAttr(owner, args.Repo), logs.PullRequestAttr(args.Number))
		return fmt.Sprintf("Comment posted on PR #%d in %s/%s: %s", args.Number, owner, args.Repo, commentURL), true

	default:
		return "", false
	}
}

func bareGitHubNames(vals []string) []string {
	var out []string
	for _, v := range vals {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v[strings.LastIndex(v, "/")+1:], "@")
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func formatOpenPRs(owner string, prs []github.OpenPullRequest, limit int, byUpdated bool, linesContaining string, read int, unread, truncated []string) string {
	var sb strings.Builder
	if len(prs) == 0 {
		fmt.Fprintf(&sb, "No open pull requests match the filters in the %d repos read.\n", read)
	} else {
		order := "oldest first"
		if byUpdated {
			order = "most recently updated first"
		}
		fmt.Fprintf(&sb, "Open pull requests matching the filters in %d repos (%d), %s:\n", read, len(prs), order)
		if len(prs) > limit {
			fmt.Fprintf(&sb, "Showing the first %d; raise limit or narrow the filters to see the rest.\n", limit)
			prs = prs[:limit]
		}
		for _, pr := range prs {
			draft := ""
			if pr.Draft {
				draft = " [draft]"
			}
			fmt.Fprintf(&sb, "\n• %s#%d%s: %s\n", pr.Repo, pr.Number, draft, pr.Title)
			fmt.Fprintf(&sb, "  Author: %s · Created: %s · Updated: %s · Base: %s\n",
				pr.Author, pr.CreatedAt.UTC().Format(time.RFC3339), pr.UpdatedAt.UTC().Format(time.RFC3339), pr.BaseRef)
			reviewers := slices.Clone(pr.RequestedReviewers)
			for _, t := range pr.RequestedTeams {
				reviewers = append(reviewers, "@"+owner+"/"+t)
			}
			if len(reviewers) > 0 {
				fmt.Fprintf(&sb, "  Review requested from: %s\n", strings.Join(reviewers, ", "))
			}
			if len(pr.Labels) > 0 {
				fmt.Fprintf(&sb, "  Labels: %s\n", strings.Join(pr.Labels, ", "))
			}
			fmt.Fprintf(&sb, "  URL: %s\n", pr.URL)
			if linesContaining != "" {
				if lines := github.DescriptionLinesContaining(pr.Body, linesContaining); len(lines) > 0 {
					fmt.Fprintf(&sb, "  Description lines containing %q:\n    %s\n", linesContaining, strings.Join(lines, "\n    "))
				} else {
					fmt.Fprintf(&sb, "  Description lines containing %q: none\n", linesContaining)
				}
			} else if desc := strings.Join(strings.Fields(text.StripHTML(pr.Body)), " "); desc != "" {
				fmt.Fprintf(&sb, "  Description: %s\n", text.Truncate(desc, 300))
			}
		}
	}
	if len(truncated) > 0 {
		fmt.Fprintf(&sb, "\nOnly the oldest open pull requests of %s were read; they have more than one call reads.\n", strings.Join(truncated, ", "))
	}
	if len(unread) > 0 {
		fmt.Fprintf(&sb, "\nNot read, so not checked: %s\n", strings.Join(unread, "; "))
	}
	return sb.String()
}
