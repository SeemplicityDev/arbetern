# Sensitive integrations

Mark an integration or an MCP connector sensitive when its results must never
reach the [state bucket](STATE.md). They are then kept in memory only: in the
session pod that asked, in the model's context, and in the replica that relays
the answer.

## Marking one

- **An integration**: list its access-policy id in the chart's
  `state.sensitiveIntegrations` (`SENSITIVE_INTEGRATIONS`, comma-separated):

  ```yaml
  state:
    sensitiveIntegrations: [postgres, clickhouse, databricks]
  ```

  The server logs the list at startup and warns about an id that matches no
  configured integration. The **Connections** page marks the integration
  **Sensitive**. A capability counts as its integration: marking
  `postgres` covers `postgres-lookup` and `postgres-config`, marking
  `clickhouse` covers `clickhouse-lookup` and `clickhouse-diagnose`, and marking
  `databricks` covers `databricks-data` (see
  [DATABASES.md](DATABASES.md#capabilities)).
- **A connector**: tick **Sensitive** in its form under **Connections → Connectors**
  (`"sensitive": true` in `POST /api/mcp` or `PATCH /api/mcp/<id>`). It takes
  effect without a restart: at once on the replica that saved it, and within
  30 seconds on the others, when they next reload connectors.

## What changes

**Every session but a person's console chat and a dashboard may be offered their tools.**
- A Slack thread relays its answers straight from memory.
- A workflow delivers through its own tools, such as `post_slack_message`. When
  a run reads a sensitive integration, the workflow's history keeps "(Not kept:
  this answer used data from a sensitive integration.)" as that run's result.
- A session an [API key](ACCESS.md#sessions-a-key-opens) opens delivers through
  its own tools too, such as a comment on a pull request. It reaches only the
  integrations the key was granted, and once it reads a sensitive one, the
  script that opened it can no longer read the answer from the session's events.
- A [project](PROJECTS.md) delivers through its pull requests, its Slack channel
  and its Jira issues, which get a session's report in full. Once the session
  has read a sensitive integration, the project's ledger keeps the report's
  status, the branch and the pull request's title, and "(Not kept: this answer
  used data from a sensitive integration.)" for the rest. A follow-up round
  reads the description from the pull request. The session cannot add to project
  memory. Without a pull request, a channel or an issue, only the status is left.
- A person's console chat reads its answers back from the bucket, and a dashboard
  stores its output by design. Neither is ever offered a sensitive tool.
- A person's own [MCP client](GATEWAY.md) is never offered one either: what it reads goes to
  a model provider of that person's own, and not to the deployment's.
- A dashboard source that reads a sensitive integration fails with an error on
  its next sync and keeps no data.

**A session that reads one is marked before the read.** The gateway records
the integration's id in the session's `sensitive` list before it runs the call.
If that record cannot be written, the call is not made. The list only grows
for the rest of the session.

**From then on, the session stores no text.**
- What is no longer stored: the model's text, notes, what each tool was called
  with, tool error messages and the turn's final answer. The events in
  `sessions/<id>/events/` record that they were withheld. The arguments of a
  call to a sensitive tool are never stored, whether its event arrives before
  or after the session is marked.
- What stays: the prompt each turn started with (the person's own words), tool
  names, outcomes, the exit status of a command, step counts and times.
- The console's transcript says "Not stored" in place of the withheld text, and
  the session page lists the sensitive integrations it read. Another session
  that [reads it](SESSIONS.md#sessions-that-know-each-other) finds no more than
  that either.
- The session hands no more [files](SESSIONS.md#attachments) over, and what it
  has [not pushed](SESSIONS.md#changes-that-were-not-pushed) when it ends is not
  kept, since either could carry what it read into the bucket. The files it handed over before
  the read stay. One that was still coming in is removed again; a bucket that
  keeps versions holds its bytes as an older version, out of reach of every
  arbetern API, until the lifecycle rule clears it a day later.

**Answers still reach the thread.** The replica that receives the session's
events posts the answer from memory, as before.

**The audit log keeps arguments by shape.** A sensitive call, and every later
call of a session that made one, records its arguments as `<N bytes
withheld>`, because they can carry what the read returned: the figures a later
`post_slack_message` sends, for example. The SQL tools record a statement's
fingerprint instead.

**Per-person memory keeps the question only.** The turn is remembered with
"(Not kept: this answer used data from a sensitive integration.)" in place of
the answer, and that is what the vector index embeds. A later plan therefore
does not see the withheld answer either. The same goes for a later session of
the same Slack thread, which was shown the earlier answer and may repeat it.

**Cached results stay in the replica's memory.** Anything a sensitive tool
keeps for later calls of the same session, such as a Datadog aggregate, stays
in that replica's memory for up to six hours. Another replica, or a restart,
does not find it.

## What it does not cover

- What reaches Slack, a thread's answer or a workflow's posts: Slack keeps it.
- What a workflow, a project or an API key's session writes elsewhere, such as a
  pull request or a Jira comment: that service keeps it, for everyone who can
  read it there, and arbetern reads it back like any other text of that service.
- The model provider, which receives tool results the way it receives any
  other. It is always the deployment's own provider: once a session has read a
  sensitive integration, neither it nor a later session of its Slack thread runs
  on a person's [subscription](SUBSCRIPTIONS.md). An answer that another session
  finds in Slack with a search is text of Slack like any other.
- The session pod, which holds its conversation on its own volumes until the
  pod ends.
- What was stored before the integration was marked. Unmarking one applies to
  new sessions; a session already marked stays marked.
