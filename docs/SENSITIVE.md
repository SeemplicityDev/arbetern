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
  configured integration. The **Integrations** page shows a `sensitive` badge
  on the integration's card. A capability counts as its integration: marking
  `postgres` covers `postgres-lookup` and `postgres-config`, and marking
  `clickhouse` covers `clickhouse-lookup` and `clickhouse-diagnose` (see
  [DATABASES.md](DATABASES.md#capabilities)).
- **A connector**: tick **Sensitive** in its form on the **Connectors** page
  (`"sensitive": true` in `POST /api/mcp` or `PATCH /api/mcp/<id>`). It takes
  effect without a restart: at once on the replica that saved it, and within
  30 seconds on the others, when they next reload connectors.

## What changes

**Only Slack threads are offered their tools.** A Slack thread relays its
answers straight from memory. The console's chat, workflows, dashboards and
projects read their output back from the bucket, or store it by design, so
their sessions are never offered a sensitive tool. A dashboard source that
reads a sensitive integration fails with an error on its next sync and keeps no
data.

**A session that reads one is marked before the read.** The gateway records
the integration's id in the session's `sensitive` list before it runs the call.
If that record cannot be written, the call is not made. The list only grows
for the rest of the session.

**From then on, the session stores no text.**
- What is no longer stored: the model's text, notes, tool error messages and
  the turn's final answer. The events in `sessions/<id>/events/` record that
  they were withheld.
- What stays: the prompt each turn started with (the person's own words), tool
  names, outcomes, step counts and times.
- The console's transcript says "Not stored" in place of the withheld text, and
  the session page lists the sensitive integrations it read.

**Answers still reach the thread.** The replica that receives the session's
events posts the answer from memory, as before.

**Per-person memory keeps the question only.** The turn is remembered with
"(Not kept: this answer used data from a sensitive integration.)" in place of
the answer, and that is what the vector index embeds. A follow-up's rewrite
therefore does not see the withheld answer either.

**Cached results stay in the replica's memory.** Anything a sensitive tool
keeps for later calls of the same session, such as a Datadog aggregate, stays
in that replica's memory for up to six hours. Another replica, or a restart,
does not find it.

## What it does not cover

- The answer posted in the Slack thread: Slack keeps it.
- The model provider, which receives tool results the way it receives any
  other.
- The session pod, which holds its conversation on its own volumes until the
  pod ends.
- The [audit log](ACCESS.md#audit-log), which keeps every call's arguments,
  such as the SQL a query ran.
- What was stored before the integration was marked. Unmarking one applies to
  new sessions; a session already marked stays marked.
