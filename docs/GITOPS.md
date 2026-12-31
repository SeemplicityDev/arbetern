# GitOps sync (workflows, dashboards, projects and skills)

arbetern can keep its workflow, dashboard, project and skill registries in sync
with directories of JSON descriptors checked into a GitHub repository. Once
enabled, the running pod polls the configured remote on a fixed interval
and reconciles every JSON descriptor under `<basePath>` into
the registry: creating new entries, applying edits to existing
ones, and (optionally) pruning entries that have been removed from git.

For what a workflow or a dashboard is, what a label is and how `run_as` and
`skills` work, see [WORKFLOWS.md](WORKFLOWS.md). For projects, see
[PROJECTS.md](PROJECTS.md), and for how a session uses skills, the
[README](../README.md#context-what-a-session-knows).

The four syncers are independent — you can enable any of them, against the
same or different repositories. GitOps-managed entries are flagged in the
console: their pages show a banner linking back to the source file, and the
API rejects edits and deletes on gitops-managed objects (toggling the
`enabled` flag of a workflow or a project is the one allowed mutation; a skill
from git has none). The label of a workflow or a dashboard is changed in git
too: see [Changing a label](#changing-a-label).

Entries made by hand live next to the synced ones and stay editable in the
console. The syncer neither changes nor prunes them, unless a descriptor names
the label and `id` of one (for a project or a skill, its `id`): the file then
takes that entry over, with its history.

This turns workflow management into a normal pull-request flow: someone
opens a PR adding `arbetern/workflows/aws-daily-cost.json` with
`"label": "platform"`, it gets reviewed and merged, and within one poll
interval (default 5 minutes) the running arbetern instance picks it up and
starts ticking the workflow.

---

## Repository layout

```
arbetern/
├── workflows/
│   ├── aws-daily-cost.json
│   ├── jira-bug-autofix.json
│   ├── jira-bug-autofix-prompt.md
│   ├── ticket-triage.json
│   └── support/
│       ├── refund-review.json
│       └── refund-review-prompt.md
├── dashboards/
│   ├── account-summary.json
│   └── infra-overview.json
├── projects/
│   ├── nightly-errors.json
│   └── nightly-errors-goal.md
└── skills/
    ├── incident-write-ups.json
    └── incident-write-ups.md
```

- Top-level paths default to `arbetern/workflows`, `arbetern/dashboards`,
  `arbetern/projects` and `arbetern/skills` but can be relocated via
  `basePath` / `*_GITOPS_BASE_PATH`. The syncers can target different base
  paths and even different repos.
- Each `*.json` file under the base path, directly or in a folder, is one
  workflow, dashboard, project or skill. The file *name* is purely cosmetic —
  the syncer keys off the item's label and its JSON `id` field, and off the
  `id` alone for a project or a skill. Other files, such as prompt files or a
  README, are read only when a descriptor references them.
- Each workflow and dashboard has a label (`platform`, `support`, …): a
  free-form group name, set in the descriptor's `label` field. It is also the
  service principal the item runs as, unless the descriptor sets `run_as`. See
  [Labels](#labels).
- Folders group descriptors for the people who read the repository. See
  [Folders](#folders).

### Folders

Descriptors may sit in folders below the base path, up to three levels deep,
such as `arbetern/workflows/support/`. A folder means nothing to arbetern: its
name is not a label, and each descriptor still names its own `label`. A
relative path in a descriptor, such as `prompt_path`, resolves against the
descriptor's own folder, so keep a prompt file beside its descriptor.

- When two files name the same label and `id`, the one nearer the base path
  wins.
- A poll lists at most 32 folders. One deeper than three levels, one past that
  count, or one GitHub would not list is not read, and while a folder is unread
  no item is pruned or reported missing, with `prune` on or off. The poll names
  such folders, and the items they hold back, in one log line:

```json
{"level":"WARN","msg":"folders were not read: a sync reads a limited depth and number of them, and only those it can list","component":"workflows/gitopssync","folders":["arbetern/workflows/a/b/c/d/"],"depth":3,"path":"arbetern/workflows","limit":32,"kept_items":["<label>/<id>"]}
```

Earlier releases took the label of a descriptor in `<basePath>/<label>/` from
the folder's name. A descriptor written for that layout has no `label`, so it
is skipped with a log line that names it, and the item it synced is kept as
it was. Set `label` to the folder's name, in place or after moving the file:
the next poll updates the stored item, with its run history and enabled state,
and changes its `source_ref`.

### Labels

Projects and skills have no label, so this section and
[Changing a label](#changing-a-label) are about workflows and dashboards.

- A descriptor takes its `label` field. When `label` is absent, its `run_as`
  is the label.
- A label is lowercase letters, digits and hyphens, at most 63 characters,
  starting with a letter or digit. A `run_as` that is not a valid label (one
  with `:` or `/`, for example) cannot stand in for one: set `label`.
- A descriptor with neither, or with an invalid label, is skipped with a
  log line, `a file is skipped: it could not be used`, that has its `path` and
  the `error`. What it synced before stays as it is.
- When two files name the same label and `id`, the first one read wins and
  the other is logged as a duplicate.

### Moving files

A stored item is identified by its label and its `id`, or by its `id` alone
when it is a project or a skill, not by its path.
Renaming a descriptor keeps the stored item, its run history and its enabled
state as long as its label and `id` stay the same: the next poll updates its
`source_ref` and prunes nothing. A label that changes moves the item, as
the next section describes. A file whose `id` changes is a different item:
the old one is pruned (with `prune` on) and a new one starts without
history. Moving a descriptor into or out of a folder is a rename: see
[Folders](#folders).

### Changing a label

Change `label` in the descriptor, and the next poll moves the stored item to
the new label before it applies the descriptor. The item keeps everything it
has: its run history, its enabled or paused state, its last run and result,
its creation fields and, for a prompt dashboard, the instances rendered from
it. Nothing is pruned and nothing is created twice, with `prune` on or off,
and the file may be renamed in the same change. An item synced from a label
folder by an earlier release moves the same way once its old file there is
gone or names its label: while that file is there without a label, it cannot
be used, and the move waits as described below.

A poll moves an item when the descriptor names an `id` under a label that
holds no item yet, and exactly one item synced from git has that `id` under
a label git no longer gives it. It logs `an item moved with its history`, with
the new `<label>/<id>` in `item` and the old one in `moved_from`, counts the
moves in its summary line, and lists them in the sync status under `moved`
(old `<label>/<id>` to new), with `moved_at`; the status keeps the moves of
the last poll that made any. Otherwise:

- A workflow that is running, or a dashboard that is refreshing, is not
  moved: the poll fails for that item, keeps it where it is, and moves it on
  a later poll.
- When the descriptor the item was last synced from could not be read or
  used on this poll, the item stays where it is and nothing is created under
  the new label until a poll reads it.
- When several items synced from git have the `id` under other labels, none
  of them is moved: the new label gets a new item, without history.
- When the new label already holds an item with that `id` that did not come
  from git, the poll fails for that item and changes neither.

Workflows whose `trigger.ref` names the old `<label>/<id>` are pointed at the
new one. A descriptor in git is the source of truth for its own trigger, so
change the `trigger.ref` of every descriptor that names a moved workflow in
the same change, or the next poll sets it back to the old address.

To change the label of an item made in the console, see
[WORKFLOWS.md](WORKFLOWS.md#changing-a-label).

Paths are not rewritten when files move:

- A relative `prompt_path` resolves against the folder the descriptor is in,
  so a descriptor moved to another folder needs its prompt file moved in the
  same change. Until it is found, the descriptor is skipped and the item it
  names is kept as it was.
- A repository path written out in full, in a repo-absolute `prompt_path` or
  inside a prompt (for example a prompt that reads another file with
  `get_file_content`), still points at the old location. Update it in the
  same change.

## File format

### Workflows

Each workflow JSON has the same shape as the stored registry descriptor,
minus run-history fields (which are ignored on read and preserved across
reconciles).

```json
{
  "id": "0123456789abcdef",
  "label": "platform",
  "name": "Daily AWS cost report",
  "short_name": "aws-daily-cost",
  "description": "Posts a daily AWS Cost Explorer summary to Slack at 05:00 UTC.",
  "cron": "0 5 * * *",
  "prompt": "Daily report — post to Slack channel C0123456789. ...",
  "trigger": { "type": "schedule" },
  "run_as": "reports",
  "skills": ["athena-queries"],
  "enabled": true,
  "created_by": "U0123456789"
}
```

| Field         | Required          | Notes                                                                                              |
|---------------|-------------------|----------------------------------------------------------------------------------------------------|
| `id`          | yes               | Stable identifier (also the object name in the state bucket). Lowercase letters, digits and hyphens, 1 to 63 characters, starting with a letter or digit. |
| `label`       | yes\*\*           | The item's label. \*\* Unless `run_as` gives it. Changing it moves the item: see [Changing a label](#changing-a-label). |
| `name`        | yes               | Human-readable title shown in the console.                               |
| `short_name`  | optional          | Slugified from `name` when omitted.                                                                |
| `description` | optional          | One-line description for the UI.                                                                   |
| `cron`        | optional          | Standard 5-field UTC cron expression (e.g. `0 9 * * *`) or `@daily` / `@hourly` / `@every 1h`. Empty means `@every 5m`. |
| `prompt`      | yes\*             | Natural-language prompt; `\*` either `prompt`, `prompt_path`, or `tasks` is required.              |
| `prompt_path` | optional          | Load the prompt from a companion file. See [Prompt files](#prompt-files) below. Wins over `prompt` if both are set. |
| `tasks`       | yes\*             | Ordered list of `{name, prompt}` for multi-step (subflows) workflows. A task may set `prompt_path` instead of `prompt`, resolved like the workflow's own, and `read_only`, `result_schema`, `continue_on_error`, `when` and `timeout`: see [WORKFLOWS.md](WORKFLOWS.md#read-only-tasks-and-checked-results). `subagents` lets it do parts of its work side by side: see [Subagents](WORKFLOWS.md#subagents). A task may run a script instead, from `run` or from a companion file in `run_path`, with an optional `timeout`: see [Run tasks](WORKFLOWS.md#run-tasks). |
| `inputs`      | optional          | Values a run takes, `{name, description, default}` each. See [WORKFLOWS.md](WORKFLOWS.md#inputs). |
| `items`       | optional          | Where a run finds its own input. See [WORKFLOWS.md](WORKFLOWS.md#items). |
| `model`       | optional          | Model for this workflow's runs: a model family (`sonnet`, `opus`, `haiku`, `fable`, or another family of [`MODELS`](CONFIGURATION.md#models)), which runs on that family's current release, a Claude model ID (an older ID runs on its family's current release) or the `id` of a model in `MODELS`. Empty uses the cheapest model for standard requests. |
| `size`        | optional          | Pod size of the workflow's runs: `code` (a shell and a workspace) or `light`, the default. See [WORKFLOWS.md](WORKFLOWS.md). |
| `run_as`      | optional          | Service principal the workflow runs as. Empty means the label. It must be declared under `services` in the access policy. It is also the label when `label` is not set. |
| `skills`      | optional          | Ids of skills pinned into every run's session.                                                     |
| `trigger`     | optional          | `{ "type": "schedule" }` (default), `manual`, `on_success`/`on_failure` (with `"ref":"<label>/<id>"`). |
| `enabled`     | optional          | Defaults to `true`.                                                                                |
| `created_by`  | optional          | Slack user ID; surfaced in the UI for attribution.                                                 |

Run-history fields like `last_run`, `runs`, `consecutive_failures`,
`disabled_reason` are silently ignored on read — feel free to leave them
out, or to commit a registry-exported file as-is.

#### Prompt files

For long-form prompts it can be cleaner to keep the markdown next to the
descriptor instead of escaping it into a JSON string. Set `prompt_path`
to one of:

- **Relative to the descriptor** — `"./jira-bug-autofix-prompt.md"`,
  `"prompt.md"`, `"../shared/triage.md"`. Resolved against the directory
  the descriptor lives in, the base path.
- **Repo-absolute** — `"/arbetern/shared/prompt.md"`. Treated
  as a path from the source repo's root.
- **Cross-repo URL** — `"https://github.com/<owner>/<repo>/blob/<branch>/<path>"`.
  arbetern's GitHub access (its GitHub App or `GITHUB_TOKEN`) fetches it,
  so it must be able to read the target repo; an App must be installed on
  it. Branch names containing slashes are not supported.

```jsonc
{
  "id": "a1b2c3d4e5f60718",
  "label": "platform",
  "name": "Jira Bug Auto-Fix",
  "short_name": "jira-bug-autofix",
  "description": "Polls Jira every hour for open ENG tickets ...",
  "cron": "0 * * * 0-4",
  "prompt_path": "./jira-bug-autofix-prompt.md",
  "trigger": { "type": "schedule" },
  "enabled": true
}
```

When the file is fetched, its contents become the workflow prompt and
are persisted into the workflow's stored descriptor in the state bucket under
the usual `prompt` field — `prompt_path` is purely a source-of-truth
indirection for git, never written back to the stored state. If both `prompt` and
`prompt_path` appear in the same descriptor, `prompt_path` wins and a
warning is logged. Resolution failures (missing file, 404, escapes repo
root) skip the workflow on that reconcile, which keeps it as it was. They are
logged as `a file is skipped: it could not be used` with the file's `path` and
the `error`, and the sync status lists the descriptor with the reason.

A task's `run_path` resolves the same way and becomes the task's `run`,
over any `run` beside it, so a script can live next to the descriptor as
an ordinary `.sh` or `.py` file.

This indirection is **gitops-only**. Workflows created or edited via the
UI / HTTP API continue to use the inline `prompt` field exactly as
before.

### Dashboards

Dashboard files have the dashboards-registry shape, with runtime fields
(`data`, `last_sync`, `last_error`, `markdown`) ignored on read.

```json
{
  "id": "infra-overview",
  "label": "platform",
  "name": "Infra overview",
  "short_name": "infra-overview",
  "description": "Cluster + cost rollup, refreshed every 15 minutes.",
  "kind": "sources",
  "sync_interval": "15m",
  "sources": [
    { "name": "open_bugs", "type": "jira_search", "args": { "jql": "project = ENG AND type = Bug AND resolution = Unresolved" } },
    { "name": "open_prs", "type": "github_list_prs", "args": { "repo": "acme-api", "state": "open" } }
  ],
  "created_by": "U0123456789"
}
```

| Field           | Required    | Notes                                                                              |
|-----------------|-------------|------------------------------------------------------------------------------------|
| `id`            | yes         | Stable identifier; same character set as workflows.                                |
| `label`         | yes\*\*     | As for workflows. A `sources` dashboard cannot set `run_as`, so it needs `label`. |
| `name`          | yes         | Human-readable title.                                                              |
| `short_name`    | optional    | Slugified from `name` when omitted.                                                |
| `description`   | optional    | One-line description for the UI.                                                   |
| `kind`          | optional    | `"sources"` (default) or `"prompt"` for a prompt-driven dashboard.                 |
| `sync_interval` | optional    | Go duration (`5m`, `15m`, `1h`, …). For `prompt` instances this is the auto-refresh cadence. Defaults to the registry default. |
| `sources`       | yes\*       | `sources` dashboards only: array of `{name, type, args}` refreshed on every sync.  |
| `prompt`        | yes\*       | `prompt` dashboards only: the report prompt. `\*` `sources` OR (`prompt`/`prompt_path`) is required for its kind. |
| `prompt_path`   | optional    | `prompt` dashboards: load the prompt from a companion file (relative to the descriptor). Wins over `prompt`. |
| `run_as`        | optional    | `prompt` dashboards: service principal the renders run as. Empty means the label. It is also the label when `label` is not set. |
| `skills`        | optional    | `prompt` dashboards: ids of skills pinned into every render's session.             |
| `viewers`       | optional    | Who is shown the dashboard: access-policy subjects or `role:<role>`. Empty shows it to everyone. See [WORKFLOWS.md](WORKFLOWS.md#viewers). |

**Prompt dashboards (`kind: "prompt"`)** are defined like a workflow. Any
`{{VAR}}` placeholder in the `prompt` (e.g. `{{TENANT}}`) becomes a declared
**input**. The GitOps descriptor is a *template*: it is not rendered itself.
From the dashboard's page in the console a person fills in the inputs and
presses **Render a report**, which substitutes the values, runs the prompt as a session
of the dashboard's service principal, and stores the Markdown output as a
per-input **instance** under `/ui/<label>/dashboard/<id>-<slug>`. Instances (and
placeholder-free prompt dashboards) **auto-refresh** on their `sync_interval`.

### Projects

A project file has the fields listed in
[PROJECTS.md](PROJECTS.md#creating-a-project), with the defaults and the checks
of the console. `goal_path` and `instructions_path` load the two long texts from
companion files.

```json
{
  "id": "nightly-errors",
  "name": "Nightly errors",
  "description": "Keeps the error log of the API empty.",
  "goal_path": "./nightly-errors-goal.md",
  "repo": { "owner": "acme", "name": "api" },
  "signal": { "type": "datadog", "sites": ["us"], "query": "service:api status:error" },
  "run_as": "projects",
  "review": { "follow_up": true, "draft": true },
  "limits": { "max_open_prs": 2 },
  "interval": "1h",
  "created_by": "U0123456789"
}
```

These fields differ from the console, or exist only here:

| Field               | Required | Notes                                                                                  |
|---------------------|----------|----------------------------------------------------------------------------------------|
| `id`                | yes      | Stable identifier; same character set as workflows.                                    |
| `goal_path`         | optional | Load `goal` from a companion file, resolved as in [Prompt files](#prompt-files). Wins over `goal` if both are set. |
| `instructions_path` | optional | The same for `instructions`.                                                           |
| `repo.base_branch`  | optional | Left out, it follows the repository's default branch, which every poll looks up.       |
| `enabled`           | optional | Left out, a new project starts enabled and the console decides from then on. `false` pauses the project on every poll. `true` resumes a project the file had paused; one that was paused in the console, or that paused itself after failed dispatches, stays paused until a person presses **Resume**. |
| `created_by`        | optional | Slack user ID or email address, shown on the project's page. Read when the project is created. |

- **A field that does not exist is refused**, so a misspelled limit cannot
  quietly leave the default in place. The runtime fields of a stored project,
  such as `stats` and `last_tick`, are ignored.
- **What the console would refuse is refused here too**: an unknown skill, a
  query Jira rejects, or a `run_as` the access policy does not declare, unless
  `enabled` is `false`. The project keeps what it was last synced with, the sync
  status names the file and the reason, and every poll tries again.
- **Bringing a project from the console into git.** Give the descriptor the
  project's own `id`, which its console address ends with. The next poll takes
  the project over with its tasks, statistics and notes. This prints the
  descriptor of a stored project:

```sh
curl -sS -H "Authorization: Bearer $ARBETERN_API_KEY" "https://ai.example.local/api/projects/$PROJECT_ID" \
  | jq '{id, name, description, goal, instructions, skills, connectors, run_as, repo, signal,
         session, review, notify, conventions, limits, interval} | with_entries(select(.value != null))'
```

### Skills

A skill file has what the console's **New skill** form asks for, with the same
checks. `instructions_path` loads the text from a companion file, so it can be
written and reviewed as Markdown.

```json
{
  "id": "incident-write-ups",
  "name": "Incident write-ups",
  "description": "Use when someone asks for a write-up of an incident.",
  "instructions_path": "./incident-write-ups.md",
  "audience": ["group:S0123456789"],
  "integrations": ["datadog"],
  "created_by": "U0123456789"
}
```

| Field               | Required | Notes                                                                                  |
|---------------------|----------|----------------------------------------------------------------------------------------|
| `id`                | yes      | Stable identifier; same character set as workflows. The skill's page is `/ui/skill/<id>`, and `skills` of a workflow, dashboard or project names it. The id of a built-in skill is refused. |
| `name`              | yes      | At most 80 characters.                                                                 |
| `description`       | optional | When the skill applies, in at most 240 characters. The planner reads it to decide whether a request needs the skill. |
| `instructions`      | yes\*    | What a session is told, as plain text or Markdown, up to 16 KiB. \* Or `instructions_path`. |
| `instructions_path` | optional | Load `instructions` from a companion file, resolved as in [Prompt files](#prompt-files). Wins over `instructions` if both are set. |
| `audience`          | optional | Who is offered the skill: [access-policy subjects](ACCESS.md) such as `group:S0123456789` or `domain:example.com`. Left out, everyone is, and the sessions of every project are given it too. |
| `integrations`      | optional | Ids of the integrations the skill needs. Only a session that can reach them is offered it, and one that loads it [lists their tools first](SESSIONS.md#tools-on-request). Leave out what the skill can do without: the session finds those tools on request, and nobody loses the skill over them. |
| `enabled`           | optional | `false` disables the skill. Left out, it is enabled. The console cannot switch a skill from git on or off. |
| `created_by`        | optional | Slack user ID or email address, shown on the skill's page. Read when the skill is created. |

- **A field that does not exist is refused**, so a misspelled `audience` cannot
  quietly offer the skill to everyone. The runtime fields of a stored skill,
  such as `created_at`, are ignored.
- **A project refuses a skill id it does not know.** When both arrive in one
  merge, the project can show as failed until the poll after the skill's.
- **Bringing a skill from the console into git.** Give the descriptor the
  skill's own `id`, which the address of its page ends with. The next poll takes
  the skill over with everything the file says, `audience` and `enabled`
  included: a file without them enables the skill and offers it to everyone.
  This prints the descriptor of a stored skill:

```sh
curl -sS -H "Authorization: Bearer $ARBETERN_API_KEY" "https://ai.example.local/api/skills/$SKILL_ID" \
  | jq '{id, name, description, instructions, audience, integrations, enabled} | with_entries(select(.value != null))'
```

## Reconcile semantics

Every poll the syncer looks up the commit its branch points at and reads
everything from that commit, so a merge that lands during a poll is picked up
whole by the next one. While the branch has not moved, it reconciles with what
it already read, and only files behind a cross-repo URL are fetched again. It:

1. Lists `<basePath>` and its folders: see [Folders](#folders).
2. Reads every `*.json` it found, parses it, and keys the result by
   `(label, id)`, or by `id` for projects and skills.
3. Moves every item whose label changed in git to its new label. See
   [Changing a label](#changing-a-label).
4. For each desired item, calls the registry's `Upsert` — either creating a
   new item or applying any field that differs (a content fingerprint
   skips no-op writes so the stored JSON and the schedule are not
   bounced when nothing changed). A workflow or a dashboard whose service
   principal is not declared in the access policy is still synced, with a
   warning in the sync status and the log, and fails when it runs. A new or
   changed project with such a principal is refused; one whose principal left
   the policy later gets the warning.
5. If `prune` is enabled, finds every locally-stored item that was
   previously synced from this source (`source = "gitops"`) but is no
   longer present in git, and deletes it. An item whose file could not
   be read or parsed on this poll is not deleted, and neither is one whose
   `id` is named by a file that could not be used: it is kept as it is until
   a poll reads its file again or finds it gone. While a folder is unread,
   nothing is deleted. With `prune` disabled, missing-from-git
   items are left in place, still read-only in the console, and a warning is
   logged.

Pruning a project does what **Delete** does in the console: its running
sessions are closed and its tasks, statistics and notes are removed, while its
pull requests stay on GitHub. A project in the middle of a tick is deleted by a
later poll. A pruned skill is no longer offered to any session, and a workflow,
dashboard or project that names it runs without it.

If GitHub answers 404 for the base path, the poll creates, changes and
deletes nothing, with `prune` on or off, and fails with
`base path "<path>" not found in <owner>/<repo>@<branch>, or the repository is not readable: nothing was pruned`,
which the sync status shows. GitHub gives that answer for a path that does not
exist, and also for a repository that arbetern's GitHub access can no longer
read, for example after the GitHub App was removed from it, so a 404 is never
taken to mean that every item left git. A branch that does not exist fails the
poll too, with GitHub's `No commit found`. To remove every item, keep the base
path with no descriptor in it, for example with only a README: git does not
keep an empty directory.

Items created by the syncer are tagged `source = "gitops"` and
`source_ref = "<owner>/<repo>@<branch>:<path-in-repo>"`. The UI surfaces
this so reviewers know which items are git-managed.

> **Local edits will be overwritten.** If a gitops-managed workflow's
> prompt or cron is changed any other way, the syncer reverts it on the
> next tick. Toggling `enabled` is the one
> exception — the syncer respects whatever the file in git says, but if
> you set `enabled: true` in git you can still pause the workflow from
> the UI. Re-enabling matters because re-enabling clears the
> auto-disable banner. The recommended pattern is: edit the JSON in
> git, open a PR, merge. What `enabled` does for a project or a skill is in
> [Projects](#projects) and [Skills](#skills).

> **Protect the branch.** Whoever can change the descriptors decides what runs
> unattended, as which service principal, and what other people's sessions are
> told, without holding a role in arbetern. Require a review on the branch the
> syncers read.

## Configuration

Each syncer has its own block under `values.yaml`. They are independent
— enable any of them. Env-var equivalents follow the same pattern:
swap the `WORKFLOWS_` prefix for `DASHBOARDS_`, `PROJECTS_` or `SKILLS_` to
address the other syncers.

| Helm key                                  | Env var                          | Default                 | Notes                                                                |
|-------------------------------------------|----------------------------------|-------------------------|----------------------------------------------------------------------|
| `workflows.gitops.enabled`                | (implicit)                       | `false`                 | Enables the workflows syncer when `repo` is also set.                |
| `workflows.gitops.owner`                  | `WORKFLOWS_GITOPS_OWNER`         | bot's resolved owner    | Org or user that owns the repo.                                      |
| `workflows.gitops.repo`                   | `WORKFLOWS_GITOPS_REPO`          | (required)              | Repository name (no owner).                                          |
| `workflows.gitops.branch`                 | `WORKFLOWS_GITOPS_BRANCH`        | repo default branch     | Branch to read.                                                      |
| `workflows.gitops.basePath`               | `WORKFLOWS_GITOPS_BASE_PATH`     | `arbetern/workflows`    | Top-level path inside the repo.                                      |
| `workflows.gitops.interval`               | `WORKFLOWS_GITOPS_INTERVAL`      | `5m`                    | Go duration. Minimum 30 s.                                           |
| `workflows.gitops.prune`                  | `WORKFLOWS_GITOPS_PRUNE`         | chart `true`, variable unset `false` | Delete synced workflows that disappear from git. |
| `dashboards.gitops.enabled`               | (implicit)                       | `false`                 | Enables the dashboards syncer when `repo` is also set.               |
| `dashboards.gitops.owner`                 | `DASHBOARDS_GITOPS_OWNER`        | bot's resolved owner    |                                                                      |
| `dashboards.gitops.repo`                  | `DASHBOARDS_GITOPS_REPO`         | (required)              |                                                                      |
| `dashboards.gitops.branch`                | `DASHBOARDS_GITOPS_BRANCH`       | repo default branch     |                                                                      |
| `dashboards.gitops.basePath`              | `DASHBOARDS_GITOPS_BASE_PATH`    | `arbetern/dashboards`   |                                                                      |
| `dashboards.gitops.interval`              | `DASHBOARDS_GITOPS_INTERVAL`     | `5m`                    | Go duration. Minimum 30 s.                                           |
| `dashboards.gitops.prune`                 | `DASHBOARDS_GITOPS_PRUNE`        | chart `true`, variable unset `false` | Delete synced dashboards that disappear from git. |
| `projects.gitops.enabled`                 | (implicit)                       | `false`                 | Enables the projects syncer when `repo` is also set. Needs `projects.enabled`. |
| `projects.gitops.owner`                   | `PROJECTS_GITOPS_OWNER`          | bot's resolved owner    |                                                                      |
| `projects.gitops.repo`                    | `PROJECTS_GITOPS_REPO`           | (required)              |                                                                      |
| `projects.gitops.branch`                  | `PROJECTS_GITOPS_BRANCH`         | repo default branch     |                                                                      |
| `projects.gitops.basePath`                | `PROJECTS_GITOPS_BASE_PATH`      | `arbetern/projects`     |                                                                      |
| `projects.gitops.interval`                | `PROJECTS_GITOPS_INTERVAL`       | `5m`                    | Go duration. Minimum 30 s.                                           |
| `projects.gitops.prune`                   | `PROJECTS_GITOPS_PRUNE`          | chart `true`, variable unset `false` | Delete synced projects, with their tasks and notes, that disappear from git. |
| `skills.gitops.enabled`                   | (implicit)                       | `false`                 | Enables the skills syncer when `repo` is also set.                   |
| `skills.gitops.owner`                     | `SKILLS_GITOPS_OWNER`            | bot's resolved owner    |                                                                      |
| `skills.gitops.repo`                      | `SKILLS_GITOPS_REPO`             | (required)              |                                                                      |
| `skills.gitops.branch`                    | `SKILLS_GITOPS_BRANCH`           | repo default branch     |                                                                      |
| `skills.gitops.basePath`                  | `SKILLS_GITOPS_BASE_PATH`        | `arbetern/skills`       |                                                                      |
| `skills.gitops.interval`                  | `SKILLS_GITOPS_INTERVAL`         | `5m`                    | Go duration. Minimum 30 s.                                           |
| `skills.gitops.prune`                     | `SKILLS_GITOPS_PRUNE`            | chart `true`, variable unset `false` | Delete synced skills that disappear from git.           |

An interval that is not a positive duration, or a prune value that is not a
boolean, stops arbetern at startup.

The syncers reuse the rest of the app's GitHub access (its GitHub App or
`GITHUB_TOKEN`), so it needs `contents:read` on the source repo(s). No extra
credentials.

## Helm example

```yaml
workflows:
  gitops:
    enabled: true
    repo: <your-workflows-repo>
    basePath: arbetern/workflows
    interval: 5m
    prune: true

dashboards:
  gitops:
    enabled: true
    repo: <your-dashboards-repo>      # may be the same repo as workflows
    basePath: arbetern/dashboards
    interval: 5m
    prune: true

projects:
  enabled: true
  gitops:
    enabled: true
    repo: <your-projects-repo>        # may be the same repo too
    basePath: arbetern/projects
    interval: 5m
    prune: true

skills:
  gitops:
    enabled: true
    repo: <your-skills-repo>          # and this one
    basePath: arbetern/skills
    interval: 5m
    prune: true
```

## ConfigMap example (raw kubernetes deploy)

If you're not using the Helm chart, the same configuration as a
`ConfigMap` consumed via `envFrom`:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: arbetern-gitops
data:
  WORKFLOWS_GITOPS_REPO: "<your-workflows-repo>"
  WORKFLOWS_GITOPS_BASE_PATH: "arbetern/workflows"
  WORKFLOWS_GITOPS_INTERVAL: "5m"
  WORKFLOWS_GITOPS_PRUNE: "true"
  DASHBOARDS_GITOPS_REPO: "<your-dashboards-repo>"
  DASHBOARDS_GITOPS_BASE_PATH: "arbetern/dashboards"
  DASHBOARDS_GITOPS_INTERVAL: "5m"
  DASHBOARDS_GITOPS_PRUNE: "true"
  PROJECTS_ENABLED: "true"
  PROJECTS_GITOPS_REPO: "<your-projects-repo>"
  PROJECTS_GITOPS_BASE_PATH: "arbetern/projects"
  PROJECTS_GITOPS_INTERVAL: "5m"
  PROJECTS_GITOPS_PRUNE: "true"
  SKILLS_GITOPS_REPO: "<your-skills-repo>"
  SKILLS_GITOPS_BASE_PATH: "arbetern/skills"
  SKILLS_GITOPS_INTERVAL: "5m"
  SKILLS_GITOPS_PRUNE: "true"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: arbetern
spec:
  template:
    spec:
      containers:
        - name: arbetern
          envFrom:
            - configMapRef:
                name: arbetern-gitops
            - secretRef:
                name: arbetern-secrets   # provides the GitHub App credentials or GITHUB_TOKEN, etc.
```

## Operational notes

- Each syncer logs one `synced` line per reconcile under its own component:
  `workflows/gitopssync`, `dashboards/gitopssync`, `projects/gitopssync` or
  `skills/gitopssync`. Its attributes count what was created, updated, left
  unchanged, failed, pruned and moved, as `items_created`, `items_updated` and
  so on ([LOGGING.md](LOGGING.md)).
- A failed read of an individual file (bad JSON, a missing `id` or label, an
  error from GitHub, and so on) does not abort the rest of the tick: that
  file is logged and skipped, and what it last synced stays stored. The sync
  status lists it under `failed` with the reason, and so does the console page.
- The folders a poll did not read are named in one line per reconcile, with
  the items they keep from being pruned. See [Folders](#folders).
- Reconciles run on the replica that holds the scheduling lease. The first
  one runs as soon as that replica takes the lease.
- Status: `GET /api/workflows/_gitops` (and the same path under `dashboards`,
  `projects` and `skills`) returns the last reconcile's result, and the
  console's page of each kind shows it. `POST /api/workflows/_gitops/sync` (and
  its equivalents) starts a reconcile at once; it needs the `workflow_admin`
  role, or `dashboard_admin`, `project_admin` or `skill_admin` for the other
  kinds.
- Failures are also in the log: watch for `sync failed` from the same
  components.
