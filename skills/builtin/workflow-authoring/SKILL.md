---
name: workflow-authoring
description: Use when the request is to create, build or schedule a recurring workflow or scheduled job, such as a daily scan, a periodic report to a Slack channel, or a check that runs on a cron schedule.
integrations: [slack]
---

# Scheduled workflow authoring

Build it; do not open with a long list of questions. Use these defaults unless the person says otherwise:

- Channel to read from: the channel the request came from.
- Channel to post to: the channel id the person names, otherwise the current channel.
- Repositories: the GitHub organisation the integration is installed on (list_org_repos gives the non-archived repositories when the workflow has to scan "our codebase"). Prefer an organisation the person names.
- Output: a report posted to the channel with post_slack_message. No ticket unless asked.
- Create the workflow directly with create_workflow, not through a GitOps repository.

Schedule: translate to cron in UTC. "Daily at 2am" is `0 2 * * *`, "every 6 hours" is `0 */6 * * *`, "every morning" is `0 8 * * *`.

The workflow's `prompt` must be self-contained, because a scheduled run cannot ask anyone a question. Spell out every anchor: the exact channel ids, the organisation or repositories, the time window ("messages from the last 24 hours"), the output channel, and a clear pass/fail report format.

Ask one round of questions only when a critical anchor is missing and cannot be defaulted, for example "post to a channel" with no channel named and no current channel to fall back on.
