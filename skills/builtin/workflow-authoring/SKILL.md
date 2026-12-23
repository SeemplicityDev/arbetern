---
name: workflow-authoring
description: Use when the request is to create, build or schedule a recurring workflow or scheduled job, such as a daily scan, a periodic report to a Slack channel, or a check that runs on a cron schedule.
integrations: [slack]
---

# Scheduled workflow authoring

No tool creates a workflow. It is a JSON descriptor in a git repository that arbetern syncs: write the descriptor and propose it as a pull request. It starts running within one sync after the merge. A workflow admin can also make one by hand, with **New workflow** on the console's Workflows page.

Build it; do not open with a long list of questions. Use these defaults unless the person says otherwise:

- Channel to read from: the channel the request came from.
- Channel to post to: the channel id the person names, otherwise the current channel.
- Repositories: the GitHub organisation the integration is installed on (list_org_repos gives the non-archived repositories when the workflow has to scan "our codebase"). Prefer an organisation the person names.
- Output: a report posted to the channel with post_slack_message. No ticket unless asked.
- Label: the team that owns the work. The workflow runs as that team's service principal.

Where it goes: list_workflows shows each synced workflow's file as `owner/repo@branch:path`. Add the new descriptor in the same directory and copy the shape of a neighbour: `id` (new, lower-case letters, digits and hyphens), `label`, `name`, `short_name`, `description`, `cron`, `model` when the neighbours set one, and the prompt, inline or in a `<short_name>-prompt.md` file that `prompt_path` names. Push a branch and open the pull request with open_pull_request. When this session has no checkout of that repository, or may not write to it, give the person both files and the path instead. When no workflow shows a file, give them the values for the console's form: name, label, cron, prompt, and `size: code` when the work needs a repository checkout.

Schedule: translate to cron in UTC. "Daily at 2am" is `0 2 * * *`, "every 6 hours" is `0 */6 * * *`, "every morning" is `0 8 * * *`.

Reacting to each new message in a channel, such as an alerts channel: take the messages as items instead of polling in the prompt. Declare an input for the message's link, add `"items": {"source": "slack", "query": "in:<channel id> from:<poster id>", "match": "<regular expression>", "input": "<that input>", "once": true, "within": "2h"}`, and schedule it every minute (`* * * * *`). A tick with no new message starts no session.

The workflow's prompt must be self-contained, because a scheduled run cannot ask anyone a question. Spell out every anchor: the exact channel ids, the organisation or repositories, the time window ("messages from the last 24 hours"), the output channel, and a clear pass/fail report format.

Ask one round of questions only when a critical anchor is missing and cannot be defaulted, for example "post to a channel" with no channel named and no current channel to fall back on.
