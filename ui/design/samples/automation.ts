import type { DashboardsDashboard, GitOpsAnswer, ProjectsProject, ProjectsProjectView, WorkflowsRunLog, WorkflowsWorkflow } from '../../js/api.gen.js';
import type { Ask, Made, Reads } from '../sample-api.js';
import { at, day } from './clock.js';
import { slackPost } from './slack.js';

const QUARTER = 15 * 60_000;
const fourHoursAgo = () => Date.now() - 16 * QUARTER;

function wave(scope: string, unit: string, level: number, swing: number, shift: number) {
  const from = fourHoursAgo();
  const values = Array.from({ length: 16 }, (_, i) => level + swing * Math.sin(i / 2.4 + shift));
  return {
    scope, unit,
    avg: values.reduce((sum, value) => sum + value, 0) / values.length,
    min: Math.min(...values),
    max: Math.max(...values),
    last: values.at(-1) ?? level,
    count: values.length,
    points: values.map((value, i) => [from + (i + 1) * QUARTER, value]),
  };
}

const daily = (shift: number) => Array.from({ length: 30 }, (_, i) => {
  const sessions = (i * 3 + shift) % 5;
  return { date: day(i - 29), sessions, opened: sessions % 3, merged: (sessions + shift) % 2, closed: i % 11 === shift ? 1 : 0 };
});

const WORKFLOWS: Made<WorkflowsWorkflow>[] = [
  { id: 'cert-check', label: 'platform', name: 'Certificate check', short_name: 'cert-check', description: 'Checks every public certificate and opens a ticket for those that end within 14 days.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: true, trigger: { type: 'schedule' }, cron: '0 7 * * 1', last_run: at(-3320), last_error: 'datadog: 503 from the monitors API after 3 tries', consecutive_failures: 1, skills: ['oncall-triage'], source: 'gitops', source_ref: 'acme/automation@main:arbetern/workflows/cert-check.yaml', recent: ['failed', 'done', 'done', 'done', 'done', 'failed', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'] },
  { id: 'nightly-dependency-audit', label: 'platform', name: 'Nightly dependency audit', short_name: 'nightly-dependency-audit', description: 'Lists dependencies with known advisories and opens one pull request per repository.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: true, trigger: { type: 'schedule' }, cron: '0 2 * * *', last_run: at(-740), size: 'code', source: 'gitops', source_ref: 'acme/automation@main:arbetern/workflows/nightly-dependency-audit.yaml', recent: ['done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'] },
  { id: 'oncall-alert-triage', label: 'platform', name: 'On-call alert triage', short_name: 'oncall-alert-triage', description: 'Reads each new page, checks the dashboards and posts what it finds in the incident channel.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: true, trigger: { type: 'manual' }, running: true, last_run: at(-17), inputs: [{ name: 'alert', description: 'The alert to triage, as its Datadog monitor ID.', default: '' }, { name: 'channel', description: 'Where to post.', default: 'incidents' }], items: { input: 'alert', source: 'slack', once: true, within: '2h', match: 'Triggered', query: 'in:#alerts from:Datadog' }, recent: ['done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'] },
  { id: 'weekly-cost-report', label: 'data', name: 'Weekly cost report', short_name: 'weekly-cost-report', description: 'Sums the week\'s cloud and model spend by team and posts it on Monday morning.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: true, trigger: { type: 'schedule' }, cron: '0 8 * * 1', last_run: at(-3260), model: 'sonnet', recent: ['done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'] },
  { id: 'release-notes', label: 'application', name: 'Release notes', short_name: 'release-notes', description: 'Writes the notes of a release from its merged pull requests.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: true, trigger: { type: 'on_success', ref: 'application/release-train' }, last_run: at(-8940), recent: ['done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'] },
  {
    id: 'release-train',
    label: 'application',
    name: 'Release train',
    short_name: 'release-train',
    description: 'Cuts the weekly release branch and opens the release pull request.',
    created_by: 'U0EXAMPLE02',
    created_at: at(-131653),
    enabled: true,
    trigger: { type: 'schedule' },
    cron: '0 9 * * 4',
    last_run: at(-8960),
    tasks: [
      {
        name: 'Cut the branch',
        run: `git switch -c release/$(date +%G.%V)
git push -u origin HEAD`,
        timeout: '10m',
      },
      { name: 'Open the pull request', prompt: 'Open the release pull request from the branch that was just cut. List every merged pull request since the last release.', subagents: 4 },
      { name: 'Tell the channel', prompt: 'Post the link in #releases.', continue_on_error: true },
    ],
    recent: ['done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'],
  },
  { id: 'stale-branch-sweep', label: 'application', name: 'Stale branch sweep', short_name: 'stale-branch-sweep', description: 'Deletes branches of merged pull requests that are older than 30 days.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: false, trigger: { type: 'schedule' }, cron: '0 3 * * 0', paused: true, last_run: at(-30853), recent: ['done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'] },
  { id: 'flaky-test-report', label: 'application', name: 'Flaky test report', short_name: 'flaky-test-report', description: 'Finds tests that failed and passed on the same commit this week.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: false, trigger: { type: 'schedule' }, cron: '30 */6 * * *', disabled_reason: 'Disabled after 3 failures in a row: the CI API token was refused.', consecutive_failures: 3, last_error: 'github: 401 bad credentials', last_run: at(-6373), recent: ['failed', 'failed', 'failed', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done'] },
  { id: 'warehouse-freshness', label: 'data', name: 'Warehouse freshness', short_name: 'warehouse-freshness', description: 'Checks that every source table was loaded in the last day.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: true, trigger: { type: 'schedule' }, cron: '*/15 * * * *', last_run: at(-5), recent: ['done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'done', 'failed', 'done', 'done', 'done', 'done'] },
  { id: 'new-hire-access', label: 'platform', name: 'New hire access', short_name: 'new-hire-access', description: 'Prepares the access request of a new hire from their team\'s template.', created_by: 'U0EXAMPLE02', created_at: at(-131653), enabled: true, trigger: { type: 'manual' } },
];

interface History {
  /** Minutes from one run to the next. */
  every: number;
  /** Seconds a run takes, more or less. */
  took: number;
  by?: string;
  /** What a run that went well leaves behind. */
  done: Made<WorkflowsRunLog>;
  prompt?: string;
}

const HISTORIES: Record<string, History> = {
  'platform/cert-check': {
    every: 10080, took: 205,
    done: { result: `Checked 42 certificates. 2 end within 14 days:
- api.example.com (9 days)
- files.example.com (12 days)
Opened PLAT-1042 and PLAT-1043.` },
    prompt: `List every public certificate from the load balancers and the CDN.
For each one that ends within 14 days, open a ticket for the owning team with the host, the end date and the renewal steps.
Post a short summary in #platform.`,
  },
  'platform/nightly-dependency-audit': {
    every: 1440, took: 610,
    done: { result: `Read 31 repositories. 3 dependencies have a new advisory.
Opened acme/web #812 and acme/exporter #207. acme/billing-api has an open pull request for it already.` },
    prompt: `List the dependencies of every repository that have a known advisory.
Open one draft pull request per repository that moves them to the first fixed version, unless one is open already.`,
  },
  'platform/oncall-alert-triage': {
    every: 190, took: 95, by: 'manual:api',
    done: { inputs: { alert: '1234567' }, result: 'The error rate of checkout rose at 09:12, two minutes after a release. Rolled back at 09:20 and quiet since. Posted in #incidents.' },
    prompt: `Read the monitor {{alert}} and the dashboards it links to.
Say what changed before it fired, and whether it is over. Post the answer in #{{channel}}.`,
  },
  'data/weekly-cost-report': {
    every: 10080, took: 140,
    done: { result: 'Cloud 41,200 USD, 3% less than the week before. Models 2,310 USD, 12% more. Posted in #costs.' },
    prompt: `Sum last week's cloud spend and model spend by team, and compare them with the week before.
Post the table in #costs with one line on whatever moved by more than 10%.`,
  },
  'application/release-notes': {
    every: 10080, took: 75, by: 'on_success:application/release-train',
    done: { result: 'Wrote the notes from 31 merged pull requests: 9 features, 18 fixes, 4 changes nobody will notice.' },
    prompt: 'Write the notes of the newest release from its merged pull requests. Leave out what a customer would not notice.',
  },
  'application/release-train': {
    every: 10080, took: 420,
    done: {
      tasks: [
        { name: 'Cut the branch', duration_ms: 8200, result: "Switched to a new branch 'release/2026.52'" },
        { name: 'Open the pull request', duration_ms: 361000, result: 'Opened acme/web #815 with 31 merged pull requests.' },
        { name: 'Tell the channel', duration_ms: 51800, result: 'Posted the link in #releases.' },
      ],
    },
  },
  'application/stale-branch-sweep': {
    every: 10080, took: 60,
    done: { result: 'Deleted 17 branches in 6 repositories.' },
    prompt: 'Delete the branches of merged pull requests that are older than 30 days. Leave protected branches alone.',
  },
  'application/flaky-test-report': {
    every: 360, took: 45,
    done: { result: 'No test failed and passed on the same commit.' },
    prompt: 'Find the tests that failed and passed on the same commit this week, and list them with their owners.',
  },
  'data/warehouse-freshness': {
    every: 15, took: 12,
    done: { result: 'All 58 source tables were loaded in the last day.' },
    prompt: 'Check that every source table was loaded in the last day. Say which one was not, and since when.',
  },
  'platform/new-hire-access': {
    every: 1440, took: 60,
    done: {},
    prompt: "Prepare the access request of the new hire from their team's template, and ask their manager to confirm it.",
  },
};

// A workflow's runs tell the same story as its row in the list: when it last ran, how each run ended and why one failed.
function withRuns(row: Made<WorkflowsWorkflow>): Made<WorkflowsWorkflow> {
  const history = HISTORIES[`${row.label}/${row.id}`];
  if (!history) return row;
  const runs = (row.recent ?? []).map((outcome, i): Made<WorkflowsRunLog> => ({
    started_at: new Date(Date.parse(row.last_run ?? '') - i * history.every * 60_000).toISOString(),
    duration_ms: (history.took + (i * 7) % 31) * 1000,
    triggered_by: history.by ?? 'schedule',
    ...(outcome === 'failed' ? { error: row.last_error || 'The warehouse did not answer within 60 s.' } : history.done),
  }));
  return { ...row, prompt: history.prompt ?? '', runs };
}

const PROJECTS: Made<ProjectsProject>[] = [
  {
    id: '4be07c2d915a3f68',
    name: 'Checkout errors',
    description: 'Fixes the production errors of the checkout API as Datadog reports them.',
    goal: `Fix the root cause of each production error in the checkout API with the smallest change that makes it stop.

- Reproduce the error with a test before changing code.
- Never silence an error by catching it without handling it.
- One pull request fixes one error group.`,
    instructions: '## Repository\n\nThe service is a Python 3.12 application under `services/checkout`. Run `make test-unit` before opening a pull request; the integration suite needs the payment sandbox and runs in CI only.\n\n## What not to touch\n\n- `services/checkout/payments/vault/` is owned by the payments team. Describe a needed change there in the pull request instead of making it.\n- Database migrations need a matching down-migration.\n\n## Style\n\nFollow the repository conventions skill. Log messages are sentences without a trailing period.',
    skills: ['repo-conventions', 'datadog-observability'],
    connectors: ['7c1e5b9a2d4f6083', '2a4c6e8f0b1d3579'],
    repo: { owner: 'acme', name: 'checkout-api', base_branch: 'main' },
    signal: { type: 'datadog', sites: ['us', 'eu'], query: 'service:(checkout-api OR checkout-worker) status:error env:prod', lookback: '24h' },
    session: { max_turns: 200 },
    review: { follow_up: true, draft: true, max_rounds: 5, settle_minutes: 15, auto_merge: true, auto_merge_delay_minutes: 30, merge_method: 'squash', description_check: 'CI / review' },
    notify: { slack_channel: 'C0EXAMPLE01' },
    conventions: { ticket: { project: 'CHK', issue_type: 'Bug' }, branch: 'fix/{ticket}-{title}', title: '{ticket}: {title}', labels: ['arbetern', 'bug'] },
    limits: {
      max_open_prs: 6,
      max_active_sessions: 2,
      max_sessions_per_day: 8,
      max_attempts: 2,
      cooldown_hours: 72,
      session_timeout_minutes: 0,
      recurrence_grace_hours: 0,
      recurrence_window_hours: 0,
      task_retention_days: 0,
    },
    interval: '15m',
    enabled: true,
    created_by: 'U0EXAMPLE01',
    created_at: at(-107964),
    updated_at: at(-8648),
    last_tick: at(-12),
    stats: {
      sessions: 61,
      active_sessions: 2,
      failed_sessions: 3,
      no_fix: 7,
      prs_opened: 38,
      prs_open: 5,
      prs_done: 1,
      prs_waiting: 1,
      prs_merged: 27,
      prs_closed: 6,
      merge_rate: 0.8181818181818182,
      median_merge_hours: 6.4,
      median_session_minutes: 17.5,
      lines_changed: 2914,
      error_groups: 58,
      resolved: 19,
      recurred: 3,
      resolution_rate: 0.8636363636363636,
      backlog: 6,
      rounds: 44,
      updated_at: at(-12),
      waiting: [
        {
          repo: 'acme/checkout-api',
          number: 428,
          url: 'https://github.com/acme/checkout-api/pull/428',
          title: 'CHK-2284: Do not retry a card the bank declined for good',
          question: 'Lin Chen asked in review whether a hard decline should still be retried once. That is a product decision: the old code retried every decline three times, this change never retries a hard one. Answer on the pull request and the next round follows it.',
        },
      ],
    },
  },
  {
    id: 'dependency-upgrades',
    name: 'Dependency upgrades',
    description: 'Updates the packages Dependabot reports as vulnerable in every service and web repository.',
    run_as: 'application',
    goal: `Close each open Dependabot alert of critical or high severity by updating the package to its first patched release.

Update the lock file with the package manager, never by hand. When the update breaks a test, fix the code that relied on the old behaviour.`,
    skills: ['repo-conventions'],
    connectors: ['7c1e5b9a2d4f6083'],
    repo: { owner: 'acme', include: ['*-service', 'web-*', 'checkout'] },
    signal: { type: 'dependabot', query: '', severities: ['critical', 'high'], ecosystems: ['npm', 'pip'] },
    session: { model: 'haiku' },
    review: { follow_up: true, draft: true, max_rounds: 5, settle_minutes: 15, auto_merge: true, auto_merge_delay_minutes: 30, merge_method: 'squash' },
    notify: { slack_channel: 'C0EXAMPLE03' },
    conventions: { branch: 'arbetern/{title}', labels: ['dependencies'] },
    limits: {
      max_open_prs: 10,
      max_active_sessions: 2,
      max_sessions_per_day: 6,
      max_attempts: 0,
      cooldown_hours: 0,
      session_timeout_minutes: 0,
      recurrence_grace_hours: 0,
      recurrence_window_hours: 0,
      task_retention_days: 30,
    },
    interval: '1h',
    enabled: true,
    source: 'gitops',
    source_ref: 'acme/automation@main:arbetern/projects/dependency-upgrades.json',
    created_at: at(-126788),
    updated_at: at(-11528),
    last_tick: at(-49),
    stats: {
      sessions: 143,
      active_sessions: 1,
      failed_sessions: 4,
      no_fix: 11,
      prs_opened: 121,
      prs_open: 3,
      prs_done: 1,
      prs_waiting: 0,
      prs_merged: 109,
      prs_closed: 9,
      merge_rate: 0.923728813559322,
      median_merge_hours: 3.1,
      median_session_minutes: 8.2,
      lines_changed: 6120,
      error_groups: 187,
      resolved: 96,
      recurred: 2,
      resolution_rate: 0.9795918367346939,
      backlog: 34,
      rounds: 88,
      updated_at: at(-49),
    },
  },
  {
    id: 'deprecation-warnings',
    name: 'Deprecation warnings',
    description: 'Removes the cause of each warning the workers log, one kind at a time.',
    goal: 'Remove the cause of each deprecation warning the workers log. Change the code that triggers the warning; never filter the warning out.',
    instructions: 'One pull request per kind of warning and repository. Run the tests with the warning turned into an error to prove it is gone.',
    skills: ['repo-conventions', 'python-style'],
    connectors: [],
    repo: { owner: 'acme', include: ['*-worker', 'billing-*'] },
    signal: { type: 'datadog', site: 'us', query: 'env:prod @logger.name:py.warnings', group_pattern: '(\\w+Warning): ([^.]{1,80})', lookback: '72h' },
    session: {},
    review: { follow_up: true, draft: true, max_rounds: 4, settle_minutes: 15, auto_merge: true, auto_merge_delay_minutes: 60, merge_method: 'squash', code_owner_stand_in: 'ci-reviewer[bot]' },
    notify: { slack_channel: 'C0EXAMPLE02' },
    conventions: { title_pattern: '^[A-Z].{10,70}$', description: 'session', description_markers: ['<!-- test-report -->'], labels: ['maintenance'] },
    limits: {
      max_open_prs: 5,
      max_active_sessions: 0,
      max_sessions_per_day: 4,
      max_attempts: 1,
      cooldown_hours: 0,
      session_timeout_minutes: 0,
      recurrence_grace_hours: 0,
      recurrence_window_hours: 0,
      task_retention_days: 0,
    },
    interval: '1h',
    enabled: true,
    source: 'gitops',
    source_ref: 'acme/automation@main:arbetern/projects/deprecation-warnings.json',
    created_at: at(-76356),
    updated_at: at(-2888),
    last_tick: at(-31),
    stats: {
      sessions: 22,
      active_sessions: 0,
      failed_sessions: 0,
      no_fix: 2,
      prs_opened: 18,
      prs_open: 3,
      prs_done: 1,
      prs_waiting: 0,
      prs_merged: 14,
      prs_closed: 1,
      merge_rate: 0.9333333333333333,
      median_merge_hours: 30,
      median_session_minutes: 31,
      lines_changed: 1730,
      error_groups: 26,
      resolved: 11,
      recurred: 1,
      resolution_rate: 0.9166666666666666,
      backlog: 3,
      rounds: 19,
      updated_at: at(-31),
    },
  },
  {
    id: 'e91b4a7c06d25f38',
    name: 'Support autofix',
    description: 'Takes the Jira issues of the support portal that carry the autofix label.',
    goal: 'Fix the issue as its reporter describes it, in the support portal. Ask in the pull request when the issue leaves a product decision open.',
    instructions: 'The portal is a TypeScript application. `npm test` runs the unit tests; `npm run e2e` needs a browser and runs in CI only.',
    skills: ['repo-conventions', '8b2d6e0f1a3c4d57'],
    run_as: 'application',
    repo: { owner: 'acme', name: 'support-portal', base_branch: 'develop' },
    signal: { type: 'jira', query: 'project = SUP AND labels = autofix AND statusCategory != Done ORDER BY priority DESC', done_on_merge: true },
    session: {},
    review: { follow_up: true, draft: false, max_rounds: 5, settle_minutes: 15 },
    notify: { slack_channel: 'C0EXAMPLE04' },
    conventions: { branch: '{ticket}-{title}', title: '{ticket}: {title}' },
    limits: {
      max_open_prs: 3,
      max_active_sessions: 0,
      max_sessions_per_day: 0,
      max_attempts: 0,
      cooldown_hours: 0,
      session_timeout_minutes: 0,
      recurrence_grace_hours: 0,
      recurrence_window_hours: 0,
      task_retention_days: 0,
    },
    interval: '1h',
    enabled: false,
    disabled_reason: 'auto-disabled after 3 consecutive failed dispatches. Last error: starting the session pod: pods "session-9f2c" is forbidden: exceeded quota: sessions-quota, requested: memory=6Gi, used: memory=60Gi, limited: memory=64Gi',
    consecutive_failures: 3,
    created_by: 'U0EXAMPLE03',
    created_at: at(-35913),
    updated_at: at(-428),
    last_tick: at(-428),
    last_error: 'starting the session pod: pods "session-9f2c" is forbidden: exceeded quota: sessions-quota, requested: memory=6Gi, used: memory=60Gi, limited: memory=64Gi',
    stats: {
      sessions: 11,
      active_sessions: 0,
      failed_sessions: 3,
      no_fix: 1,
      prs_opened: 7,
      prs_open: 1,
      prs_done: 0,
      prs_waiting: 0,
      prs_merged: 5,
      prs_closed: 1,
      merge_rate: 0.8333333333333334,
      median_merge_hours: 19,
      median_session_minutes: 26,
      lines_changed: 702,
      error_groups: 13,
      resolved: 0,
      recurred: 0,
      resolution_rate: 0,
      backlog: 0,
      rounds: 8,
      updated_at: at(-428),
    },
  },
];

const PROJECT_DETAILS: Record<string, Made<ProjectsProjectView>> = {
  '4be07c2d915a3f68': {
    stats: {
      sessions: 61,
      active_sessions: 2,
      failed_sessions: 3,
      no_fix: 7,
      prs_opened: 38,
      prs_open: 5,
      prs_done: 1,
      prs_waiting: 1,
      prs_merged: 27,
      prs_closed: 6,
      merge_rate: 0.8181818181818182,
      median_merge_hours: 6.4,
      median_session_minutes: 17.5,
      lines_changed: 2914,
      error_groups: 58,
      resolved: 19,
      recurred: 3,
      resolution_rate: 0.8636363636363636,
      backlog: 6,
      rounds: 44,
      daily: daily(1),
      updated_at: at(-12),
      waiting: [
        {
          repo: 'acme/checkout-api',
          number: 428,
          url: 'https://github.com/acme/checkout-api/pull/428',
          title: 'CHK-2284: Do not retry a card the bank declined for good',
          question: 'Lin Chen asked in review whether a hard decline should still be retried once. That is a product decision: the old code retried every decline three times, this change never retries a hard one. Answer on the pull request and the next round follows it.',
        },
      ],
    },
    tasks: [
      {
        id: '9fc897cbfe080867',
        fingerprint: '89888f30c6c8ff04',
        attempt: 1,
        group: {
          fingerprint: '89888f30c6c8ff04',
          service: 'checkout-api',
          kind: 'TimeoutError',
          pattern: 'payment provider did not answer within * ms',
          frame: 'services/checkout/payments/client.py:214 in charge',
          count: 1840,
          first_seen: at(-8648),
          last_seen: at(-17),
          samples: [
            {
              at: at(-17),
              message: 'payment provider did not answer within 8000 ms',
              stack: `Traceback (most recent call last):
  File "/app/services/checkout/payments/http.py", line 61, in post
    raise TimeoutError(f"payment provider did not answer within {timeout_ms} ms")
TimeoutError: payment provider did not answer within 8000 ms`,
            },
          ],
        },
        status: 'running',
        session_id: 'arb_8309ba1c8a792dde1b3c1eab288fa3c6',
        dispatched_at: at(-19),
        updated_at: at(-10),
        turns: 14,
        created_at: at(-19),
        sessions: [{ round: 0, session_id: 'arb_8309ba1c8a792dde1b3c1eab288fa3c6', status: 'running', started_at: at(-19) }],
      },
      {
        id: '143526f49efe5529',
        fingerprint: '83d5537c3e40fea5',
        attempt: 1,
        group: {
          fingerprint: '83d5537c3e40fea5',
          service: 'checkout-api',
          kind: 'KeyError',
          pattern: '\'currency\'',
          frame: 'services/checkout/api/cart.py:97 in totals',
          count: 412,
          first_seen: at(-4328),
          last_seen: at(-34),
          site: 'eu',
          samples: [
            {
              at: at(-34),
              message: '\'currency\'',
              stack: `Traceback (most recent call last):
  File "/app/services/checkout/api/cart.py", line 97, in totals
    return money.format(total, cart["currency"])
KeyError: 'currency'`,
            },
          ],
        },
        status: 'pr_open',
        session_id: 'arb_b9ae1ea0c59dc9df4e07eabf7d8e3cbb',
        posts: [slackPost('C0EXAMPLE01', at(-308))],
        exit_reason: 'completed',
        branch: 'fix/CHK-2291-cart-totals-without-currency',
        ticket: 'CHK-2291',
        ticket_url: 'https://jira.example.com/browse/CHK-2291',
        pr: {
          number: 431,
          url: 'https://github.com/acme/checkout-api/pull/431',
          title: 'CHK-2291: Give a cart without a currency the shop default',
          state: 'open',
          created_at: at(-308),
          additions: 46,
          deletions: 9,
        },
        outcome: {
          status: 'fixed',
          summary: 'A cart created by the mobile app before version 4.2 has no currency field. totals() now falls back to the shop default and a migration fills the field for open carts.',
          reported_at: at(-308),
          title: 'Give a cart without a currency the shop default',
          testing: 'Added test_totals_without_currency; make test-unit passes (412 tests).',
          branch: 'fix/CHK-2291-cart-totals-without-currency',
        },
        review: {
          phase: 'fixing',
          head: '9a0f73c008a39740cd6cf6ab2c01c6783727543e',
          ci: 'failed',
          failed_checks: ['unit-tests'],
          draft: true,
          rounds: [
            {
              n: 1,
              trigger: ['checks'],
              status: 'done',
              session_id: 'arb_91e67c790b4928d54f110f52e82beb3a',
              turns: 31,
              exit_reason: 'completed',
              dispatched_at: at(-248),
              finished_at: at(-224),
              outcome: { status: 'fixed', summary: 'The migration test used a fixed date; it now builds the cart relative to today.', reported_at: at(-224) },
            },
            { n: 2, trigger: ['feedback', 'checks'], status: 'running', session_id: 'arb_289396ac281dbbcf993658231d0adc30', dispatched_at: at(-15) },
          ],
        },
        dispatched_at: at(-338),
        updated_at: at(-15),
        turns: 58,
        learnings: 1,
        created_at: at(-338),
        sessions: [
          { round: 0, session_id: 'arb_b9ae1ea0c59dc9df4e07eabf7d8e3cbb', status: 'pr_open', exit_reason: 'completed', started_at: at(-338), finished_at: at(-308) },
          { round: 1, session_id: 'arb_91e67c790b4928d54f110f52e82beb3a', status: 'done', exit_reason: 'completed', started_at: at(-248), finished_at: at(-224) },
          { round: 2, session_id: 'arb_289396ac281dbbcf993658231d0adc30', status: 'running', started_at: at(-15) },
        ],
      },
      {
        id: '5b7d1e90c2a4f683',
        fingerprint: '0c9e2b7a41d8f365',
        attempt: 1,
        group: {
          fingerprint: '0c9e2b7a41d8f365',
          service: 'checkout-worker',
          kind: 'CardDeclined',
          pattern: 'card declined for good, attempt * of 3',
          frame: 'services/checkout/payments/retry.py:58 in run',
          count: 967,
          first_seen: at(-7208),
          last_seen: at(-1470),
          site: 'us',
          samples: [
            {
              at: at(-1470),
              message: 'card declined for good, attempt 3 of 3',
              stack: `Traceback (most recent call last):
  File "/app/services/checkout/payments/retry.py", line 58, in run
    raise CardDeclined(f"card declined for good, attempt {attempt} of {attempts}")
CardDeclined: card declined for good, attempt 3 of 3`,
            },
          ],
        },
        status: 'pr_open',
        session_id: 'arb_4d8f2a6c1e3b5079a8c6e4d2f0b1a395',
        posts: [slackPost('C0EXAMPLE01', at(-1452)), slackPost('C0EXAMPLE01', at(-203))],
        exit_reason: 'completed',
        branch: 'fix/CHK-2284-no-retry-after-a-hard-decline',
        ticket: 'CHK-2284',
        ticket_url: 'https://jira.example.com/browse/CHK-2284',
        pr: {
          number: 428,
          url: 'https://github.com/acme/checkout-api/pull/428',
          title: 'CHK-2284: Do not retry a card the bank declined for good',
          state: 'open',
          created_at: at(-1452),
          additions: 38,
          deletions: 17,
        },
        outcome: {
          status: 'fixed',
          summary: 'The worker retried every decline three times, also one the bank had made for good. It now tells the two apart by the decline code and retries only a soft one.',
          reported_at: at(-1452),
          title: 'Do not retry a card the bank declined for good',
          testing: 'Added test_hard_decline_is_not_retried; make test-unit passes (411 tests).',
          branch: 'fix/CHK-2284-no-retry-after-a-hard-decline',
        },
        review: {
          phase: 'waiting',
          head: 'c1e5a90b3d7f264852097c43a8e6f1d0b2958ce7',
          ci: 'passed',
          waiting: 'Lin Chen asked in review whether a hard decline should still be retried once. That is a product decision: the old code retried every decline three times, this change never retries a hard one. Answer on the pull request and the next round follows it.',
          rounds: [
            {
              n: 1,
              trigger: ['feedback'],
              status: 'done',
              session_id: 'arb_7e1c9b5d3f20486aa4c8e6f0d2b1937c',
              turns: 12,
              replies: 1,
              exit_reason: 'completed',
              dispatched_at: at(-212),
              finished_at: at(-203),
              outcome: { status: 'answered', summary: 'Every review comment has its answer but one, which only a person can decide.', question: 'Should a hard decline still be retried once?', reported_at: at(-203) },
            },
          ],
        },
        dispatched_at: at(-1468),
        updated_at: at(-203),
        turns: 44,
        created_at: at(-1468),
        sessions: [
          { round: 0, session_id: 'arb_4d8f2a6c1e3b5079a8c6e4d2f0b1a395', status: 'pr_open', exit_reason: 'completed', started_at: at(-1468), finished_at: at(-1452) },
          { round: 1, session_id: 'arb_7e1c9b5d3f20486aa4c8e6f0d2b1937c', status: 'done', exit_reason: 'completed', started_at: at(-212), finished_at: at(-203) },
        ],
      },
      {
        id: '2a0f7429ed21ccc4',
        fingerprint: 'c2dc18396ec3d585',
        attempt: 1,
        group: {
          fingerprint: 'c2dc18396ec3d585',
          service: 'checkout-api',
          kind: 'ConnectionResetError',
          pattern: '[Errno 104] Connection reset by peer',
          frame: 'services/checkout/inventory/client.py:77 in reserve',
          count: 0,
          first_seen: at(-28808),
          last_seen: at(-5768),
        },
        status: 'merged',
        session_id: 'arb_e23eb6e48ba8c7609b421bc670a3fd67',
        exit_reason: 'completed',
        branch: 'fix/CHK-2251-retry-inventory-reset',
        ticket: 'CHK-2251',
        ticket_url: 'https://jira.example.com/browse/CHK-2251',
        pr: {
          number: 415,
          url: 'https://github.com/acme/checkout-api/pull/415',
          title: 'CHK-2251: Retry a reservation the inventory service dropped',
          state: 'merged',
          created_at: at(-5048),
          merged_at: at(-3176),
          additions: 64,
          deletions: 11,
        },
        outcome: {
          status: 'fixed',
          summary: 'A reservation that hit a connection reset is now retried once with the same reservation id.',
          reported_at: at(-5048),
          title: 'Retry a reservation the inventory service dropped',
        },
        review: { phase: 'done', ci: 'passed', done_at: at(-3464), auto_merge: { merged_at: at(-3176) } },
        dispatched_at: at(-5192),
        updated_at: at(-3176),
        finished_at: at(-3176),
        turns: 41,
        created_at: at(-5192),
        sessions: [{ round: 0, session_id: 'arb_e23eb6e48ba8c7609b421bc670a3fd67', status: 'merged', exit_reason: 'completed', started_at: at(-5192), finished_at: at(-5048) }],
      },
      {
        id: 'ae92c8e0364ba1e3',
        fingerprint: '0ecb5c4741a2a599',
        attempt: 1,
        group: {
          fingerprint: '0ecb5c4741a2a599',
          service: 'checkout-api',
          kind: 'OperationalError',
          pattern: 'server closed the connection unexpectedly',
          frame: 'services/checkout/db/pool.py:120 in acquire',
          count: 44,
          first_seen: at(-10088),
          last_seen: at(-7208),
        },
        status: 'no_fix',
        session_id: 'arb_66193990c61912dbe8e85d2370952c76',
        exit_reason: 'completed',
        outcome: {
          status: 'not_reproducible',
          summary: 'Every sample falls into the database failover of 19 Dec between 03:10 and 03:14 UTC. The pool already reconnects; nothing has been logged since.',
          reported_at: at(-7208),
        },
        dispatched_at: at(-7496),
        updated_at: at(-7208),
        finished_at: at(-7208),
        turns: 21,
        created_at: at(-7496),
        sessions: [{ round: 0, session_id: 'arb_66193990c61912dbe8e85d2370952c76', status: 'no_fix', exit_reason: 'completed', started_at: at(-7496), finished_at: at(-7208) }],
      },
      {
        id: 'ac33a1bd9b542777',
        fingerprint: '0d20bc5d8e8bb893',
        attempt: 1,
        group: {
          fingerprint: '0d20bc5d8e8bb893',
          service: 'checkout-api',
          kind: 'MemoryError',
          pattern: '',
          frame: 'services/checkout/reports/export.py:310 in build',
          count: 7,
          first_seen: at(-5768),
          last_seen: at(-5048),
        },
        status: 'failed',
        session_id: 'arb_13f291809cd70dfdf5c6ae85e58f9a20',
        exit_reason: 'timeout',
        error: 'The session ran into its limit of 240 minutes and was stopped.',
        dispatched_at: at(-4904),
        updated_at: at(-4616),
        finished_at: at(-4616),
        turns: 200,
        created_at: at(-4904),
        sessions: [{ round: 0, session_id: 'arb_13f291809cd70dfdf5c6ae85e58f9a20', status: 'failed', exit_reason: 'timeout', started_at: at(-4904), finished_at: at(-4616) }],
      },
    ],
    backlog: [
      {
        group: {
          fingerprint: '43f6761541e1a81e',
          service: 'checkout-api',
          kind: 'ValidationError',
          pattern: 'postcode * is not valid for country *',
          frame: 'services/checkout/shipping/address.py:58 in validate',
          count: 902,
          first_seen: at(-7208),
          last_seen: at(-12),
          samples: [
            {
              at: at(-12),
              message: 'postcode 0115 is not valid for country NO',
              stack: `File "/app/services/checkout/shipping/address.py", line 58, in validate
    raise ValidationError(f"postcode {postcode} is not valid for country {country}")`,
            },
          ],
        },
      },
      {
        group: {
          fingerprint: '381d6bf58bf285dd',
          service: 'checkout-api',
          kind: 'TimeoutError',
          pattern: 'inventory reservation did not answer within * ms',
          frame: 'services/checkout/inventory/client.py:81 in reserve',
          count: 611,
          first_seen: at(-2888),
          last_seen: at(-21),
        },
      },
    ],
    memory: [
      {
        id: '78199220972549bd',
        text: 'The HTTP client in payments/http.py already retries timeouts twice. Do not wrap a call to it in another retry loop.',
        source: 'admin',
        by: 'U0EXAMPLE01',
        at: at(-57608),
      },
      { id: 'bb8a4297fefd72e3', text: 'Money is a Decimal everywhere. A float in a total is a bug even when the test passes.', source: 'admin', by: 'U0EXAMPLE02', at: at(-31688) },
      { id: 'bc3a4f0b1af374e5', text: 'make test-unit needs TZ=UTC; two date tests fail without it on a laptop.', source: 'session', task: '143526f49efe5529', at: at(-224) },
      {
        id: '927fc9387b72ee0f',
        text: 'Reviewers closed #402: an expected condition should not be logged at all, and a metric should count it instead. Prefer a counter over a log line for outcomes the user caused.',
        source: 'review',
        task: 'd03fffc408778319',
        at: at(-9368),
      },
    ],
  },
  'dependency-upgrades': {
    stats: {
      sessions: 143,
      active_sessions: 1,
      failed_sessions: 4,
      no_fix: 11,
      prs_opened: 121,
      prs_open: 3,
      prs_done: 1,
      prs_waiting: 0,
      prs_merged: 109,
      prs_closed: 9,
      merge_rate: 0.923728813559322,
      median_merge_hours: 3.1,
      median_session_minutes: 8.2,
      lines_changed: 6120,
      error_groups: 187,
      resolved: 96,
      recurred: 2,
      resolution_rate: 0.9795918367346939,
      backlog: 34,
      rounds: 88,
      daily: daily(2),
      updated_at: at(-49),
    },
    tasks: [
      {
        id: '318b0b256b12d774',
        fingerprint: '8e5d9683f4b3c5a5',
        attempt: 1,
        group: {
          fingerprint: '8e5d9683f4b3c5a5',
          service: '',
          kind: '',
          pattern: '',
          count: 2,
          first_seen: at(-2888),
          last_seen: at(-43),
          dependency: {
            repo: 'checkout',
            ecosystem: 'pip',
            package: 'httpx',
            severity: 'high',
            advisories: [
              {
                id: 'GHSA-exam-ple0-0007',
                cve: 'CVE-2026-90007',
                severity: 'high',
                summary: 'A response header of unlimited length is read into memory',
                vulnerable: '< 0.28.2',
                patched: '0.28.2',
              },
            ],
            manifests: [{ path: 'requirements/base.txt', relationship: 'direct', scope: 'runtime', alerts: [133, 131], count: 2 }],
          },
        },
        status: 'running',
        session_id: 'arb_5f3b9d1e7a2c4064b8e6a4c2d0f1e3b5',
        dispatched_at: at(-15),
        updated_at: at(-9),
        turns: 6,
        created_at: at(-15),
        sessions: [{ round: 0, session_id: 'arb_5f3b9d1e7a2c4064b8e6a4c2d0f1e3b5', status: 'running', started_at: at(-15) }],
      },
    ],
    backlog: [
      {
        group: {
          fingerprint: '7eefd5062c3cde26',
          service: '',
          kind: '',
          pattern: '',
          count: 2,
          first_seen: at(-4328),
          last_seen: at(-28),
          dependency: {
            repo: 'notify-service',
            ecosystem: 'pip',
            package: 'requests',
            severity: 'high',
            advisories: [
              {
                id: 'GHSA-exam-ple0-0011',
                cve: 'CVE-2026-90011',
                severity: 'high',
                summary: 'A redirect to another host keeps the credentials of the first',
                vulnerable: '< 2.32.4',
                patched: '2.32.4',
              },
              {
                id: 'GHSA-exam-ple0-0012',
                cve: 'CVE-2026-90012',
                severity: 'high',
                summary: 'Certificate checks stay off for a host after one request with verify=False',
                vulnerable: '< 2.32.0',
                patched: '2.32.0',
              },
            ],
            manifests: [{ path: 'requirements.txt', relationship: 'direct', scope: 'runtime', alerts: [57, 52], count: 2 }],
          },
        },
      },
      {
        group: {
          fingerprint: '7e386a16666355eb',
          service: '',
          kind: '',
          pattern: '',
          count: 2,
          first_seen: at(-5768),
          last_seen: at(-35),
          dependency: { repo: 'web-storefront', ecosystem: 'npm', package: 'axios', severity: 'high' },
        },
      },
    ],
    memory: [],
  },
  'deprecation-warnings': {
    stats: {
      sessions: 22,
      active_sessions: 0,
      failed_sessions: 0,
      no_fix: 2,
      prs_opened: 18,
      prs_open: 3,
      prs_done: 1,
      prs_waiting: 0,
      prs_merged: 14,
      prs_closed: 1,
      merge_rate: 0.9333333333333333,
      median_merge_hours: 30,
      median_session_minutes: 31,
      lines_changed: 1730,
      error_groups: 26,
      resolved: 11,
      recurred: 1,
      resolution_rate: 0.9166666666666666,
      backlog: 3,
      rounds: 19,
      daily: daily(3),
      updated_at: at(-31),
    },
    tasks: [
      {
        id: '1bdb0758e0846530',
        fingerprint: '08e07474860ed15f',
        attempt: 1,
        group: {
          fingerprint: '08e07474860ed15f',
          service: '',
          kind: 'SAWarning',
          pattern: 'SAWarning: relationship X will copy column Q to column P, which conflicts with relationship(s)',
          frame: '',
          count: 18400,
          first_seen: at(-36008),
          last_seen: at(-11),
          site: 'us',
          samples: [
            {
              at: at(-11),
              message: 'SAWarning: relationship Shipment.items will copy column shipments.id to column items.shipment_id, which conflicts with relationship(s): \'Item.shipment\'',
              stack: '',
            },
          ],
        },
        status: 'pr_open',
        session_id: 'arb_4996c86df68824e6940499bd8dcdaa82',
        exit_reason: 'completed',
        repo: 'ingest-worker',
        base_branch: 'main',
        branch: 'arbetern/declare-overlapping-relationships',
        pr: {
          number: 212,
          url: 'https://github.com/acme/ingest-worker/pull/212',
          title: 'Declare the overlapping relationships of Shipment and Item',
          state: 'open',
          created_at: at(-5768),
          additions: 14,
          deletions: 6,
        },
        outcome: {
          status: 'fixed',
          summary: 'Shipment.items and Item.shipment describe the same foreign key from both sides. They now name each other with back_populates, which is what the warning asks for.',
          reported_at: at(-5768),
          title: 'Declare the overlapping relationships of Shipment and Item',
          testing: 'pytest -W error::sqlalchemy.exc.SAWarning tests/models passes.',
        },
        review: {
          phase: 'blocked',
          head: 'e0b57b8bb03606effc2b1f5b3a335b33ead38db4',
          ci: 'failed',
          failed_checks: ['build / wheels (3.12)'],
          draft: true,
          waiting: 'build / wheels (3.12) cannot download the base image: the registry answers 429. The same job fails on the default branch. arbetern merges the base in and tries again once it passes there.',
          blocker: { head: 'e8c5ef31cd4e33a7e8bf632e77e1e552a1ad30eb', checks: ['build / wheels (3.12)'], at: at(-5048), aligned_at: at(-548), aligns: 4 },
          rounds: [
            {
              n: 1,
              trigger: ['checks'],
              status: 'done',
              session_id: 'arb_749a15842769fa20871ca235a270042b',
              turns: 28,
              exit_reason: 'completed',
              dispatched_at: at(-5480),
              finished_at: at(-5048),
              outcome: { status: 'cannot_fix', summary: 'The failing job never reaches this repository’s code: pulling the base image fails with 429.', reported_at: at(-5048) },
            },
          ],
        },
        dispatched_at: at(-5912),
        updated_at: at(-548),
        turns: 44,
        created_at: at(-5912),
        sessions: [
          { round: 0, session_id: 'arb_4996c86df68824e6940499bd8dcdaa82', status: 'pr_open', exit_reason: 'completed', started_at: at(-5912), finished_at: at(-5768) },
          { round: 1, session_id: 'arb_749a15842769fa20871ca235a270042b', status: 'done', exit_reason: 'completed', started_at: at(-5480), finished_at: at(-5048) },
        ],
      },
      {
        id: '5d0c41be7a9f2e63',
        fingerprint: '4f1e8a6b0c2d9357',
        attempt: 1,
        group: {
          fingerprint: '4f1e8a6b0c2d9357',
          service: '',
          kind: 'DeprecationWarning',
          pattern: 'DeprecationWarning: parse_amount(text) is deprecated, pass currency',
          frame: '',
          count: 9600,
          first_seen: at(-20168),
          last_seen: at(-26),
          site: 'us',
        },
        status: 'pr_open',
        session_id: 'arb_c17a90d2be4455f08a61e3d7f0b29c84',
        exit_reason: 'completed',
        repo: 'billing-ledger',
        base_branch: 'main',
        branch: 'arbetern/pass-the-currency-to-parse-amount',
        pr: {
          number: 96,
          url: 'https://github.com/acme/billing-ledger/pull/96',
          title: 'Take the currency in parse_amount and drop the guess',
          state: 'open',
          created_at: at(-1448),
          additions: 38,
          deletions: 21,
        },
        outcome: {
          status: 'fixed',
          summary: 'parse_amount guessed the currency from the text and warned on every call. It now takes the currency, and the export worker, its one caller outside this repository, passes it.',
          reported_at: at(-1448),
          title: 'Take the currency in parse_amount and drop the guess',
          testing: 'pytest -W error::DeprecationWarning tests/amounts passes in both repositories.',
        },
        review: {
          phase: 'done',
          head: '7c41d09e5a3b8f26d1e0c9b7a6f5e4d3c2b1a098',
          ci: 'passed',
          done_at: at(-668),
          rounds: [
            { n: 1, trigger: [], status: 'done', session_id: 'arb_3e8b5f70a1c94d26b7f0e2a9c6d15b48', turns: 17, exit_reason: 'completed', dispatched_at: at(-908), finished_at: at(-788), outcome: { status: 'answered', summary: 'The export worker pinned the ledger client below the release that takes the currency; the pin now starts at that release.', reported_at: at(-788) } },
          ],
        },
        more: [
          {
            repo: 'export-worker',
            base_branch: 'main',
            branch: 'arbetern/pass-the-currency-to-parse-amount',
            pr: {
              number: 240,
              url: 'https://github.com/acme/export-worker/pull/240',
              title: 'Pass the currency to parse_amount',
              state: 'open',
              created_at: at(-1448),
              additions: 12,
              deletions: 5,
            },
            review: {
              phase: 'checking',
              head: 'b2f6a81c94e07d35a6c1f8e2d7b4093a5c6e1f70',
              ci: 'pending',
              rounds: [
                { n: 1, trigger: ['checks'], status: 'done', session_id: 'arb_3e8b5f70a1c94d26b7f0e2a9c6d15b48', turns: 17, exit_reason: 'completed', dispatched_at: at(-908), finished_at: at(-788), outcome: { status: 'fixed', summary: 'The export worker pinned the ledger client below the release that takes the currency; the pin now starts at that release.', reported_at: at(-788) } },
              ],
            },
          },
        ],
        dispatched_at: at(-1568),
        updated_at: at(-668),
        turns: 52,
        created_at: at(-1568),
        sessions: [
          { round: 0, session_id: 'arb_c17a90d2be4455f08a61e3d7f0b29c84', status: 'pr_open', exit_reason: 'completed', started_at: at(-1568), finished_at: at(-1448) },
          { round: 1, session_id: 'arb_3e8b5f70a1c94d26b7f0e2a9c6d15b48', status: 'done', exit_reason: 'completed', started_at: at(-908), finished_at: at(-788) },
        ],
      },
    ],
    backlog: [
      {
        group: {
          fingerprint: 'e1835b2173cc79ab',
          service: '',
          kind: 'FutureWarning',
          pattern: 'FutureWarning: Downcasting object dtype arrays on .fillna is deprecated and will change in a future version',
          frame: '',
          count: 4410,
          first_seen: at(-17288),
          last_seen: at(-23),
          site: 'us',
        },
      },
      {
        group: {
          fingerprint: 'bbded5aa5d0cde5b',
          service: '',
          kind: 'ResourceWarning',
          pattern: 'ResourceWarning: unclosed file <_io.TextIOWrapper name=* mode=* encoding=*>',
          frame: '',
          count: 1260,
          first_seen: at(-28808),
          last_seen: at(-128),
          site: 'us',
        },
      },
    ],
    memory: [{ id: '80109e0a00ee973e', text: 'pytest -W error::<Warning class> proves a warning is gone; a plain test run does not.', source: 'session', task: 'f77041adada188fe', at: at(-11528) }],
  },
  'e91b4a7c06d25f38': {
    stats: {
      sessions: 11,
      active_sessions: 0,
      failed_sessions: 3,
      no_fix: 1,
      prs_opened: 7,
      prs_open: 1,
      prs_done: 0,
      prs_waiting: 0,
      prs_merged: 5,
      prs_closed: 1,
      merge_rate: 0.8333333333333334,
      median_merge_hours: 19,
      median_session_minutes: 26,
      lines_changed: 702,
      error_groups: 13,
      resolved: 0,
      recurred: 0,
      resolution_rate: 0,
      backlog: 0,
      rounds: 8,
      daily: daily(4),
      updated_at: at(-428),
    },
    tasks: [
      {
        id: '59b25c7b24d5c998',
        fingerprint: 'fc0b8e2fe0a249d7',
        attempt: 1,
        group: {
          fingerprint: 'fc0b8e2fe0a249d7',
          service: '',
          kind: '',
          pattern: '',
          count: 1,
          first_seen: at(-7208),
          last_seen: at(-188),
          issue: {
            key: 'SUP-1412',
            url: 'https://jira.example.com/browse/SUP-1412',
            type: 'Bug',
            status: 'To Do',
            priority: 'High',
            summary: 'The export of a ticket list stops at 1,000 rows without saying so',
            labels: ['autofix'],
            reporter: 'Priya Nair',
            assignee: 'Sam Ortiz',
            created: at(-8648),
            updated: at(-2888),
            description: `Steps:
1. Filter the ticket list so it holds more than 1,000 tickets.
2. Press Export.

The file has exactly 1,000 rows and nothing tells the agent that the rest is missing. Two customers reported wrong monthly numbers because of it.`,
            comments: [
              { author: 'Sam Ortiz', created: at(-2888), body: 'The API pages at 1,000. The export has to follow the next link, or at least say it was cut.' },
              { author: 'Priya Nair', created: at(-7208), body: 'Happens in every browser.' },
            ],
          },
        },
        status: 'pr_open',
        session_id: 'arb_45a261a731b1bd92be5fd58d8d585ff3',
        exit_reason: 'completed',
        ticket: 'SUP-1412',
        ticket_url: 'https://jira.example.com/browse/SUP-1412',
        branch: 'SUP-1412-export-follows-every-page',
        pr: {
          number: 1207,
          url: 'https://github.com/acme/support-portal/pull/1207',
          title: 'SUP-1412: Export every page of a ticket list',
          state: 'open',
          created_at: at(-1808),
          additions: 96,
          deletions: 14,
        },
        outcome: {
          status: 'fixed',
          summary: 'The export now follows the next link until the list ends and shows how many rows it wrote.',
          reported_at: at(-1808),
          title: 'Export every page of a ticket list',
          testing: 'npm test passes; a new test exports 2,500 tickets from a stubbed API.',
        },
        review: { phase: 'checking', head: '3bf531dd0953df8f22b0afbadb4a71689e77f7f4', ci: 'passed', pending: 0 },
        dispatched_at: at(-1868),
        updated_at: at(-1748),
        turns: 45,
        created_at: at(-1868),
        sessions: [{ round: 0, session_id: 'arb_45a261a731b1bd92be5fd58d8d585ff3', status: 'pr_open', exit_reason: 'completed', started_at: at(-1868), finished_at: at(-1808) }],
      },
    ],
    backlog: [],
    memory: [],
  },
};

const DASHBOARDS: Made<DashboardsDashboard>[] = [
  {
    id: 'cluster-health',
    label: 'platform',
    name: 'Cluster health',
    short_name: 'cluster-health',
    description: 'CPU, memory and errors of the checkout cluster, with its open incidents and what the monitors say.',
    kind: 'sources',
    sync_interval: '5m',
    sources: [
      { name: 'cpu_by_pod', type: 'datadog_query_metrics', args: { query: 'avg:kubernetes.cpu.usage.total{kube_namespace:checkout} by {pod_name}', from: '-4h', top_n: 12 } },
      { name: 'memory_by_deployment', type: 'datadog_query_metrics', args: { query: 'avg:kubernetes.memory.usage{kube_namespace:checkout} by {kube_deployment}', from: '-4h' } },
      {
        name: 'error_rate',
        type: 'datadog_query_metrics',
        args: { query: 'sum:trace.http.request.errors{service:checkout-api}.as_count() / sum:trace.http.request.hits{service:checkout-api}.as_count() * 100', from: '-4h' },
      },
      { name: 'open_escalations', type: 'salesforce_query', args: { soql: 'SELECT COUNT(Id) open_escalations FROM Case WHERE IsEscalated = true AND IsClosed = false' } },
      { name: 'open_incidents', type: 'jira_search', args: { jql: 'project = OPS AND type = Incident AND resolution = Unresolved ORDER BY priority DESC', max_results: 20 } },
      { name: 'monitors', type: 'datadog_list_monitors', args: { query: 'tag:team:platform', limit: 10 } },
      { name: 'recent_errors', type: 'datadog_search_logs', args: { query: 'env:prod status:(error OR warn) kube_namespace:checkout', from: '-1h', limit: 20 } },
      { name: 'pull_requests', type: 'github_list_prs', args: { repo: 'checkout-api', state: 'all', limit: 6 } },
      { name: 'refund_errors', type: 'datadog_search_logs', args: { query: 'service:refunds status:error', from: '-24h' } },
      { name: 'sla_breaches', type: 'jira_search', args: { jql: 'project = SUP AND "Time to resolution" = breached() AND resolution = Unresolved' } },
    ],
    created_by: 'U0EXAMPLE02',
    created_at: at(-106560),
    last_sync: at(-3),
    source: 'gitops',
    source_ref: 'acme/automation@main:arbetern/dashboards/cluster-health.json',
  },
  {
    id: 'service-review',
    label: 'platform',
    name: 'Service review',
    short_name: 'service-review',
    description: 'How one service did over a window: its availability, latency, incidents and what changed.',
    kind: 'prompt',
    sync_interval: '1h',
    sources: null,
    created_by: 'U0EXAMPLE02',
    created_at: at(-73440),
    prompt: `Write a review of the service {{SERVICE}} over the last {{WINDOW}}.

1. Availability and latency: read the service's SLO monitors and its request metrics in Datadog. Give the availability as a percentage and the p50, p95 and p99 latency, each against the week before.
2. Incidents: list every incident ticket of the service in Jira that was open during the window, with how long it took to mitigate.
3. Changes: list the pull requests merged into the service's repository during the window and name the ones that changed a hot path.
4. What to do next: at most five actions, each with an owner.

Write it as Markdown with one section per point. Lead with three sentences that someone can read in a stand-up. Never guess a number: when a source did not answer, say so in that section.`,
    source: 'gitops',
    source_ref: 'acme/automation@main:arbetern/dashboards/service-review.json',
    run_as: 'sre-reports',
    skills: ['oncall-triage'],
  },
  {
    id: 'service-review-checkout-7d',
    label: 'platform',
    name: 'Service review — checkout · 7d',
    short_name: 'service-review',
    description: 'How one service did over a window: its availability, latency, incidents and what changed.',
    kind: 'prompt',
    sync_interval: '1h',
    sources: null,
    prompt: `Write a review of the service {{SERVICE}} over the last {{WINDOW}}.

1. Availability and latency: read the service's SLO monitors and its request metrics in Datadog. Give the availability as a percentage and the p50, p95 and p99 latency, each against the week before.
2. Incidents: list every incident ticket of the service in Jira that was open during the window, with how long it took to mitigate.
3. Changes: list the pull requests merged into the service's repository during the window and name the ones that changed a hot path.
4. What to do next: at most five actions, each with an owner.

Write it as Markdown with one section per point. Lead with three sentences that someone can read in a stand-up. Never guess a number: when a source did not answer, say so in that section.`,
    template_id: 'service-review',
    inputs: { SERVICE: 'checkout', WINDOW: '7d' },
    run_as: 'sre-reports',
    skills: ['oncall-triage'],
    created_by: 'U0EXAMPLE01',
    created_at: at(-8640),
    last_sync: at(-22),
  },
  {
    id: 'finance-close',
    label: 'data',
    name: 'Month-end close',
    short_name: 'finance-close',
    description: 'Where the close stands: what is reconciled, what is waiting and on whom.',
    kind: 'prompt',
    sync_interval: '24h',
    sources: null,
    created_by: 'U0EXAMPLE04',
    created_at: at(-172800),
    last_sync: at(-388),
    prompt: 'Read the close checklist in Confluence and the open FIN tickets in Jira. Say for each ledger whether it is reconciled, what it waits for and who owns that. End with the three things that put the close date at risk.',
    viewers: ['group:S0EXAMPLE78', 'user:U0EXAMPLE04', 'role:dashboard_admin'],
  },
  {
    id: 'release-notes',
    label: 'application',
    name: 'Release notes draft',
    short_name: 'release-notes',
    description: 'What was merged since the last release, written for customers.',
    kind: 'prompt',
    sync_interval: '6h',
    sources: null,
    created_by: 'U0EXAMPLE03',
    created_at: at(-47520),
    last_sync: at(-96),
    prompt: 'Read the pull requests merged into acme/storefront since its last release tag. Write release notes for customers: what is new, what was fixed, and what they have to do. Leave out refactors and dependency updates.',
    run_as: 'release-bot',
    skills: ['repo-conventions'],
  },
];

const DASHBOARD_DETAILS: Record<string, Made<DashboardsDashboard>> = {
  'platform/cluster-health': {
    data: {
      cpu_by_pod: {
        fetched_at: at(-3),
        duration_ms: 1840,
        content: {
          kind: 'datadog_metrics',
          sites: [
            {
              site: 'datadoghq.com',
              label: 'US',
              query: 'avg:kubernetes.cpu.usage.total{kube_namespace:checkout} by {pod_name}',
              from_date: fourHoursAgo(),
              to_date: Date.now(),
              unit: 'ncores',
              series: [
                wave('pod_name:checkout-api-7f9c4d6b8-2xkqp', 'ncores', 1.182e+09, 2.6e+08, 0),
                wave('pod_name:checkout-api-7f9c4d6b8-8tnvw', 'ncores', 1.061e+09, 2.38e+08, 1),
                wave('pod_name:checkout-api-7f9c4d6b8-hq5zd', 'ncores', 1.011e+09, 3.24e+08, 2),
                wave('pod_name:checkout-api-7f9c4d6b8-m4c9s', 'ncores', 8.712e+08, 2.16e+08, 3),
                wave('pod_name:checkout-worker-5c8d9f7b6-4wjrl', 'ncores', 5.665e+08, 3.35e+08, 4),
                wave('pod_name:checkout-worker-5c8d9f7b6-kz2pf', 'ncores', 5.237e+08, 3.04e+08, 5),
                wave('pod_name:checkout-worker-5c8d9f7b6-vb7xg', 'ncores', 4.606e+08, 2.57e+08, 6),
                wave('pod_name:cart-api-6b7f5c9d4-9dhsm', 'ncores', 3.512e+08, 1.22e+08, 7),
                wave('pod_name:cart-api-6b7f5c9d4-p2wlq', 'ncores', 3.259e+08, 1.07e+08, 8),
                wave('pod_name:cart-api-6b7f5c9d4-x6rtn', 'ncores', 2.912e+08, 1.17e+08, 9),
              ],
            },
          ],
        },
      },
      memory_by_deployment: {
        fetched_at: at(-3),
        duration_ms: 1212,
        content: {
          kind: 'datadog_metrics',
          sites: [
            {
              site: 'datadoghq.com',
              label: 'US',
              query: 'avg:kubernetes.memory.usage{kube_namespace:checkout} by {kube_deployment}',
              from_date: fourHoursAgo(),
              to_date: Date.now(),
              unit: 'B',
              series: [
                wave('kube_deployment:checkout-api', 'B', 2.386e+09, 2.54e+08, 0),
                wave('kube_deployment:checkout-worker', 'B', 1.396e+09, 3.52e+08, 1),
                wave('kube_deployment:cart-api', 'B', 8.351e+08, 6.89e+07, 2),
              ],
            },
          ],
        },
      },
      error_rate: {
        fetched_at: at(-3),
        duration_ms: 961,
        content: {
          kind: 'datadog_metrics',
          sites: [
            {
              site: 'datadoghq.com',
              label: 'US',
              query: 'sum:trace.http.request.errors{service:checkout-api}.as_count() / sum:trace.http.request.hits{service:checkout-api}.as_count() * 100',
              from_date: fourHoursAgo(),
              to_date: Date.now(),
              unit: '',
              series: [wave('*', '', 0.7984, 1.4, 0)],
            },
          ],
        },
      },
      open_escalations: { fetched_at: at(-3), duration_ms: 388, content: [{ attributes: { type: 'AggregateResult' }, open_escalations: 3 }] },
      open_incidents: {
        fetched_at: at(-3),
        duration_ms: 742,
        content: [
          {
            key: 'OPS-431',
            summary: 'Checkout latency above 2 s for card payments in the EU',
            status: 'In progress',
            assignee: 'Lin Chen',
            reporter: 'Noor Haddad',
            priority: 'Highest',
            issue_type: 'Incident',
            project: 'OPS',
            created: '2026-12-24T21:40:35.811+0000',
            updated: '2026-12-24T23:03:35.811+0000',
            labels: ['checkout'],
            browse: 'https://jira.example.com/browse/OPS-431',
          },
          {
            key: 'OPS-429',
            summary: 'Cart service restarts every few minutes after the 14:00 deploy',
            status: 'In progress',
            assignee: 'Sam Ortiz',
            reporter: 'Noor Haddad',
            priority: 'High',
            issue_type: 'Incident',
            project: 'OPS',
            created: '2026-12-24T18:55:35.811+0000',
            updated: '2026-12-24T22:41:35.811+0000',
            labels: ['checkout'],
            browse: 'https://jira.example.com/browse/OPS-429',
          },
          {
            key: 'OPS-427',
            summary: 'Payment gateway certificate ends in 9 days',
            status: 'To do',
            assignee: 'Tomas Vega',
            reporter: 'Noor Haddad',
            priority: 'High',
            issue_type: 'Incident',
            project: 'OPS',
            created: '2026-12-23T23:15:35.811+0000',
            updated: '2026-12-24T18:15:35.811+0000',
            labels: ['checkout'],
            browse: 'https://jira.example.com/browse/OPS-427',
          },
          {
            key: 'OPS-422',
            summary: 'Nightly export to the warehouse misses rows from the refunds table',
            status: 'In review',
            assignee: 'Priya Nair',
            reporter: 'Noor Haddad',
            priority: 'Medium',
            issue_type: 'Incident',
            project: 'OPS',
            created: '2026-12-21T23:15:35.811+0000',
            updated: '2026-12-24T14:45:35.811+0000',
            labels: ['checkout'],
            browse: 'https://jira.example.com/browse/OPS-422',
          },
        ],
      },
      monitors: {
        fetched_at: at(-3),
        duration_ms: 655,
        content: `Found 5 monitor(s):

:rotating_light: *Checkout API p95 latency above 2 s* (ID: 1024311)
  Status: Alert | Type: query alert
  Message: The 95th percentile of checkout requests has been above 2 s for 10 minutes. Look at the card provider first.
  Tags: team:platform, service:checkout-api, env:prod
  URL: <https://app.datadoghq.com/monitors/1024311|View in Datadog>

:warning: *Cart pods restarting* (ID: 1024377)
  Status: Warn | Type: query alert
  Message: More than 3 restarts in 15 minutes in the checkout namespace.
  Tags: team:platform, service:cart-api, env:prod
  URL: <https://app.datadoghq.com/monitors/1024377|View in Datadog>

:white_check_mark: *Payments gateway error rate* (ID: 1024102)
  Status: OK | Type: query alert
  Tags: team:platform, service:payments-gateway, env:prod
  URL: <https://app.datadoghq.com/monitors/1024102|View in Datadog>

:white_check_mark: *Checkout worker queue depth* (ID: 1024158)
  Status: OK | Type: metric alert
  Tags: team:platform, service:checkout-worker, env:prod
  URL: <https://app.datadoghq.com/monitors/1024158|View in Datadog>

:grey_question: *Nightly export heartbeat* (ID: 1024499)
  Status: No Data | Type: service check
  Tags: team:platform, service:warehouse-export, env:prod
  URL: <https://app.datadoghq.com/monitors/1024499|View in Datadog>
`,
      },
      recent_errors: {
        fetched_at: at(-3),
        duration_ms: 1104,
        content: 'Found 4 log entries:\n\n`2026-12-24T23:09:35Z` | service:checkout-api | host:ip-10-0-14-21 | error\n  card provider answered 504 after 30000 ms\n  env:prod team:platform\n  attrs: http.status_code:504 provider:cardco retry:2\n\n`2026-12-24T23:06:35Z` | service:checkout-api | host:ip-10-0-14-37 | error\n  card provider answered 504 after 30000 ms\n  env:prod team:platform\n  attrs: http.status_code:504 provider:cardco retry:1\n\n`2026-12-24T23:01:35Z` | service:cart-api | host:ip-10-0-9-112 | error\n  connection pool exhausted: 40 of 40 in use\n  env:prod team:platform\n  attrs: pool.size:40 pool.waiting:12\n\n`2026-12-24T22:44:35Z` | service:checkout-worker | host:ip-10-0-22-8 | warn\n  job settle-order took 18.4 s, above the 10 s budget\n  env:prod team:platform\n  attrs: job:settle-order duration_ms:18412\n',
      },
      pull_requests: {
        fetched_at: at(-3),
        duration_ms: 913,
        content: [
          {
            Number: 4812,
            Title: 'fix(cart): close the connection pool on shutdown',
            State: 'open',
            Merged: false,
            MergedAt: '0001-01-01T00:00:00Z',
            Repo: '',
            Author: 'lin-chen',
            URL: 'https://github.com/acme/checkout-api/pull/4812',
            BaseRef: 'main',
            HeadRef: 'fix-cart-1',
            HeadRepo: 'acme/checkout-api',
            HeadSHA: '',
            Body: '',
            Diff: '',
            Files: null,
            Additions: 12,
            Deletions: 3,
            ChangedFiles: 1,
          },
          {
            Number: 4809,
            Title: 'feat(checkout): retry a declined card once with 3-D Secure',
            State: 'open',
            Merged: false,
            MergedAt: '0001-01-01T00:00:00Z',
            Repo: '',
            Author: 'sam-ortiz',
            URL: 'https://github.com/acme/checkout-api/pull/4809',
            BaseRef: 'main',
            HeadRef: 'feat-checkout-2',
            HeadRepo: 'acme/checkout-api',
            HeadSHA: '',
            Body: '',
            Diff: '',
            Files: null,
            Additions: 29,
            Deletions: 8,
            ChangedFiles: 2,
          },
          {
            Number: 4806,
            Title: 'chore(deps): move the HTTP client to its newest release',
            State: 'closed',
            Merged: true,
            MergedAt: at(-1100),
            Repo: '',
            Author: 'arbetern[bot]',
            URL: 'https://github.com/acme/checkout-api/pull/4806',
            BaseRef: 'main',
            HeadRef: 'chore-deps-3',
            HeadRepo: 'acme/checkout-api',
            HeadSHA: '',
            Body: '',
            Diff: '',
            Files: null,
            Additions: 46,
            Deletions: 13,
            ChangedFiles: 3,
          },
          {
            Number: 4803,
            Title: 'fix(payments): round the total once, after tax',
            State: 'closed',
            Merged: true,
            MergedAt: at(-1500),
            Repo: '',
            Author: 'priya-nair',
            URL: 'https://github.com/acme/checkout-api/pull/4803',
            BaseRef: 'main',
            HeadRef: 'fix-payments-4',
            HeadRepo: 'acme/checkout-api',
            HeadSHA: '',
            Body: '',
            Diff: '',
            Files: null,
            Additions: 63,
            Deletions: 18,
            ChangedFiles: 4,
          },
        ],
      },
      refund_errors: { fetched_at: at(-11), duration_ms: 188, error: 'datadog US: 403 Forbidden: the application key may not read logs' },
      sla_breaches: { fetched_at: at(-11), duration_ms: 304, content: [] },
    },
  },
  'platform/service-review': {},
  'platform/service-review-checkout-7d': {
    markdown: '# Service review: checkout, last 7 days\n\nCheckout was available **99.93%** of the week, inside its 99.9% objective, and spent 31 of its 43 minutes of error budget on one incident. Latency was steady until Tuesday, when card payments in the EU slowed down for 52 minutes. Two changes to the payment path were merged, and one of them is the likely cause.\n\n## Availability and latency\n\n| Measure | This week | Week before | Change |\n|---|---|---|---|\n| Availability | 99.93% | 99.98% | down 0.05 points |\n| Requests | 4.82M | 4.61M | up 4.6% |\n| Latency, p50 | 182 ms | 176 ms | up 3% |\n| Latency, p95 | 640 ms | 588 ms | up 9% |\n| Latency, p99 | 2,140 ms | 1,310 ms | up 63% |\n| Error rate | 0.41% | 0.22% | up 0.19 points |\n\nThe p99 is the number to look at. It is driven by one path:\n\n- `POST /checkout/pay` with a card that needs 3-D Secure took **4.8 s** at the 99th percentile, against 1.9 s the week before.\n- Every other path stayed within 5% of last week.\n- The monitor *Checkout API p95 latency above 2 s* fired three times, each during the EU evening.\n\n> The card provider\'s own status page shows no incident for the week. The slowdown is on our side of the call.\n\n## Incidents\n\n1. **OPS-431, card payments slow in the EU.** Open for 52 minutes on Tuesday evening. Mitigated by raising the provider timeout from 10 s to 30 s, which stopped the retries from piling up. Not resolved: the timeout hides the slowness, it does not remove it.\n2. **OPS-429, cart service restarts after a deploy.** Open for 3 hours 10 minutes on Thursday. The connection pool was not closed on shutdown, so each restart left 40 connections behind until the database refused new ones.\n   - Fixed by [acme/checkout-api#4812](https://github.com/acme/checkout-api/pull/4812).\n   - No customer saw an error: the load balancer kept the old pods until the new ones were ready.\n3. **OPS-422, refunds missing from the nightly export.** Open since Monday and still open. It does not touch checkout\'s availability, but finance closes the month on these rows.\n\n### Time to mitigate\n\n| Ticket | Opened (UTC) | Mitigated after | Owner |\n|---|---|---|---|\n| OPS-431 | Tue 19:04 | 52 min | Lin Chen |\n| OPS-429 | Thu 14:22 | 3 h 10 min | Sam Ortiz |\n| OPS-422 | Mon 07:40 | still open | Priya Nair |\n\n## Changes\n\nFourteen pull requests were merged into `acme/checkout-api`. Three changed the payment path:\n\n- [#4803](https://github.com/acme/checkout-api/pull/4803) *retry a declined card once with 3-D Secure*. Merged Tuesday 16:50, two hours before OPS-431. A retry doubles the calls to the provider for the cards that are slowest already.\n- [#4809](https://github.com/acme/checkout-api/pull/4809) *round the total once, after tax*. No effect on latency.\n- [#4812](https://github.com/acme/checkout-api/pull/4812) *close the connection pool on shutdown*. Fixes OPS-429.\n\nThe other eleven were dependency updates and documentation.\n\n```\nmerged   path changed          p99 before   p99 after\n#4803    POST /checkout/pay    1.9 s        4.8 s\n#4809    POST /checkout/total  210 ms       214 ms\n#4812    (shutdown only)       n/a          n/a\n```\n\n## What to do next\n\n1. **Lin Chen:** put the 3-D Secure retry of #4803 behind a flag and turn it off in the EU until the provider call is measured on its own.\n2. **Sam Ortiz:** add a shutdown test to the cart service, so a pool that stays open fails the build.\n3. **Priya Nair:** find out with the data team why the refunds table is skipped, before the month closes.\n4. **Tomas Vega:** renew the payment gateway certificate, which ends in 9 days (OPS-427).\n5. **Noor Haddad:** lower the provider timeout back to 10 s once the first action is done.\n\n---\n\n*Sources: Datadog monitors and request metrics of `checkout-api`, the Jira project OPS, and the pull requests of `acme/checkout-api`. The Salesforce cases were not read: the query timed out, so customer impact is not counted here.*\n',
  },
  'data/finance-close': {
    markdown: `# Month-end close, December

The close is due on 6 January. Four of six ledgers are reconciled.

| Ledger | State | Waits for | Owner |
|---|---|---|---|
| Sales | Reconciled | | Priya Nair |
| Refunds | Open | The rows missing from the nightly export | Priya Nair |
| Payroll | Reconciled | | Noor Haddad |
| Vendors | Open | Two invoices without a purchase order | Tomas Vega |
| Tax | Reconciled | | Noor Haddad |
| Cash | Reconciled | | Priya Nair |

## What puts the date at risk

1. The refunds export (OPS-422) is still open, and the ledger cannot close without it.
2. One of the two vendor invoices is from a supplier that is closed until 4 January.
3. Nobody has checked the December exchange rates yet.
`,
  },
  'application/release-notes': {
    markdown: `# Release notes, draft

## New

- **Saved carts.** A cart now stays for 30 days, also when you are signed out.
- **Pay in instalments** in Germany and the Netherlands, for orders above 100 EUR.

## Fixed

- The total no longer changes by a cent between the cart and the receipt.
- A declined card shows why it was declined, where the bank says so.
- The order history loads in under a second for accounts with more than 1,000 orders.

## What you have to do

Nothing. The new pages are on for everyone on Thursday.
`,
  },
};

const GITOPS: Record<'workflows' | 'projects' | 'dashboards', Made<GitOpsAnswer>> = {
  workflows: {
    enabled: true,
    status: {
      base_path: 'arbetern/workflows',
      interval: '5m0s',
      prune: true,
      owner: 'acme',
      repo: 'automation',
      branch: 'main',
      managed: 2,
      last_sync: at(-4),
      running: false,
      warnings: { 'platform/cert-check': 'skill oncall-triage is pinned twice' },
      failed: {},
    },
  },
  projects: {
    enabled: true,
    status: {
      base_path: 'arbetern/projects',
      interval: '5m0s',
      prune: true,
      owner: 'acme',
      repo: 'automation',
      branch: 'main',
      managed: 2,
      last_sync: at(-3),
      running: false,
      warnings: { 'projects/deprecation-warnings': 'skill python-style does not exist; the project runs without it' },
      failed: { 'arbetern/projects/dependency-upgrades.json': 'limits.max_open_prs: 40 is over the most allowed, 20' },
    },
  },
  dashboards: {
    enabled: true,
    status: {
      base_path: 'arbetern/dashboards',
      interval: '5m0s',
      prune: true,
      owner: 'acme',
      repo: 'automation',
      branch: 'main',
      managed: 2,
      last_sync: at(-4),
      running: false,
      warnings: {
        'platform/service-review': 'no service principal "sre-reports" in the access policy: add it under services, or set run_as to one that exists',
      },
      failed: { 'arbetern/dashboards/oncall-load.json': 'sync_interval: time: unknown unit " minutes" in duration "5 minutes"' },
    },
  },
};

const inTeam = <Item extends { label?: string }>(items: Item[], { query }: Ask) => items.filter(item => !query.get('label') || item.label === query.get('label'));

export const reads: Reads = {
  '/api/workflows': ask => inTeam(WORKFLOWS, ask),
  '/api/workflows/_gitops': () => GITOPS.workflows,
  '/api/workflows/{label}/{id}': ({ parts }) => {
    const row = WORKFLOWS.find(w => w.label === parts.label && w.id === parts.id);
    return row && withRuns(row);
  },
  '/api/projects': () => PROJECTS,
  '/api/projects/_gitops': () => GITOPS.projects,
  '/api/projects/{id}': ({ parts }) => {
    const row = PROJECTS.find(p => p.id === parts.id);
    return row && { ...row, tasks: [], backlog: [], memory: [], ...PROJECT_DETAILS[row.id ?? ''] };
  },
  '/api/dashboards': ask => inTeam(DASHBOARDS, ask),
  '/api/dashboards/_gitops': () => GITOPS.dashboards,
  '/api/dashboards/{label}/{id}': ({ parts }) => {
    const row = DASHBOARDS.find(d => d.label === parts.label && d.id === parts.id);
    return row && { ...row, ...DASHBOARD_DETAILS[`${row.label}/${row.id}`] };
  },
};
