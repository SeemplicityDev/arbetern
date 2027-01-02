# Workflows and dashboards

Workflows and dashboards are the unattended work of a deployment: a prompt that runs on a schedule, and a page of data that refreshes itself. Nobody is present when they run, so they run as a service principal, not as a person.

## What they have in common

| Property | Meaning |
|---|---|
| `label` | The team that owns the item, in lower-case letters, digits and dashes. It groups items in the console, is part of the item's address (`/ui/<label>/workflow/<id>`, `/api/workflows/<label>/<id>`), and is the default service principal. Changing it moves the item with everything it has: see [Changing a label](#changing-a-label). |
| `run_as` | The service principal the item runs as. Empty means the label. |
| `skills` | Ids of skills pinned into the session of every run, up to 16. A skill that does not exist, or that the principal may not use, is left out and the session's harness notes say so. At most four are loaded: the first four that are left, in the order listed. |

The service principal must be declared under `services` in the access policy, with the integrations the work needs:

```json
"services": {
  "reports": { "read": ["aws", "datadog", "slack"], "write": ["slack"] }
}
```

A run whose principal is not declared fails with `no service principal "<name>" in the access policy: add it under services, or set run_as to one that exists`. The run reaches exactly what that rule lists. Nobody is asked to confirm a write, so keep the lists short. See [ACCESS.md](ACCESS.md#service-principals-and-run_as).

Each run is one session of kind `workflow` or `dashboard`, visible on the console's Sessions page with its harness, transcript and tool calls. It is idle after 10 minutes, lives at most 90 minutes, and does not use the planner. See [SESSIONS.md](SESSIONS.md).

The `workflow_admin` role creates, changes, pauses and deletes workflows in the console and over the API, and the `dashboard_admin` role changes and deletes dashboards. Starting a run (**Run now**, **Render a report**, **Refresh now**) is also open to the people the item's service principal lists under `trigger` in the access policy. Everyone who may use the console can read them, except a dashboard that names its [viewers](#viewers).

## Workflows

A workflow is a prompt, or an ordered list of task prompts, with a trigger.

| Field | Meaning |
|---|---|
| `id` | Stable identifier, unique within the label. |
| `name`, `short_name`, `description` | What the console shows. |
| `cron` | For scheduled workflows: a 5-field cron expression in UTC (`0 5 * * *`, `*/15 * * * *`, `0 5 * * 0-4`), or `@daily`, `@hourly`, `@every 1h`. |
| `prompt` | The work, in plain language. Say where the result goes, for example a Slack channel id. The integrations whose tools it names, such as `search_jira_issues`, are the first the run [has at hand](SESSIONS.md#tools-on-request). |
| `tasks` | Instead of `prompt`: a list of `{ "name": ..., "prompt": ... }`. The tasks run in order in one session, so each sees what the earlier ones did. The first task that fails ends the run, unless it continues on error. A task can also be read-only, end with a checked result and have a time limit: see [Read-only tasks and checked results](#read-only-tasks-and-checked-results). A task can run a script instead of a prompt: see [Run tasks](#run-tasks). A task can do parts of its work side by side: see [Subagents](#subagents). |
| `inputs` | Values a run takes, each `{ "name", "description", "default" }`. See [Inputs](#inputs). |
| `items` | Where a run finds its own input when it is given none. See [Items](#items). |
| `trigger` | `{ "type": "schedule" }` (the default), `{ "type": "manual" }`, or `{ "type": "on_success", "ref": "<label>/<id>" }` / `on_failure` to run after another workflow. |
| `model` | The model of this workflow's runs: a model family (`haiku`, `sonnet`, `opus`, `fable`, or another family of [`MODELS`](CONFIGURATION.md#models)), which runs on that family's current release, a Claude model ID (an older ID runs on its family's current release) or the `id` of a model in `MODELS`. Empty, or a name that is not on offer, uses the cheapest model for standard requests; the run's page then says so. |
| `size` | The pod size of each run: `code` gives it a shell and a workspace, as a coding request gets, and is what a run needs to check out a repository or drive a browser ([BROWSER.md](BROWSER.md)); empty or `light` answers through tools only. Nothing is read from the prompt: a workflow that works in a checkout must say `code`. |
| `run_as`, `skills` | As above. |
| `enabled` | `false` pauses it: no schedule, no catch-up and no run started by another workflow. Run now still starts it, so a workflow can be tried before it is enabled. |

Behaviour:

- **Scheduling** happens on the replica that holds the scheduling lease. When that replica starts and a workflow's most recent expected run is later than its last run, it runs once to catch up. An interval such as `@every 15m` counts from the workflow's last run, so it keeps its pace when scheduling moves to another replica.
- **The time.** Every prompt of a run opens with the time the run started, in UTC and to the second, so a prompt can speak of "the last 15 minutes" or "yesterday". The run's instructions tell no time, which keeps them the same from one run to the next.
- **Runs less than an hour apart.** A run that starts within 55 minutes of the run before it has the model provider keep its instructions and tool definitions ready for an hour, so that the next run reads them at a small part of the price where it would pay for them in full. Nothing has to be set for it: see [SESSIONS.md](SESSIONS.md#what-every-model-call-carries).
- **Failures.** After 3 failed runs in a row a workflow disables itself and records why; re-enabling it clears that. A run that ended because its pod was lost or never started is not counted as a failure.
- **History.** Each workflow keeps its last 20 runs (`WORKFLOW_RUN_HISTORY`), with the result and duration of each task.
- **Questions about a run.** Under a message a run posted in Slack, people can ask about that run by mentioning the bot, also once it has ended. The session that answers is told what the run did and can read its steps: see [SESSIONS.md](SESSIONS.md#sessions-that-know-each-other).
- **Run now.** The button on the workflow's page, or `POST /api/workflows/<label>/<id>/run`, which answers 202 and runs in the background, also while the workflow is paused. A workflow with inputs asks for their values first.

### Inputs

`inputs` lists the values a run takes, at most 8:

```json
"inputs": [
  { "name": "issue", "description": "One Jira key to work on instead of the oldest new one.", "default": "" },
  { "name": "dry_run", "description": "true writes nothing.", "default": "true" }
]
```

- A name is lower-case letters, digits and underscores, starting with a letter.
- `{{name}}` in the prompt and in every task prompt is replaced by the run's value. Other `{{…}}` text is left as it is.
- Run now sets the values: the console asks for them, and the API takes `{"inputs": {"issue": "SUP-1"}}`. A value is one line of at most 200 characters. A name the workflow does not declare is refused with 400.
- A scheduled run, a run started by another workflow and a value left empty use the default.
- The run history shows the values each run was given or found, without the defaults. A run cut short and resumed keeps them.

### Items

`items` lets a run that has no value for one input find it, without a model and without a session:

```json
"items": { "source": "jira", "query": "project = SUP AND labels IS EMPTY ORDER BY created ASC", "input": "issue", "once": false, "within": "48h" }
```

| Field | Meaning |
|---|---|
| `source` | `jira` (a JQL query), `freshdesk` (a ticket search in Freshdesk's own syntax, such as `type:'Incident'`) or `slack` (the messages posted in one channel). arbetern reads it with the deployment's own credentials. |
| `query` | The query. For Jira, order it in the JQL, oldest first. Freshdesk tickets and Slack messages are taken oldest first. For Slack: `in:<channel id>`, then `from:<user or bot id>` for each poster whose messages count, all of them when there is none; ids, not names. |
| `input` | The declared input each item fills: a Jira key, a Freshdesk ticket number, or the link to a Slack message. |
| `match` | A regular expression in Go's RE2 syntax: items whose text it does not match are left out. The text is a Jira issue's summary, a Freshdesk ticket's subject, or a Slack message as the Slack tools show it: its text, then each attachment's title and link on one line and the attachment's text below. |
| `once` | `true` runs each item once: it is remembered when its run starts, for 30 days. Leave it `false` when the work itself marks the item, for example with a Jira label the query excludes. |
| `within` | A Go duration such as `6h`: items created longer ago are left out, so a new workflow does not sweep a backlog. Required for `freshdesk`, whose search takes whole days, and for `slack`, so a run never reads a channel's whole history. |

A run without a value for `input` reads the source first and takes the first item that is due. With none, nothing runs: a scheduled tick records nothing, and Run now records that there was nothing to do. One item per run; the next tick takes the next. A source that cannot be read shows on the workflow as its last error, with the time and the cause, until a later read succeeds. It does not count as a failed run. A run given a value, for example by Run now, does not read the source.

A run works on its item and changes no other item of that source, whether it found the item or was given it. The gateway refuses a write that names another item, such as `freshdesk_add_note` on a different ticket, and the audit log records the refusal. Reads are not limited, nor are writes to other integrations, such as opening a Jira issue for a Freshdesk ticket. Slack items do not limit where a run posts: the service's `channels` in the access policy do.

A Slack source reads the channel's top-level messages and replies sent to the channel, never other replies in threads, and leaves out Slack's own notices about the channel, such as someone joining it. The Slack app must be a member of the channel. With `once`, each message is worked on once, so a workflow can act on every alert a monitoring tool posts, scheduled every minute: a tick with no new message starts no session.

```json
"inputs": [{ "name": "alert", "description": "The link to one alert message." }],
"items": { "source": "slack", "query": "in:C0123456789 from:B0123456789", "match": "(?m)^\\[(Re-)?Triggered", "input": "alert", "once": true, "within": "2h" },
"cron": "* * * * *"
```

### Run tasks

A task with `run` instead of `prompt` is a script. The session's pod runs it without the model, and its exit status decides the task: 0 succeeds, anything else fails. Use it for work whose verdict must not depend on a model's judgement, such as a test suite, and whose cost must not grow with how much it checks.

```json
"size": "code",
"tasks": [
  { "name": "checks", "run": "git clone --depth 1 https://github.com/acme/app-checks.git\n/opt/checks/bin/pytest -q app-checks/tests", "timeout": "40m", "continue_on_error": true },
  { "name": "report", "prompt": "Post the results of the checks to …" }
]
```

| Field | Meaning |
|---|---|
| `run` | The script, at most 64 KiB. It runs with `bash -eo pipefail`, so it stops at the first command that fails, unless its first line is a `#!` line, which names the interpreter: `#!/opt/checks/bin/python`, `#!/usr/bin/env python3`. |
| `timeout` | How long it may run, as a Go duration from `1m` to `80m`. The default is `30m`. A script that runs past it is stopped, with every process it started, and the task fails. |

- The workflow needs `size: code`: only a code session has a shell and a workspace. A run task cannot take `result_schema`.
- The script runs in the workspace, as the pod's user, on the pod's read-only image. It can write to the workspace, `$HOME` and `$TMPDIR`.
- Its output is the task's transcript, shown as it is written, up to 256 KiB. The run history keeps the last 8 KiB as the task's result.
- The model's conversation does not include the script: a later prompt task sees what the script left in the workspace, so write what it needs to a file there and name the file in its prompt.
- `read_only` and `continue_on_error` work as for a prompt task. After a task that did not finish, a prompt task is told why in its prompt, and a run task in `ARBETERN_PREVIOUS_FAILURE`.
- Inputs are environment variables, `INPUT_` and the name in upper case: `INPUT_TICKET` for `ticket`. `{{name}}` is not replaced in a script, so a value never becomes part of its code. Quote the variables, as for any value that comes from outside.

A script reaches what the model would, through the gateway and under the same rules: the run's service principal, the access policy, `read_only`, and the audit log.

| To | Use |
|---|---|
| Call a tool | `arbetern-session tool <name> '<arguments as a JSON object>'`, or `-` to read the arguments from standard input. Any tool the principal may use can be called. It prints the tool's text and exits 0, 1 when the tool failed or was refused, and 2 when the call could not be made. |
| Hand a file over | `arbetern-session attach <file> [<file> ...]` keeps a file the script made, such as a test report or a recording, with the run's session ([SESSIONS.md](SESSIONS.md#attachments)). It prints the file's name and links and exits 0, 1 when a file was refused, and 2 when one could not be sent. |
| Clone a repository | `git clone https://github.com/<owner>/<repo>.git`. Git goes through the gateway, which needs `github` read for the principal. |
| Push a branch | `git push origin HEAD:refs/heads/<branch>`, with `github` write for the principal: a new branch of any name, or one that a run of this workflow created. |
| Drive the browser | Playwright for Python and pytest in `/opt/checks`, with the gateway as the proxy and the session's sign-in: see [BROWSER.md](BROWSER.md#scripts). |
| Install what a repository's checks need | `uv`, `pip` and other package managers fetch through the gateway when the principal has `downloads`: see [DOWNLOADS.md](DOWNLOADS.md). |
| Run a service the checks need | `docker` and `docker compose`, where code sessions have a container engine: see [CONTAINERS.md](CONTAINERS.md). |

The variables a script gets besides its inputs:

| Variable | Value |
|---|---|
| `ARBETERN_GATEWAY_URL`, `ARBETERN_SESSION_TOKEN` | The gateway and the session's token, which `arbetern-session tool`, `arbetern-session attach` and git use. |
| `ARBETERN_PREVIOUS_FAILURE` | Why the task before this one did not finish, when it continued on error. Unset otherwise. |
| `ARBETERN_BROWSER_PROXY`, `ARBETERN_BROWSER_STATE` | When the session has the browser: the proxy, and the Playwright storage state file that holds the sign-in. |
| `HTTPS_PROXY`, `SSL_CERT_FILE` and the like | When the session has downloads: what makes package managers fetch through the gateway. See [DOWNLOADS.md](DOWNLOADS.md#what-a-command-sees). |
| `DOCKER_HOST` | When the session has a container engine. See [CONTAINERS.md](CONTAINERS.md). |
| `HOME`, `TMPDIR` | Writable directories of the pod. |
| The session image's `session_env` | Such as `PLAYWRIGHT_BROWSERS_PATH`. See [SESSIONS.md](SESSIONS.md#tools). |

In a descriptor, `run_path` loads the script from a file next to it, as `prompt_path` loads a prompt ([GITOPS.md](GITOPS.md)).

### Read-only tasks and checked results

These task fields shape a run that investigates first and writes afterwards:

```json
"tasks": [
  { "name": "investigate", "prompt": "…", "read_only": true, "continue_on_error": true,
    "result_schema": { "type": "object", "required": ["verdict"], "properties": { "verdict": { "enum": ["bug", "not_a_bug"] } } } },
  { "name": "write-back", "prompt": "Write the accepted result to …" }
]
```

- `read_only`: while the task runs, every tool that writes is refused, connector tools included, and so is a git push. Reads work as usual, a clone included.
- `result_schema`: the task ends by calling the session tool `submit_result` with `{"result": {...}}`. The result is checked against this JSON Schema (draft 2020-12, regular expressions in Go's RE2 syntax) when it is submitted, and a refusal lists every violation with the nearest `description` in the schema, so give each rule one that says what it asks for. After 3 refusals the task fails. A task that ends without an accepted result is reminded twice, then fails. The schema must describe an object and cannot refer to other documents; arbetern adds it and these rules to the task's prompt. arbetern records only whether a result was accepted; the next task reads the result from the session's conversation. The call's arguments reach the audit log like any tool call's, withheld once the session has read a sensitive integration.
- `continue_on_error`: when the task fails, the run goes on, and the next task's prompt starts with `The previous task, <name>, did not finish: <reason>.` The run succeeds if the remaining tasks do.
- `when`: the name of an input. The task runs only in a run given `true` for it, and is left out of the others, run history included. The first task always runs, so it takes no `when`.
- `timeout`: a Go duration from `1m` to `80m`. A prompt task that runs past it, reminders to submit its result included, is stopped and fails with `task <n> ran past its timeout of <duration> and was stopped`. With `continue_on_error`, the next task is told so and can act on it, for example raise the alarm itself when an investigation did not finish in time. Without it, a prompt task has no limit of its own.

A task that reports on its run can say what the run cost: the session tool `session_usage`, listed in every workflow session, answers with the model calls, tool calls and tokens so far, and their cost at the prices of the Usage page.

### Subagents

A prompt task can do parts of its work side by side. `subagents` says how many may run at once, from 1 to 6. A task that does not set it has none:

```json
{ "name": "check", "prompt": "Run the checks in plan.json. They do not depend on each other. Write results.json with the result and the proof of each.",
  "subagents": 4, "timeout": "28m" }
```

A subagent is a conversation of its own in the same session. The task starts them with the tool `subagents_run`: it takes a list of parts, each with a name and a prompt, and answers once all of them have ended, with what each one answered. Parts beyond the number that may run at once wait for their turn, in order.

Use them where the parts do not need each other's results and take several steps each: the checks of a plan, one question about many repositories, or the logs, the metrics and the data of one incident. They do not help where a step needs the one before it. The model decides what to hand out, so say in the prompt which parts are independent and what each of them has to report.

- **The same rules.** A subagent runs as its task does, with the same service principal, model and tools, under the same `read_only` and on the same item. It reaches nothing the task does not.
- **The same pod.** Subagents share the workspace, the browser and the pod's memory with the task. No two should change the same files or work in the same checkout, and pages in the browser belong to one of them.
- **A context of its own.** A subagent sees the prompt it was given and nothing else of the task. What it reads stays with it: the task gets its answer, at most 8 KiB of it and less when a call has more than five parts.
- **Limits.** The steps and tokens of subagents count as the task's. A task keeps a fifth of its time and its steps for itself: subagents still at work by then are stopped, and the task finishes with what they had found. In a task without a `timeout`, a call ends after 30 minutes.
- **No life of their own.** A task that ends or is stopped ends its subagents first. A subagent starts no others, and a script starts none.

`SESSIONS_MAX_SUBAGENTS` caps the number for a deployment, and `0` turns subagents off ([CONFIGURATION.md](CONFIGURATION.md#sessions)). A task that asks for more runs with what is allowed, and its session's notes say so. They also need a session image as new as the server: with an older one, the task does all of its work in its own conversation.

The session's page lists each subagent among the steps of its task, and opens to what it was asked, its own steps and its answer.

Routes:

| Method and path | Behaviour |
|---|---|
| `GET /api/workflows` | List; `?label=` narrows it. Each workflow comes without its run history and its last result, and with `recent`: how its 14 newest runs ended, newest first, each `done` or `failed`. |
| `POST /api/workflows` | Create one from the fields above; `id` and `short_name` are generated. Answers 201 with the workflow. |
| `GET /api/workflows/<label>/<id>` | One workflow with its run history. |
| `PATCH /api/workflows/<label>/<id>` | Change fields; a new `label` moves it, and `"items": null` removes `items`. |
| `DELETE /api/workflows/<label>/<id>` | Delete. |
| `POST /api/workflows/<label>/<id>/run` | Run now, optionally with `{"inputs": {...}}`. |

A workflow is made by hand, with **New workflow** on the console's Workflows page or over the API, or comes from a git repository: see [GITOPS.md](GITOPS.md). Made by hand, it needs a `label`, a `name`, a `prompt` or `tasks` and, when it is scheduled, a `cron`. Creating it starts no run: the first one comes with its trigger, or with Run now. The console's form leaves out `inputs`, `items` and the rules of a task, such as `read_only`, `when` or `timeout`; set those over the API, and an edit in the form keeps them.

A session cannot create, change, start or delete a workflow. It can list and find them (`arbetern` read), and each one synced from git shows the file it came from, so a session asked for a new workflow writes its descriptor next to the others and opens a pull request. One workflow starts another through an `on_success` or `on_failure` trigger.

## Dashboards

There are two kinds.

**A sources dashboard** (`kind` empty or `sources`) is a list of read-only data sources that arbetern queries itself on `sync_interval`, with the deployment's credentials and without a session. The source types are `jira_search`, `confluence_search`, `salesforce_query`, `chorus_list_conversations`, `datadog_search_logs`, `datadog_list_monitors`, `datadog_query_metrics` and `github_list_prs`. A session creates one with the `create_dashboard` tool, which needs `arbetern` write; it can also come from git.

**A prompt dashboard** (`kind: "prompt"`) is defined like a workflow: a prompt that describes how a report is put together. Each render is a session of the dashboard's service principal, and its answer is stored as Markdown.

- Every `{{VAR}}` placeholder in the prompt is an input. A dashboard with inputs is a template: from its page a person presses **Render a report** and fills in the inputs, and the result is stored as an instance at `/ui/<label>/dashboard/<id>-<slug>`.
- An instance, and a prompt dashboard without placeholders, renders again on its `sync_interval`.

**Refresh now** on a dashboard's page runs its usual sync at once, in the background, and leaves its schedule as it is. It is refused (409) while a sync of that dashboard runs on any replica, so a second click does not start a second session. A template with inputs has no such button: its instances have it.

| Field | Meaning |
|---|---|
| `id`, `name`, `short_name`, `description` | As for workflows. |
| `kind` | `sources` (default) or `prompt`. |
| `sync_interval` | A Go duration from `30s` to `24h`; `5m` when empty. |
| `sources` | Sources dashboards: `{ "name", "type", "args" }` per source. |
| `prompt` | Prompt dashboards: the report prompt. |
| `run_as`, `skills` | Prompt dashboards: as above. |
| `viewers` | Who is shown the dashboard; empty shows it to everyone who may use the console. See [Viewers](#viewers). |

### Viewers

A dashboard that sets `viewers` is shown only to them. Anyone else does not find it in the list, the search or the `list_dashboards` and `find_dashboard` tools, and gets 403 from its API routes, which is what its page then shows. Its render sessions record the same viewers, so their transcripts are kept from everyone else too. A `state_viewer` sees every dashboard, since the state view shows the stored data anyway.

Each entry is an access-policy subject (`group:<id>`, `user:<id>`, `email:<address>`, `domain:<domain>`, `*`) or `role:<role>`, such as `role:dashboard_admin`. An API key is a viewer only through a `role:` entry its permission set stands for, and an unattended run is never one. An instance follows the viewers of its template.

```json
{ "id": "team-review", "label": "qa", "kind": "prompt", "viewers": ["group:S0123456789", "role:dashboard_admin"] }
```

Routes:

| Method and path | Behaviour |
|---|---|
| `GET /api/dashboards` | List; `?label=` narrows it. |
| `GET /api/dashboards/<label>/<id>` | The dashboard with its latest data or report. |
| `PATCH /api/dashboards/<label>/<id>` | Move it to a new `label`; set `run_as` and `skills` of a prompt dashboard. |
| `DELETE /api/dashboards/<label>/<id>` | Delete. |
| `POST /api/dashboards/<label>/<id>/render` | Render a prompt dashboard with the given inputs. |
| `POST /api/dashboards/<label>/<id>/refresh` | Sync it now, in the background (202); 409 while a sync of it runs. |

Each dashboard has a page at `/ui/<label>/dashboard/<id>`.

## Changing a label

A label is part of an item's address, so changing it moves the item to a new address. Everything else goes along: its run history, its enabled or paused state, its last run and result, its data or report, its creation fields, its source and, for a prompt dashboard, every instance rendered from it. Nothing is left under the old label.

- **An item from git.** Change `label` in its descriptor and merge. The next sync moves it. See [GITOPS.md](GITOPS.md#changing-a-label). The console and the API refuse to change the label of an item from git, and say so.
- **An item made in the console.** Open it, press **Edit**, change **Team** and save: the page then opens the item at its new address. Over the API, send `PATCH /api/workflows/<label>/<id>` or `PATCH /api/dashboards/<label>/<id>` with `{"label": "<new label>"}`, alone or with other changes; it takes the `workflow_admin` or `dashboard_admin` role. An instance of a prompt dashboard moves with its template, and on its own only once its template is gone.

A move is refused:

- while the item runs, or for a dashboard while it or one of its instances refreshes (409; try again once that has finished);
- when the new label already holds an item with the same id (409);
- for an enabled workflow, or a prompt dashboard, without `run_as`, when the new label is not a service principal in the access policy (400, with the message a save gives). Set `run_as` in the same change to keep the service it runs as.

After a move:

- The schedule carries on at the new address. A run that was due while it moved runs once, as after a restart.
- Workflows that run after it (`on_success` or `on_failure` with its old `<label>/<id>` as `ref`) are pointed at the new address.
- A run queued before the move, or interrupted and resumed after it, runs at the new address.
- Search finds it under the new label after the catalogue's next sync, within 5 minutes.
- Its old console address says where it went. Links to the old address elsewhere, such as in Slack messages, are not rewritten.

## Where they are stored

Descriptors, run history and the latest data live in the state bucket under `workflows/<label>/<id>.json` and `dashboards/<label>/<id>.json`. See [STATE.md](STATE.md).

Items managed from git are marked as such in the console: their definition is read-only there, and git is the source of truth.
