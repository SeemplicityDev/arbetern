# Workflows and dashboards

Workflows and dashboards are the unattended work of a deployment: a prompt that runs on a schedule, and a page of data that refreshes itself. Nobody is present when they run, so they run as a service principal, not as a person.

## What they have in common

| Property | Meaning |
|---|---|
| `label` | A free-form group name, lower-case letters, digits and dashes. It groups items in the console, is part of the item's address (`/ui/<label>/workflow/<id>`, `/api/workflows/<label>/<id>`), and is the default service principal. |
| `run_as` | The service principal the item runs as. Empty means the label. |
| `skills` | Ids of skills pinned into the session of every run, up to 16. A skill that does not exist, or that the principal may not use, is left out and the session's harness notes say so. At most four are loaded: the first four that are left, in the order listed. |

The service principal must be declared under `services` in the access policy, with the integrations the work needs:

```json
"services": {
  "reports": { "read": ["aws", "datadog", "slack"], "write": ["slack"], "owner": "platform team" }
}
```

A run whose principal is not declared fails with `no service principal "<name>" in the access policy: add it under services, or set run_as to one that exists`. The run reaches exactly what that rule lists. Nobody is asked to confirm a write, so keep the lists short. See [ACCESS.md](ACCESS.md#service-principals-and-run_as).

Each run is one session of kind `workflow` or `dashboard`, visible on the console's Sessions page with its harness, transcript and tool calls. It is idle after 10 minutes, lives at most 90 minutes, and does not use the planner. See [SESSIONS.md](SESSIONS.md).

Who may change, pause or delete workflows and dashboards in the console and over the API is the `automation_admin` role. Starting a run (**Run now**, **Render**, **Re-render**) is also open to the people the item's service principal lists under `trigger` in the access policy. Everyone who may use the console can read them.

## Workflows

A workflow is a prompt, or an ordered list of task prompts, with a trigger.

| Field | Meaning |
|---|---|
| `id` | Stable identifier, unique within the label. |
| `name`, `short_name`, `description` | What the console shows. |
| `cron` | For scheduled workflows: a 5-field cron expression in UTC (`0 5 * * *`, `*/15 * * * *`, `0 5 * * 0-4`), or `@daily`, `@hourly`, `@every 1h`. |
| `prompt` | The work, in plain language. Say where the result goes, for example a Slack channel id. |
| `tasks` | Instead of `prompt`: a list of `{ "name": ..., "prompt": ... }`. The tasks run in order in one session, so each sees what the earlier ones did. The first task that fails ends the run. |
| `trigger` | `{ "type": "schedule" }` (the default), `{ "type": "manual" }`, or `{ "type": "on_success", "ref": "<label>/<id>" }` / `on_failure` to run after another workflow. |
| `model` | A label (`haiku`, `sonnet`, `opus`, `fable`) or an Anthropic model ID for this workflow's runs; an older ID runs on its family's current model. Empty uses the general tier (`MODEL_GENERAL`). |
| `run_as`, `skills` | As above. |
| `enabled` | `false` pauses it. |

Behaviour:

- **Scheduling** happens on the replica that holds the scheduling lease. When that replica starts and a workflow's most recent expected run is later than its last run, it runs once to catch up.
- **Failures.** After 3 failed runs in a row a workflow disables itself and records why; re-enabling it clears that. A run that ended because its pod was lost or never started is not counted as a failure.
- **History.** Each workflow keeps its last 20 runs (`WORKFLOW_RUN_HISTORY`), with the result and duration of each task.
- **Run now.** The button on the workflow's page, or `POST /api/workflows/<label>/<id>/run`, which answers 202 and runs in the background.

Routes:

| Method and path | Behaviour |
|---|---|
| `GET /api/workflows` | List; `?label=` narrows it. |
| `GET /api/workflows/<label>/<id>` | One workflow with its run history. |
| `PATCH /api/workflows/<label>/<id>` | Change fields. |
| `DELETE /api/workflows/<label>/<id>` | Delete. |
| `POST /api/workflows/<label>/<id>/run` | Run now. |

New workflows come from a git repository: see [GITOPS.md](GITOPS.md). A session cannot create, change or start a workflow; it can list and find them (`arbetern` read) and delete one (`arbetern` write, confirmed by the person).

## Dashboards

There are two kinds.

**A sources dashboard** (`kind` empty or `sources`) is a list of read-only data sources that arbetern queries itself on `sync_interval`, with the deployment's credentials and without a session. The source types are `jira_search`, `confluence_search`, `salesforce_query`, `chorus_list_conversations`, `datadog_search_logs`, `datadog_list_monitors`, `datadog_query_metrics` and `github_list_prs`. A session creates one with the `create_dashboard` tool, which needs `arbetern` write; it can also come from git.

**A prompt dashboard** (`kind: "prompt"`) is defined like a workflow: a prompt that describes how a report is put together. Each render is a session of the dashboard's service principal, and its answer is stored as Markdown.

- Every `{{VAR}}` placeholder in the prompt is an input. A dashboard with inputs is a template: from its page a person fills in the inputs and presses **Render**, and the result is stored as an instance at `/ui/<label>/dashboard/<id>-<slug>`.
- An instance, and a prompt dashboard without placeholders, renders again on its `sync_interval`.

| Field | Meaning |
|---|---|
| `id`, `name`, `short_name`, `description` | As for workflows. |
| `kind` | `sources` (default) or `prompt`. |
| `sync_interval` | A Go duration from `30s` to `24h`; `5m` when empty. |
| `sources` | Sources dashboards: `{ "name", "type", "args" }` per source. |
| `prompt` | Prompt dashboards: the report prompt. |
| `run_as`, `skills` | Prompt dashboards: as above. |

Routes:

| Method and path | Behaviour |
|---|---|
| `GET /api/dashboards` | List; `?label=` narrows it. |
| `GET /api/dashboards/<label>/<id>` | The dashboard with its latest data or report. |
| `PATCH /api/dashboards/<label>/<id>` | Set `run_as` and `skills` of a prompt dashboard. |
| `DELETE /api/dashboards/<label>/<id>` | Delete. |
| `POST /api/dashboards/<label>/<id>/render` | Render a prompt dashboard with the given inputs. |

Each dashboard has a page at `/ui/<label>/dashboard/<id>`.

## Where they are stored

Descriptors, run history and the latest data live in the state bucket under `workflows/<label>/<id>.json` and `dashboards/<label>/<id>.json`. See [STATE.md](STATE.md).

Items managed from git are marked as such in the console: their definition is read-only there, and git is the source of truth.
