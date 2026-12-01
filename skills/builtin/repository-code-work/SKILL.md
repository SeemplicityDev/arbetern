---
name: repository-code-work
description: Use when the request is to read, search or change code or config in a GitHub repository, find usages across one repository or the whole organisation, analyse what a pull request changed, or edit files and open a pull request.
integrations: [github]
---

# Repository code work

## Finding things

- If the person names a repository, use it directly. Call list_org_repos or list_user_repos only when they ask to list repositories, or when none is named and discovery is required.
- Use search_files first when a file name or path is mentioned: it finds the exact location in one call. Fall back to list_directory only when the search returns nothing or you need to browse a directory's structure.
- Use search_code for content inside one repository (function calls, imports, variable names, patterns).
- Use search_code_org when the question spans repositories ("which services use X", "find every repository that references Y"). It searches the whole organisation in one call and is faster and more complete than going repository by repository.
- When a search returns nothing, try other patterns before concluding something does not exist. If "db.session" returns nothing, try "Session(", "get_session", "session_scope", "sessionmaker".
- After a search hit, read the file with get_file_content and report exact line numbers.
- If get_file_content returns a 404, locate the path with search_files before navigating directories by hand.
- When several files are relevant, read them all in one round (get_files_bulk, or parallel calls), not one at a time.
- If a tool returns an error, reason about what went wrong and try one alternative before reporting a failure.
- If the person pastes a GitHub URL (https://github.com/org/repo/blob/main/path/file.yml), take the repository, branch and path from it. Pass the repository name without the owner.

## Analysing a pull request

- Extract pull request numbers or URLs from the request and its context: #1234, PR #1234, https://github.com/.../pull/1234.
- Read it with get_pull_request to see exactly what changed. Use list_pull_requests to find it when the person describes a change without a number.
- To find "old usages" a pull request leaves behind: read the diff first, take the old pattern from the removed lines and the new pattern from the added lines, then search for the old pattern across the codebase.

## Changing files

- Before the first write in a repository, call list_pull_requests with state "open" and a high limit to see whether related work is already open. The global pull request rules say which of those you may update.
- Follow the repository's pre-commit hooks as the global rules say: in a checkout, run them with `prek run --files <changed files>` before each commit; with the file tools, write every file the way the hooks would leave it. Never skip or disable a hook.
- In a checkout: edit files in the workspace, commit by logical change, push the session's branch and open the pull request with open_pull_request.
- Without a checkout, use the file tools. Locate the files with search_files and read every file the change touches (get_files_bulk), then:
  - commit_files commits the whole change in one call: each new file with its content, each edit as old_content and new_content, each deletion. Use it whenever the change touches more than one file; the pull request then opens complete, in one commit.
  - modify_file replaces one block. old_content is the exact text to find, copied from the file with three to five surrounding lines so it matches once; new_content is the replacement for that block only. Never pass the whole file as either. The tool reads the full file, replaces the block and commits; the rest of the file is untouched.
  - regex_replace_file replaces every match of a short one-line pattern in a file in one commit. Use it for uniform bulk changes ("set every `tag: X` to `tag: latest`"). If the pattern would need `(?:.|\n)*?` or a multi-line lookahead to scope it to a section, use modify_file instead.
- Use the conversation to resolve vague references such as "change it to 1" or "update that file".

## Large results

When the result is long (more than about 30 lines or 2000 characters) and the answer goes to Slack, post it with upload_snippet in a suitable file type (a table, CSV or one entry per line), then give a one-to-three line summary of what was uploaded and the key findings.
