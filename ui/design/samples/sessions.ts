import type {
  AccessPrincipal, ConfirmationsAnswer, OriginSource, RosterPerson, SessionView, SessionsAnswer, SessionsEvent, SessionsInference, SessionsKind, SessionsSkill, SessionsSummary,
} from '../../js/api.gen.js';
import type { Made, Reads, Streams } from '../sample-api.js';
import { at, day, second } from './clock.js';
import { slackPost } from './slack.js';

const INSTRUCTIONS = `# Role
You are arbetern, an assistant that works for the people of one company. You act only through the tools you are given, and every call runs with the access of the person whose request you are working on.

# How to work
Read before you write. Say what you found in plain words, with the numbers that matter. When a step changes something outside this session, wait for the person to approve it.

# Pull requests
One pull request per change. Name the branch after the change, keep the description short and say how the change was tested.

# Writing
Answer in short paragraphs. Use a list only for steps or for things of the same kind. Never paste a secret, a token or a whole file into an answer.
`;

const REPO_CONVENTIONS: SessionsSkill = {
  id: 'repo-conventions',
  name: 'Repository conventions',
  description: 'Branch names, commit messages and pull request rules.',
  body: `# Repository conventions

Branches are named arbetern/<what-changes>.
Commit messages follow type(scope): summary.
A pull request that touches the uploader needs the storage tests to pass.
`,
};

const GITHUB: SessionsSkill = {
  id: 'github',
  name: 'GitHub',
  description: 'How to read code and open pull requests in the acme organization.',
  body: `# GitHub

Read with get_file_content and search_code. Write with commit_files, then create_pull_request.
Never push to a default branch.
`,
};

const DANA: AccessPrincipal = { kind: 'person', id: 'U0EXAMPLE01', email: 'dana.kim@example.com', name: 'Dana Kim', groups: ['S0EXAMPLE77'] };
const PRIYA: AccessPrincipal = { kind: 'person', id: 'U0EXAMPLE04', email: 'priya.nair@example.com', name: 'Priya Nair', groups: ['S0EXAMPLE77'] };
const PLATFORM: AccessPrincipal = { kind: 'service', id: 'svc:platform', name: 'platform' };
const APPLICATION: AccessPrincipal = { kind: 'service', id: 'svc:application', name: 'application' };
const LIN: AccessPrincipal = { kind: 'person', id: 'U0EXAMPLE02', email: 'lin.chen@example.com', name: 'Lin Chen', groups: ['S0EXAMPLE77'] };
const SAM: AccessPrincipal = { kind: 'person', id: 'U0EXAMPLE03', email: 'sam.ortiz@example.com', name: 'Sam Ortiz', groups: ['S0EXAMPLE78'] };
const NOOR: AccessPrincipal = { kind: 'person', id: 'U0EXAMPLE05', email: 'noor.haddad@example.com', name: 'Noor Haddad', groups: ['S0EXAMPLE78'] };
const TOMAS: AccessPrincipal = { kind: 'person', id: 'U0EXAMPLE06', email: 'tomas.vega@example.com', name: 'Tomas Vega', groups: ['S0EXAMPLE77'] };
const DATA: AccessPrincipal = { kind: 'service', id: 'svc:data', name: 'data' };
const PROJECTS: AccessPrincipal = { kind: 'service', id: 'svc:projects', name: 'projects' };

const CEILING = { read: ['github', 'datadog', 'atlassian', 'slack', 'grafana'], write: ['github', 'atlassian'] };

const CODE_TOOLS = [
  'get_file_content',
  'search_code',
  'get_pull_request',
  'get_workflow_run',
  'commit_files',
  'create_pull_request',
  'close_pull_request',
  'delete_branch',
  'datadog_search_logs',
  'datadog_query_metrics',
  'datadog_list_monitors',
  'datadog_get_on_call',
  'search_jira_issues',
  'create_jira_issue',
  'update_jira_issue',
  'search_confluence',
  'get_confluence_page',
  'post_slack_message',
  'read_slack_thread',
  'grafana_search_dashboards',
  'grafana_query_metrics',
  'grafana_query_loki',
];

const LIGHT_TOOLS = [
  'get_file_content',
  'search_code',
  'get_pull_request',
  'get_workflow_run',
  'datadog_search_logs',
  'datadog_query_metrics',
  'datadog_list_monitors',
  'datadog_get_on_call',
  'search_jira_issues',
  'search_confluence',
  'get_confluence_page',
  'read_slack_thread',
  'grafana_search_dashboards',
  'grafana_query_metrics',
  'grafana_query_loki',
];

interface Sample {
  view: Made<SessionView>;
  events: SessionsEvent[];
  confirmations?: Made<ConfirmationsAnswer['confirmations']>;
  inference?: Made<SessionsInference>[];
  /** Who has the session open. */
  people?: Made<RosterPerson>[];
}

const SESSIONS: Record<string, Sample> = {
  arb_39ea51c07b2d4e8fa6d1c0b94f7e232a: {
    view: {
      id: 'arb_39ea51c07b2d4e8fa6d1c0b94f7e232a',
      kind: 'console',
      key: 'console:U0EXAMPLE01:39ea51c07b2d4e8f',
      source: 'chat',
      opener: DANA,
      ceiling: CEILING,
      used: { read: ['github', 'datadog'], write: ['github'] },
      title: 'Add retry with backoff to the uploader',
      share: [
        { subject: 'user:U0EXAMPLE02', role: 'collaborator', label: 'Lin Chen', added_by: 'U0EXAMPLE01', added_at: at(-13) },
        { subject: 'group:S0EXAMPLE77', role: 'viewer', label: '@platform-team', added_by: 'U0EXAMPLE01', added_at: at(-13) },
      ],
      state: 'live',
      runner: 'arbetern-run-39ea51c0-7b2d4',
      created_at: at(-15),
      checked_in_at: at(-15),
      active_at: at(-3),
      start_by: at(-10),
      harness_by: at(-15),
      expires_at: at(465),
      idle_seconds: 1800,
      max_steps: 60,
      turn: {
        key: 'console:8e2f6b4c1d9a7053',
        text: 'Looks right. Now close the stale pull request #5880.',
        original: 'Looks right. Now close the stale pull request #5880.',
        speaker: DANA,
        at: at(-5),
      },
      last_speaker: DANA,
      events: 22,
      turns: 2,
      usage: { requests: 11, input: 103400, output: 6710, cache_read: 67100, cache_write: 8800, model_ms: 46200, cost_usd: 0.42 },
      fixed_tokens: 9400,
      tool_calls: 9,
      inferences: 2,
      attachments: [
        { name: 'uploader-retry-before-after.webm', size: 5033164, content_type: 'video/webm', turn: 'console:5c1d0a7e9b3f4a61', at: at(-8), expires_at: at(7 * 1440 - 8) },
        { name: 'retry-tests.log', size: 48211, content_type: 'text/plain', turn: 'console:5c1d0a7e9b3f4a61', at: at(-8), expires_at: at(7 * 1440 - 8) },
      ],
      role: 'opener',
      may_ask: true,
      may_share: true,
      harness: {
        instructions: INSTRUCTIONS,
        context: `The asker is Dana Kim of the platform team. The request came from the console.
Repositories they worked on lately: acme/payments-api, acme/checkout.`,
        brief: 'Dana usually asks for small code changes in acme/payments-api and wants them as pull requests with the tests run.',
        skills: [REPO_CONVENTIONS, GITHUB],
        tools: CODE_TOOLS,
        on_request: ['nvd_get_cve', 'aws_cost_by_service', 'athena_query', 'clickhouse_query', 'freshdesk_search_tickets', 'freshdesk_get_ticket'],
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'routed',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'code',
        source: 'planner',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-905.1), type: 'turn.started', turn: 'console:5c1d0a7e9b3f4a61', text: 'Add retry with backoff to the uploader and open a pull request.', by: 'Dana Kim', by_id: 'U0EXAMPLE01' },
      { seq: 2, at: second(-904), type: 'text', turn: 'console:5c1d0a7e9b3f4a61', text: 'I will read the uploader first, then look at how often uploads fail before changing anything.' },
      { seq: 3, at: second(-903.4), type: 'tool.called', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_get_file_content', call_id: 'call_0001', args: { owner: 'acme', repo: 'payments-api', path: 'internal/upload/uploader.go' } },
      { seq: 4, at: second(-902.2), type: 'tool.done', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_get_file_content', call_id: 'call_0001' },
      { seq: 5, at: second(-901.6), type: 'tool.called', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_datadog_search_logs', call_id: 'call_0002', args: { query: 'service:payments-api status:error @error.kind:UploadTimeout', from: 'now-1d', limit: '50' } },
      { seq: 6, at: second(-901.1), type: 'tool.done', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_datadog_search_logs', call_id: 'call_0002' },
      { seq: 7, at: second(-900.5), type: 'tool.called', turn: 'console:5c1d0a7e9b3f4a61', tool: 'grep', call_id: 'call_0003', args: { pattern: 'func \\(u \\*Uploader\\) (Put|retry)', path: 'internal/upload', include: '*.go' } },
      { seq: 8, at: second(-900.3), type: 'tool.done', turn: 'console:5c1d0a7e9b3f4a61', tool: 'grep', call_id: 'call_0003' },
      { seq: 9, at: second(-899.7), type: 'tool.called', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_commit_files', call_id: 'call_0004', args: { owner: 'acme', repo: 'payments-api', branch: 'arbetern/uploader-retry', message: 'fix(upload): retry with backoff and jitter', files: '[{"path":"internal/upload/uploader.go"},{"path":"internal/upload/uploader_test.go"}]' } },
      { seq: 10, at: second(-898.3), type: 'tool.done', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_commit_files', call_id: 'call_0004' },
      { seq: 11, at: second(-897.7), type: 'tool.called', turn: 'console:5c1d0a7e9b3f4a61', tool: 'shell', call_id: 'call_0005', args: { command: 'go test ./internal/upload/... -run "TestUploader" -count=1 -race', workdir: '/workspace/payments-api', timeout: '120000' } },
      { seq: 12, at: second(-863.7), type: 'tool.done', turn: 'console:5c1d0a7e9b3f4a61', tool: 'shell', call_id: 'call_0005', exit: 1 },
      {
        seq: 13,
        at: second(-863.1),
        type: 'tool.called',
        turn: 'console:5c1d0a7e9b3f4a61',
        tool: 'shell',
        call_id: 'call_0006',
        args: {
          command: `cat > internal/upload/backoff_test.go <<'EOF'
package upload

import "testing"

func TestBackoffGrows(t *testing.T) {
	if backoff(2) <= backoff(1) {
		t.Fatal("the delay must grow")
	}
}
EOF
go test ./internal/upload/... -count=1 -race && curl -sS -H "Authorization: Bearer <redacted>" https://ci.example.test/api/runs/88213`,
          workdir: '/workspace/payments-api',
        },
      },
      { seq: 14, at: second(-842.1), type: 'tool.done', turn: 'console:5c1d0a7e9b3f4a61', tool: 'shell', call_id: 'call_0006', exit: 0 },
      { seq: 15, at: second(-841.5), type: 'tool.called', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_create_pull_request', call_id: 'call_0007', args: { owner: 'acme', repo: 'payments-api', head: 'arbetern/uploader-retry', base: 'main', title: 'Retry uploads with backoff and jitter', draft: 'true' } },
      { seq: 16, at: second(-840.4), type: 'tool.done', turn: 'console:5c1d0a7e9b3f4a61', tool: 'arbetern_create_pull_request', call_id: 'call_0007' },
      {
        seq: 17,
        at: second(-839.3),
        type: 'text',
        turn: 'console:5c1d0a7e9b3f4a61',
        text: `The uploader now retries three times with exponential backoff and jitter, starting at 200 ms.

Uploads failed 4.1% of the time over the last day, mostly on storage timeouts, which is the case this covers.

The change is in [acme/payments-api #5912](https://github.com/acme/payments-api/pull/5912): 2 files, and the uploader tests pass in the workspace.`,
      },
      {
        seq: 18,
        at: second(-838.8),
        type: 'turn.ended',
        turn: 'console:5c1d0a7e9b3f4a61',
        outcome: 'succeeded',
        steps: 6,
        text: `The uploader now retries three times with exponential backoff and jitter, starting at 200 ms.

Uploads failed 4.1% of the time over the last day, mostly on storage timeouts, which is the case this covers.

The change is in [acme/payments-api #5912](https://github.com/acme/payments-api/pull/5912): 2 files, and the uploader tests pass in the workspace.`,
      },
      { seq: 19, at: second(-325.1), type: 'turn.started', turn: 'console:8e2f6b4c1d9a7053', text: 'Looks right. Now close the stale pull request #5880.', by: 'Dana Kim', by_id: 'U0EXAMPLE01' },
      { seq: 20, at: second(-324.5), type: 'tool.called', turn: 'console:8e2f6b4c1d9a7053', tool: 'arbetern_get_pull_request', call_id: 'call_0008' },
      { seq: 21, at: second(-323.9), type: 'tool.done', turn: 'console:8e2f6b4c1d9a7053', tool: 'arbetern_get_pull_request', call_id: 'call_0008' },
      { seq: 22, at: second(-205.1), type: 'tool.called', turn: 'console:8e2f6b4c1d9a7053', tool: 'arbetern_close_pull_request', call_id: 'call_0009' },
    ],
    confirmations: [
      {
        id: '7d1e3f5a9b2c4d6e',
        session: 'arb_39ea51c07b2d4e8fa6d1c0b94f7e232a',
        speaker: 'U0EXAMPLE01',
        tool: 'close_pull_request',
        summary: `close_pull_request
comment = "Replaced by acme/payments-api#5912."
number = 5880
repo = "acme/checkout"`,
        args_hash: '3b0c1d2e4f5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0',
        state: 'pending',
        asked_at: second(-205.1),
        answer_by: second(394.9),
      },
    ],
    inference: [
      {
        id: 'a1b2c3d4e5f60718',
        at: second(-923.9),
        task: 'route',
        prompt: 'console:5c1d0a7e9b3f4a61',
        outcome: 'used',
        applied: true,
        sent: true,
        model: 'planner',
        took_ms: 640,
        read: 1820,
        cached: 1410,
        wrote: 34,
        instructions: `Pick the model and the pod size for one request.
Answer with JSON: {"model": "...", "size": "light" | "code"}.
`,
        input: [
          { name: 'request', text: 'Add retry with backoff to the uploader and open a pull request.' },
          { name: 'models', text: 'opus, sonnet, haiku' },
        ],
        answer: '{"model":"sonnet","size":"code"}',
      },
      {
        id: 'b2c3d4e5f6a71829',
        at: second(-921.5),
        task: 'plan',
        prompt: 'console:5c1d0a7e9b3f4a61',
        outcome: 'used',
        applied: true,
        sent: true,
        model: 'planner',
        took_ms: 2310,
        read: 5240,
        cached: 3980,
        wrote: 188,
        instructions: `Prepare one request for a session.
Choose the skills that help, from the list you are given, and write a short brief from the person's earlier requests.
Answer with JSON.
`,
        input: [
          { name: 'request', text: 'Add retry with backoff to the uploader and open a pull request.' },
          {
            name: 'earlier requests',
            text: `1. Bump the storage client in payments-api and run the tests.
2. Why are the uploader tests flaky on main?
3. Open a pull request that pins the linter version.`,
          },
          {
            name: 'skills',
            text: `repo-conventions: Branch names, commit messages and pull request rules.
github: How to read code and open pull requests in the acme organization.
oncall-triage: How to read an alert and decide who to page.`,
          },
        ],
        answer: '{"skills":["repo-conventions","github"],"brief":"Dana usually asks for small code changes in acme/payments-api and wants them as pull requests with the tests run."}',
        delivered: 'Add retry with backoff to the uploader and open a pull request.',
      },
    ],
    people: [
      { id: 'U0EXAMPLE01', name: 'Dana Kim', role: 'opener', client: 'browser', state: 'approving', since: at(-3) },
      { id: 'U0EXAMPLE02', name: 'Lin Chen', role: 'collaborator', client: 'desktop', state: 'here', since: at(-2) },
    ],
  },
  arb_7c40d2e19a8b4f63b5e0a1d27c9f4e11: {
    view: {
      id: 'arb_7c40d2e19a8b4f63b5e0a1d27c9f4e11',
      kind: 'console',
      key: 'console:U0EXAMPLE01:7c40d2e19a8b4f63',
      source: 'chat',
      opener: DANA,
      ceiling: CEILING,
      used: { read: ['github', 'datadog'], write: [] },
      title: 'Why did the last checkout deploy fail?',
      state: 'live',
      runner: 'arbetern-run-7c40d2e1-9a8b4',
      created_at: at(-51),
      checked_in_at: at(-51),
      active_at: at(-51),
      start_by: at(-46),
      expires_at: at(429),
      idle_seconds: 1800,
      max_steps: 60,
      last_speaker: DANA,
      events: 12,
      turns: 1,
      usage: { requests: 6, input: 56400, output: 3660, cache_read: 36600, cache_write: 4800, model_ms: 25200, cost_usd: 0.19 },
      tool_calls: 4,
      inferences: 2,
      role: 'opener',
      may_ask: true,
      may_share: true,
      harness: {
        instructions: INSTRUCTIONS,
        context: `The asker is Dana Kim of the platform team. The request came from the console.
Repositories they worked on lately: acme/payments-api, acme/checkout.`,
        brief: '',
        skills: [
          REPO_CONVENTIONS,
          GITHUB,
          { id: 'ci-failure-triage', name: 'CI failure triage', description: 'Find why a build or a deploy failed.' },
          { id: 'datadog-observability', name: 'Datadog observability', description: 'Read logs, metrics and monitors.' },
          { id: 'jira-queries', name: 'Jira queries', description: 'Write searches that find the right issues.' },
          { id: 'test-planning', name: 'Test planning', description: 'Plan the tests a change needs.' },
        ],
        tools: LIGHT_TOOLS,
        model: 'opus',
        model_name: 'Opus',
        model_source: 'chosen',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'light',
        source: 'default',
        notes: ['the inference model did not answer in time'],
      },
    },
    events: [
      { seq: 1, at: second(-3070.1), type: 'turn.started', turn: 'console:1f3a5c7e9b2d4f60', text: 'Why did the last checkout deploy fail?', by: 'Dana Kim', by_id: 'U0EXAMPLE01' },
      { seq: 2, at: second(-3069.5), type: 'tool.called', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_get_workflow_run', call_id: 'call_0001' },
      { seq: 3, at: second(-3068.7), type: 'tool.done', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_get_workflow_run', call_id: 'call_0001' },
      { seq: 4, at: second(-3068.1), type: 'tool.called', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_get_workflow_run', call_id: 'call_0002' },
      { seq: 5, at: second(-3066), type: 'tool.done', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_get_workflow_run', call_id: 'call_0002', failed: true, text: 'github: GET /repos/acme/checkout/actions/jobs/88213/logs: 410 Gone: the logs of this job have expired' },
      { seq: 6, at: second(-3064.9), type: 'text', turn: 'console:1f3a5c7e9b2d4f60', text: 'The job logs have expired, so I am reading the same window from Datadog.' },
      { seq: 7, at: second(-3064.3), type: 'tool.called', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_datadog_search_logs', call_id: 'call_0003' },
      { seq: 8, at: second(-3063), type: 'tool.done', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_datadog_search_logs', call_id: 'call_0003' },
      { seq: 9, at: second(-3062.4), type: 'tool.called', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_get_file_content', call_id: 'call_0004' },
      { seq: 10, at: second(-3061.7), type: 'tool.done', turn: 'console:1f3a5c7e9b2d4f60', tool: 'arbetern_get_file_content', call_id: 'call_0004' },
      { seq: 11, at: second(-3060.6), type: 'text', turn: 'console:1f3a5c7e9b2d4f60', text: 'The last checkout deploy failed in its smoke test, not in the build.\n\n## What happened\n\n| Step | Result | Took |\n| --- | --- | --- |\n| Build image | passed | 3 min 12 s |\n| Roll out to staging | passed | 1 min 40 s |\n| Smoke test | failed | 22 s |\n\nThe smoke test calls `/healthz/payments` and got a 503 three times in a row. The payments client in checkout still reads the old secret name:\n\n```\nPAYMENTS_API_KEY is not set, falling back to PAYMENTS_KEY\ndial payments-api.internal:443: i/o timeout\n```\n\n## What to do\n\n1. Rename the secret reference in `deploy/values-staging.yaml`.\n2. Run the deploy again.\n\nI could not read the deploy logs of the job itself: that call failed, so the lines above come from Datadog.' },
      { seq: 12, at: second(-3060.1), type: 'turn.ended', turn: 'console:1f3a5c7e9b2d4f60', outcome: 'succeeded', steps: 4, text: 'The last checkout deploy failed in its smoke test, not in the build.\n\n## What happened\n\n| Step | Result | Took |\n| --- | --- | --- |\n| Build image | passed | 3 min 12 s |\n| Roll out to staging | passed | 1 min 40 s |\n| Smoke test | failed | 22 s |\n\nThe smoke test calls `/healthz/payments` and got a 503 three times in a row. The payments client in checkout still reads the old secret name:\n\n```\nPAYMENTS_API_KEY is not set, falling back to PAYMENTS_KEY\ndial payments-api.internal:443: i/o timeout\n```\n\n## What to do\n\n1. Rename the secret reference in `deploy/values-staging.yaml`.\n2. Run the deploy again.\n\nI could not read the deploy logs of the job itself: that call failed, so the lines above come from Datadog.' },
    ],
    inference: [
      {
        id: 'c3d4e5f6a7b8293a',
        at: second(-3084.2),
        task: 'route',
        prompt: 'console:1f3a5c7e9b2d4f60',
        outcome: 'used',
        applied: false,
        sent: true,
        model: 'planner',
        took_ms: 580,
        read: 1790,
        cached: 1410,
        wrote: 31,
        input: [{ name: 'request', text: 'Why did the last checkout deploy fail?' }],
        answer: '{"model":"sonnet","size":"light"}',
      },
      {
        id: 'd4e5f6a7b8c93a4b',
        at: second(-3076.1),
        task: 'plan',
        prompt: 'console:1f3a5c7e9b2d4f60',
        outcome: 'slow',
        detail: 'context deadline exceeded',
        applied: false,
        sent: true,
        model: 'planner',
        took_ms: 8000,
        read: 0,
        cached: 0,
        wrote: 0,
        input: [{ name: 'request', text: 'Why did the last checkout deploy fail?' }],
      },
    ],
    people: [{ id: 'U0EXAMPLE01', name: 'Dana Kim', role: 'opener', client: 'browser', state: 'here', since: at(0) }],
  },
  arb_b81f6a3d0c5e47929d4a7e60f1c2b3a4: {
    view: {
      id: 'arb_b81f6a3d0c5e47929d4a7e60f1c2b3a4',
      kind: 'console',
      key: 'console:U0EXAMPLE01:b81f6a3d0c5e4792',
      source: 'chat',
      opener: DANA,
      ceiling: CEILING,
      used: { read: [], write: [] },
      title: 'Summarise this week\'s open incidents for the platform team.',
      state: 'starting',
      created_at: at(0),
      active_at: at(0),
      start_by: at(5),
      harness_by: at(0),
      expires_at: at(480),
      idle_seconds: 1800,
      max_steps: 60,
      pending: [
        {
          key: 'console:9a8b7c6d5e4f3021',
          text: 'Summarise this week\'s open incidents for the platform team.',
          original: 'Summarise this week\'s open incidents for the platform team.',
          speaker: DANA,
          at: at(0),
        },
      ],
      events: 0,
      turns: 0,
      usage: { requests: 0, input: 0, output: 0, cache_read: 0, cache_write: 0, model_ms: 0, cost_usd: 0 },
      tool_calls: 0,
      role: 'opener',
      may_ask: true,
      may_share: true,
    },
    events: [
    ],
  },
  arb_2d9c7e5a1b3f48608a6c4e2f0b1d3c5e: {
    view: {
      id: 'arb_2d9c7e5a1b3f48608a6c4e2f0b1d3c5e',
      kind: 'thread',
      key: 'thread:U0EXAMPLE04:2d9c7e5a1b3f4860',
      source: 'slack',
      opener: PRIYA,
      ceiling: CEILING,
      used: { read: ['datadog'], write: [] },
      channel: 'C0EXAMPLE42',
      thread_ts: '1798150000.000100',
      title: 'Who is on call for payments this weekend, and is anything already firing?',
      state: 'live',
      runner: 'arbetern-run-2d9c7e5a-1b3f4',
      created_at: at(-8),
      checked_in_at: at(-8),
      active_at: at(-8),
      start_by: at(-3),
      expires_at: at(472),
      idle_seconds: 1800,
      max_steps: 60,
      turn: {
        key: 'slack:1798150000.000100',
        text: 'Who is on call for payments this weekend, and is anything already firing?',
        original: 'Who is on call for payments this weekend, and is anything already firing?',
        speaker: PRIYA,
        at: at(-8),
      },
      events: 4,
      turns: 1,
      usage: { requests: 2, input: 18800, output: 1220, cache_read: 12200, cache_write: 1600, model_ms: 8400, cost_usd: 0.03 },
      tool_calls: 2,
      role: '',
      may_ask: false,
      may_share: false,
      harness: {
        instructions: INSTRUCTIONS,
        context: `The asker is Dana Kim of the platform team. The request came from the console.
Repositories they worked on lately: acme/payments-api, acme/checkout.`,
        brief: '',
        skills: [],
        tools: LIGHT_TOOLS,
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'routed',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'light',
        source: 'planner',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-493.1), type: 'turn.started', turn: 'slack:1798150000.000100', text: 'Who is on call for payments this weekend, and is anything already firing?', by: 'Priya Nair', by_id: 'U0EXAMPLE04' },
      { seq: 2, at: second(-492.5), type: 'tool.called', turn: 'slack:1798150000.000100', tool: 'arbetern_datadog_get_on_call', call_id: 'call_0001' },
      { seq: 3, at: second(-491.6), type: 'tool.done', turn: 'slack:1798150000.000100', tool: 'arbetern_datadog_get_on_call', call_id: 'call_0001' },
      { seq: 4, at: second(-491), type: 'tool.called', turn: 'slack:1798150000.000100', tool: 'arbetern_datadog_list_monitors', call_id: 'call_0002' },
    ],
  },
  arb_e4a10b7c6d2f4985a3c1e5d7f9b0a2c4: {
    view: {
      id: 'arb_e4a10b7c6d2f4985a3c1e5d7f9b0a2c4',
      kind: 'workflow',
      key: 'workflow:svc:platform:e4a10b7c6d2f4985',
      source: 'workflow',
      opener: PLATFORM,
      ceiling: CEILING,
      used: { read: ['datadog', 'grafana'], write: [] },
      title: 'On-call alert triage',
      ref: { label: 'platform', workflow: 'oncall-alert-triage', workflow_name: 'On-call alert triage' },
      state: 'live',
      runner: 'arbetern-run-e4a10b7c-6d2f4',
      created_at: at(-2),
      checked_in_at: at(-2),
      active_at: at(-2),
      start_by: at(3),
      expires_at: at(478),
      idle_seconds: 1800,
      max_steps: 60,
      turn: {
        key: 'workflow:oncall-alert-triage:run-0412',
        text: 'Read the monitor 1234567 and the dashboards it links to. Say what changed before it fired, and whether it is over. Post the answer in #incidents.',
        original: 'Read the monitor 1234567 and the dashboards it links to. Say what changed before it fired, and whether it is over. Post the answer in #incidents.',
        speaker: PLATFORM,
        at: at(-2),
      },
      events: 17,
      turns: 1,
      usage: { requests: 3, input: 28200, output: 1830, cache_read: 18300, cache_write: 2400, model_ms: 12600, cost_usd: 0.05 },
      tool_calls: 6,
      role: '',
      may_ask: false,
      may_share: false,
      harness: {
        instructions: INSTRUCTIONS,
        context: '',
        brief: '',
        skills: [REPO_CONVENTIONS],
        tools: LIGHT_TOOLS,
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'pinned',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'light',
        source: 'descriptor',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-135.1), type: 'turn.started', turn: 'workflow:oncall-alert-triage:run-0412', by: 'platform', by_id: 'svc:platform' },
      { seq: 2, at: second(-134.5), type: 'tool.called', turn: 'workflow:oncall-alert-triage:run-0412', tool: 'arbetern_datadog_list_monitors', call_id: 'call_0001' },
      { seq: 3, at: second(-132.7), type: 'tool.done', turn: 'workflow:oncall-alert-triage:run-0412', tool: 'arbetern_datadog_list_monitors', call_id: 'call_0001' },
      { seq: 4, at: second(-132.1), type: 'text', turn: 'workflow:oncall-alert-triage:run-0412', text: 'The monitor watches checkout errors. Its log, its traffic and the releases before it can be read side by side.' },
      { seq: 5, at: second(-131.9), type: 'tool.called', turn: 'workflow:oncall-alert-triage:run-0412', tool: 'subagents_run', call_id: 'call_0002' },
      { seq: 6, at: second(-131.8), type: 'subagent.started', turn: 'workflow:oncall-alert-triage:run-0412', agent: 1, text: 'Releases before the alert', args: { prompt: 'List what was released to checkout between 08:12 and 09:12 UTC. Answer with the time, the version and the pull requests of each release.' } },
      { seq: 7, at: second(-131.8), type: 'subagent.started', turn: 'workflow:oncall-alert-triage:run-0412', agent: 2, text: 'Errors in the checkout log', args: { prompt: 'Read the errors checkout logged from 08:12 UTC on. Answer with each message, how often it came and when it first did.' } },
      { seq: 8, at: second(-131.8), type: 'subagent.started', turn: 'workflow:oncall-alert-triage:run-0412', agent: 3, text: 'Traffic and latency', args: { prompt: 'Compare the traffic and the p95 latency of checkout in the hour before and after 09:12 UTC.' } },
      { seq: 9, at: second(-129.6), type: 'tool.called', turn: 'workflow:oncall-alert-triage:run-0412', agent: 1, tool: 'arbetern_get_pull_request', call_id: '1/call_0001', args: { owner: 'acme', repo: 'checkout', number: '5912', include_diff: 'false' } },
      { seq: 10, at: second(-128.9), type: 'tool.done', turn: 'workflow:oncall-alert-triage:run-0412', agent: 1, tool: 'arbetern_get_pull_request', call_id: '1/call_0001' },
      { seq: 11, at: second(-128.7), type: 'tool.called', turn: 'workflow:oncall-alert-triage:run-0412', agent: 2, tool: 'arbetern_grafana_query_loki', call_id: '2/call_0001', args: { query: '{app="checkout"} |= "ERROR"', from: 'now-2h' } },
      { seq: 12, at: second(-127.8), type: 'tool.done', turn: 'workflow:oncall-alert-triage:run-0412', agent: 2, tool: 'arbetern_grafana_query_loki', call_id: '2/call_0001' },
      { seq: 13, at: second(-126.2), type: 'tool.called', turn: 'workflow:oncall-alert-triage:run-0412', agent: 3, tool: 'arbetern_datadog_query_metrics', call_id: '3/call_0001', args: { query: 'p95:checkout.request.duration{env:prod}', from: 'now-2h' } },
      { seq: 14, at: second(-124.4), type: 'subagent.ended', turn: 'workflow:oncall-alert-triage:run-0412', agent: 1, outcome: 'succeeded', steps: 2, text: 'One release: `v2.41.0` at 09:10 UTC, with #5912 (new address form) and #5915 (retry of failed payments).' },
      { seq: 15, at: second(-124.1), type: 'tool.done', turn: 'workflow:oncall-alert-triage:run-0412', agent: 3, tool: 'arbetern_datadog_query_metrics', call_id: '3/call_0001' },
      { seq: 16, at: second(-119.8), type: 'subagent.ended', turn: 'workflow:oncall-alert-triage:run-0412', agent: 3, outcome: 'succeeded', steps: 2, text: 'Traffic did not change. p95 went from 310 ms to 2.4 s at 09:12 UTC and is still there.' },
      { seq: 17, at: second(-118.3), type: 'tool.called', turn: 'workflow:oncall-alert-triage:run-0412', agent: 2, tool: 'arbetern_grafana_query_loki', call_id: '2/call_0002', args: { query: '{app="checkout"} |= "AddressForm"', from: 'now-2h' } },
    ],
  },
  arb_5f3b9d1e7a2c4064b8e6a4c2d0f1e3b5: {
    view: {
      id: 'arb_5f3b9d1e7a2c4064b8e6a4c2d0f1e3b5',
      kind: 'project',
      key: 'project:svc:application:5f3b9d1e7a2c4064',
      source: 'project',
      opener: APPLICATION,
      ceiling: CEILING,
      used: { read: ['github'], write: ['github'] },
      title: 'Upgrade the HTTP client in acme/checkout',
      ref: { project: 'dependency-upgrades', project_name: 'Dependency upgrades', task: 't-12' },
      state: 'live',
      runner: 'arbetern-run-5f3b9d1e-7a2c4',
      created_at: at(-26),
      checked_in_at: at(-26),
      active_at: at(-24),
      start_by: at(-21),
      expires_at: at(454),
      idle_seconds: 1800,
      max_steps: 60,
      turn: {
        key: 'project:dependency-upgrades:t-12',
        text: 'Upgrade the HTTP client in acme/checkout to its newest minor release, fix what breaks and open one pull request.',
        original: 'Upgrade the HTTP client in acme/checkout to its newest minor release, fix what breaks and open one pull request.',
        speaker: APPLICATION,
        at: at(-26),
      },
      events: 16,
      turns: 1,
      usage: { requests: 14, input: 131600, output: 8540, cache_read: 85400, cache_write: 11200, model_ms: 58800, cost_usd: 0.61 },
      tool_calls: 8,
      role: '',
      may_ask: false,
      may_share: false,
      harness: {
        instructions: INSTRUCTIONS,
        context: '',
        brief: '',
        skills: [REPO_CONVENTIONS, GITHUB],
        tools: CODE_TOOLS,
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'pinned',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'code',
        source: 'descriptor',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-1571.1), type: 'turn.started', turn: 'project:dependency-upgrades:t-12', by: 'application', by_id: 'svc:application' },
      { seq: 2, at: second(-1570.5), type: 'tool.called', turn: 'project:dependency-upgrades:t-12', tool: 'arbetern_search_code', call_id: 'call_0001', args: { query: 'retryablehttp repo:acme/checkout' } },
      { seq: 3, at: second(-1569), type: 'tool.done', turn: 'project:dependency-upgrades:t-12', tool: 'arbetern_search_code', call_id: 'call_0001' },
      { seq: 4, at: second(-1568.4), type: 'tool.called', turn: 'project:dependency-upgrades:t-12', tool: 'shell', call_id: 'call_0002', args: { command: 'go get github.com/hashicorp/go-retryablehttp@latest && go mod tidy', workdir: '/workspace/checkout' } },
      { seq: 5, at: second(-1520.4), type: 'tool.done', turn: 'project:dependency-upgrades:t-12', tool: 'shell', call_id: 'call_0002', exit: 0 },
      { seq: 6, at: second(-1519.8), type: 'tool.called', turn: 'project:dependency-upgrades:t-12', tool: 'read', call_id: 'call_0003', args: { path: 'internal/httpclient/client.go', limit: '200' } },
      { seq: 7, at: second(-1519.6), type: 'tool.done', turn: 'project:dependency-upgrades:t-12', tool: 'read', call_id: 'call_0003' },
      {
        seq: 8,
        at: second(-1519),
        type: 'tool.called',
        turn: 'project:dependency-upgrades:t-12',
        tool: 'edit',
        call_id: 'call_0004',
        args: {
          path: 'internal/httpclient/client.go',
          oldString: `func New(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}`,
          newString: `func New(timeout time.Duration) *http.Client {
	c := retryablehttp.NewClient()
	c.RetryMax = 3
	c.HTTPClient.Timeout = timeout
	c.Logger = nil
	return c.StandardClient()
}`,
        },
      },
      { seq: 9, at: second(-1518.7), type: 'tool.done', turn: 'project:dependency-upgrades:t-12', tool: 'edit', call_id: 'call_0004' },
      {
        seq: 10,
        at: second(-1518.1),
        type: 'tool.called',
        turn: 'project:dependency-upgrades:t-12',
        tool: 'write',
        call_id: 'call_0005',
        args: {
          path: 'internal/httpclient/retry_test.go',
          content: `package httpclient

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientRetries1(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	if _, err := New(time.Second).Get(srv.URL); err != nil {
		t.Fatal(err)
	}
}

func TestClientRetries2(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	if _, err := New(time.Second).Get(srv.URL); err != nil {
		t.Fatal(err)
	}
}

func TestClientRetries3(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 4 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	if _, err := New(time.Second).Get(srv.URL); err != nil {
		t.Fatal(err)
	}
}

func TestClientRetries4(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 5 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	if _, err := New(time.Second).Get(srv.URL); err != nil {
		t.Fatal(err)
	}
}

func TestClientRetries5(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 6 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	if _, err := New(time.Second).Get(srv.URL); err != nil {
		t.Fatal(err)
	}
}

func TestClientRetries6(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 7 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}…`,
        },
      },
      { seq: 11, at: second(-1517.8), type: 'tool.done', turn: 'project:dependency-upgrades:t-12', tool: 'write', call_id: 'call_0005' },
      { seq: 12, at: second(-1517.2), type: 'tool.called', turn: 'project:dependency-upgrades:t-12', tool: 'shell', call_id: 'call_0006', args: { command: 'go build ./... && go test ./... -count=1', workdir: '/workspace/checkout' } },
      { seq: 13, at: second(-1466.2), type: 'tool.done', turn: 'project:dependency-upgrades:t-12', tool: 'shell', call_id: 'call_0006', exit: 2 },
      { seq: 14, at: second(-1465.6), type: 'tool.called', turn: 'project:dependency-upgrades:t-12', tool: 'arbetern_commit_files', call_id: 'call_0007', withheld: true },
      { seq: 15, at: second(-1464), type: 'tool.done', turn: 'project:dependency-upgrades:t-12', tool: 'arbetern_commit_files', call_id: 'call_0007' },
      { seq: 16, at: second(-1463.4), type: 'tool.called', turn: 'project:dependency-upgrades:t-12', tool: 'shell', call_id: 'call_0008', args: { command: 'go test ./internal/httpclient/... -run TestClientRetries -count=1 -v', workdir: '/workspace/checkout' } },
    ],
  },
  arb_a6c8e0f2b4d6481a9c7e5a3b1d0f2e4c: {
    view: {
      id: 'arb_a6c8e0f2b4d6481a9c7e5a3b1d0f2e4c',
      kind: 'console',
      key: 'console:U0EXAMPLE02:a6c8e0f2b4d6481a',
      source: 'chat',
      opener: LIN,
      ceiling: CEILING,
      used: { read: ['datadog', 'grafana', 'github'], write: [] },
      title: 'How is the new address form doing since we turned the flag on?',
      share: [
        { subject: 'user:U0EXAMPLE01', role: 'collaborator', label: 'Dana Kim', added_by: 'U0EXAMPLE02', added_at: at(-32) },
        { subject: 'user:U0EXAMPLE03', role: 'viewer', label: 'Sam Ortiz', added_by: 'U0EXAMPLE02', added_at: at(-32) },
      ],
      state: 'live',
      runner: 'arbetern-run-a6c8e0f2-b4d64',
      created_at: at(-33),
      checked_in_at: at(-33),
      active_at: at(-2),
      start_by: at(-28),
      expires_at: at(447),
      idle_seconds: 1800,
      max_steps: 60,
      pending: [
        {
          key: 'console:4d6f8b0c2e3a5179',
          text: 'When that is done, add the conversion numbers to APP-1182.',
          original: 'When that is done, add the conversion numbers to APP-1182.',
          speaker: DANA,
          at: at(-1),
        },
      ],
      turn: {
        key: 'console:3c5e7a9b1d2f4068',
        text: 'Good enough. Raise it to 50% and tell the checkout channel.',
        original: 'Good enough. Raise it to 50% and tell the checkout channel.',
        speaker: LIN,
        at: at(-4),
      },
      last_speaker: LIN,
      events: 11,
      turns: 2,
      usage: { requests: 7, input: 65800, output: 4270, cache_read: 42700, cache_write: 5600, model_ms: 29400, cost_usd: 0.24 },
      tool_calls: 4,
      role: 'collaborator',
      may_ask: true,
      may_share: false,
      harness: {
        instructions: INSTRUCTIONS,
        context: '',
        brief: '',
        skills: [
          { id: 'repo-conventions', name: 'Repository conventions', description: 'Branch names, commit messages and pull request rules.' },
          { id: 'github', name: 'GitHub', description: 'How to read code and open pull requests in the acme organization.' },
        ],
        tools: CODE_TOOLS,
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'routed',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'code',
        source: 'planner',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-1987.1), type: 'turn.started', turn: 'console:2b4d6f8a0c1e3f57', text: 'How is the new address form doing since we turned the flag on?', by: 'Lin Chen', by_id: 'U0EXAMPLE02' },
      { seq: 2, at: second(-1986.5), type: 'tool.called', turn: 'console:2b4d6f8a0c1e3f57', tool: 'arbetern_datadog_query_metrics', call_id: 'call_0001' },
      { seq: 3, at: second(-1985.4), type: 'tool.done', turn: 'console:2b4d6f8a0c1e3f57', tool: 'arbetern_datadog_query_metrics', call_id: 'call_0001' },
      { seq: 4, at: second(-1984.8), type: 'tool.called', turn: 'console:2b4d6f8a0c1e3f57', tool: 'arbetern_grafana_query_metrics', call_id: 'call_0002' },
      { seq: 5, at: second(-1982.4), type: 'tool.done', turn: 'console:2b4d6f8a0c1e3f57', tool: 'arbetern_grafana_query_metrics', call_id: 'call_0002' },
      { seq: 6, at: second(-1981.3), type: 'text', turn: 'console:2b4d6f8a0c1e3f57', text: 'The flag `checkout.new-address-form` is on for 25% of sessions since Tuesday. Conversion in the flagged group is 3.1%, against 2.9% without it; the gap is inside the noise for this sample.' },
      { seq: 7, at: second(-1980.8), type: 'turn.ended', turn: 'console:2b4d6f8a0c1e3f57', outcome: 'succeeded', steps: 2, text: 'The flag `checkout.new-address-form` is on for 25% of sessions since Tuesday. Conversion in the flagged group is 3.1%, against 2.9% without it; the gap is inside the noise for this sample.' },
      { seq: 8, at: second(-265.1), type: 'turn.started', turn: 'console:3c5e7a9b1d2f4068', text: 'Good enough. Raise it to 50% and tell the checkout channel.', by: 'Lin Chen', by_id: 'U0EXAMPLE02' },
      { seq: 9, at: second(-264.5), type: 'tool.called', turn: 'console:3c5e7a9b1d2f4068', tool: 'arbetern_get_file_content', call_id: 'call_0003' },
      { seq: 10, at: second(-263.7), type: 'tool.done', turn: 'console:3c5e7a9b1d2f4068', tool: 'arbetern_get_file_content', call_id: 'call_0003' },
      { seq: 11, at: second(-145.1), type: 'tool.called', turn: 'console:3c5e7a9b1d2f4068', tool: 'arbetern_commit_files', call_id: 'call_0004' },
    ],
    confirmations: [
      {
        id: '8e2f4a6b0c3d5e7f',
        session: 'arb_a6c8e0f2b4d6481a9c7e5a3b1d0f2e4c',
        speaker: 'U0EXAMPLE02',
        tool: 'commit_files',
        summary: 'commit_files\nbranch = "arbetern/address-form-50"\nfiles = [{"path":"flags/checkout.yaml","content":"new-address-form: 50\\n"}]\nmessage = "feat(flags): raise the new address form to 50%"\nrepo = "acme/checkout"',
        args_hash: '9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d',
        state: 'pending',
        asked_at: second(-145.1),
        answer_by: second(454.9),
      },
    ],
    people: [
      { id: 'U0EXAMPLE02', name: 'Lin Chen', role: 'opener', client: 'browser', state: 'approving', since: at(-2) },
      { id: 'U0EXAMPLE01', name: 'Dana Kim', role: 'collaborator', client: 'browser', state: 'here', since: at(0) },
    ],
  },
  arb_0b2d4f6a8c1e4357a9b1c3d5e7f90a2c: {
    view: {
      id: 'arb_0b2d4f6a8c1e4357a9b1c3d5e7f90a2c',
      kind: 'console',
      key: 'console:U0EXAMPLE03:0b2d4f6a8c1e4357',
      source: 'chat',
      opener: SAM,
      ceiling: CEILING,
      used: { read: ['grafana'], write: [] },
      title: 'Was the warehouse refresh late this morning?',
      share: [{ subject: 'group:S0EXAMPLE77', role: 'viewer', label: '@platform-team', added_by: 'U0EXAMPLE03', added_at: at(-67) }],
      state: 'live',
      runner: 'arbetern-run-0b2d4f6a-8c1e4',
      created_at: at(-70),
      checked_in_at: at(-70),
      active_at: at(-70),
      start_by: at(-65),
      expires_at: at(410),
      idle_seconds: 1800,
      max_steps: 60,
      last_speaker: SAM,
      events: 5,
      turns: 1,
      usage: { requests: 2, input: 18800, output: 1220, cache_read: 12200, cache_write: 1600, model_ms: 8400, cost_usd: 0.04 },
      tool_calls: 1,
      role: 'viewer',
      may_ask: false,
      may_share: false,
      harness: {
        instructions: INSTRUCTIONS,
        context: '',
        brief: '',
        skills: [],
        tools: LIGHT_TOOLS,
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'routed',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'light',
        source: 'planner',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-4209.1), type: 'turn.started', turn: 'console:6a7b8c9d0e1f2a3b', text: 'Was the warehouse refresh late this morning?', by: 'Sam Ortiz', by_id: 'U0EXAMPLE03' },
      { seq: 2, at: second(-4208.5), type: 'tool.called', turn: 'console:6a7b8c9d0e1f2a3b', tool: 'arbetern_grafana_query_metrics', call_id: 'call_0001' },
      { seq: 3, at: second(-4206.8), type: 'tool.done', turn: 'console:6a7b8c9d0e1f2a3b', tool: 'arbetern_grafana_query_metrics', call_id: 'call_0001' },
      { seq: 4, at: second(-4205.7), type: 'text', turn: 'console:6a7b8c9d0e1f2a3b', text: 'The warehouse refresh finished at 04:12 UTC, 38 minutes later than usual. The slow step was the orders table: it waited on a lock held by the nightly export.' },
      { seq: 5, at: second(-4205.2), type: 'turn.ended', turn: 'console:6a7b8c9d0e1f2a3b', outcome: 'succeeded', steps: 1, text: 'The warehouse refresh finished at 04:12 UTC, 38 minutes later than usual. The slow step was the orders table: it waited on a lock held by the nightly export.' },
    ],
  },
  arb_08c4e6a8b0d2f41639b7d5f3a1c0e208: {
    view: {
      id: 'arb_08c4e6a8b0d2f41639b7d5f3a1c0e208',
      kind: 'console',
      key: 'console:U0EXAMPLE01:08c4e6a8b0d2f416',
      source: 'chat',
      opener: DANA,
      ceiling: CEILING,
      used: { read: ['datadog'], write: [] },
      sensitive: ['datadog'],
      title: 'Find the customer hit by the upload errors',
      state: 'done',
      reason: 'idle',
      runner: 'arbetern-run-08c4e6a8-b0d2f',
      created_at: at(-653),
      checked_in_at: at(-653),
      active_at: at(-628),
      ended_at: at(-628),
      start_by: at(-648),
      expires_at: at(-173),
      idle_seconds: 1800,
      max_steps: 60,
      last_speaker: DANA,
      events: 7,
      turns: 1,
      usage: { requests: 4, input: 37600, output: 2440, cache_read: 24400, cache_write: 3200, model_ms: 16800, cost_usd: 0.11 },
      tool_calls: 2,
      role: 'opener',
      may_ask: false,
      may_share: false,
      harness: {
        instructions: INSTRUCTIONS,
        context: `The asker is Dana Kim of the platform team. The request came from the console.
Repositories they worked on lately: acme/payments-api, acme/checkout.`,
        brief: '',
        skills: [],
        tools: LIGHT_TOOLS,
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'routed',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'light',
        source: 'planner',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-39165), type: 'turn.started', turn: 'console:08c4e6a8b0d2f416', by: 'Dana Kim', by_id: 'U0EXAMPLE01', withheld: true },
      { seq: 2, at: second(-39164.4), type: 'tool.called', turn: 'console:08c4e6a8b0d2f416', tool: 'arbetern_datadog_search_logs', call_id: 'call_0001' },
      { seq: 3, at: second(-39163), type: 'tool.done', turn: 'console:08c4e6a8b0d2f416', tool: 'arbetern_datadog_search_logs', call_id: 'call_0001' },
      { seq: 4, at: second(-39162.4), type: 'tool.called', turn: 'console:08c4e6a8b0d2f416', tool: 'arbetern_datadog_search_logs', call_id: 'call_0002' },
      { seq: 5, at: second(-39161.3), type: 'tool.done', turn: 'console:08c4e6a8b0d2f416', tool: 'arbetern_datadog_search_logs', call_id: 'call_0002' },
      { seq: 6, at: second(-39160.2), type: 'text', turn: 'console:08c4e6a8b0d2f416', withheld: true },
      { seq: 7, at: second(-39159.7), type: 'turn.ended', turn: 'console:08c4e6a8b0d2f416', outcome: 'succeeded', steps: 2, withheld: true },
    ],
  },
  arb_09c4e6a8b0d2f41639b7d5f3a1c0e209: {
    view: {
      id: 'arb_09c4e6a8b0d2f41639b7d5f3a1c0e209',
      kind: 'workflow',
      key: 'workflow:svc:platform:09c4e6a8b0d2f416',
      source: 'workflow',
      opener: PLATFORM,
      ceiling: CEILING,
      used: { read: ['github'], write: [] },
      title: 'Nightly dependency audit',
      ref: { label: 'platform', workflow: 'nightly-dependency-audit', workflow_name: 'Nightly dependency audit' },
      state: 'failed',
      reason: 'error',
      detail: 'The model provider answered 529 three times in a row.',
      runner: 'arbetern-run-09c4e6a8-b0d2f',
      created_at: at(-1125),
      checked_in_at: at(-1125),
      active_at: at(-1118),
      ended_at: at(-1118),
      start_by: at(-1120),
      expires_at: at(-645),
      idle_seconds: 1800,
      max_steps: 60,
      last_speaker: PLATFORM,
      events: 5,
      turns: 1,
      usage: { requests: 4, input: 37600, output: 2440, cache_read: 24400, cache_write: 3200, model_ms: 16800, cost_usd: 0.11 },
      tool_calls: 1,
      role: '',
      may_ask: false,
      may_share: false,
      harness: {
        instructions: INSTRUCTIONS,
        context: '',
        brief: '',
        skills: [],
        tools: LIGHT_TOOLS,
        model: 'sonnet',
        model_name: 'Sonnet',
        model_source: 'pinned',
        api: 'messages',
        effort: 'medium',
        max_context: 200000,
        max_output: 32000,
        size: 'light',
        source: 'descriptor',
        notes: [],
      },
    },
    events: [
      { seq: 1, at: second(-67485), type: 'turn.started', turn: 'workflow:09c4e6a8b0d2f416', by: 'platform', by_id: 'svc:platform' },
      { seq: 2, at: second(-67484.4), type: 'tool.called', turn: 'workflow:09c4e6a8b0d2f416', tool: 'arbetern_search_code', call_id: 'call_0001' },
      { seq: 3, at: second(-67483.5), type: 'tool.done', turn: 'workflow:09c4e6a8b0d2f416', tool: 'arbetern_search_code', call_id: 'call_0001' },
      { seq: 4, at: second(-67483.2), type: 'note', turn: 'workflow:09c4e6a8b0d2f416', text: 'the model call failed (overloaded); attempt 3 is scheduled' },
      { seq: 5, at: second(-67482.7), type: 'turn.ended', turn: 'workflow:09c4e6a8b0d2f416', outcome: 'failed', steps: 1 },
    ],
  },
};

const OPEN: Made<SessionsAnswer> = {
  sessions: [
    {
      id: 'arb_39ea51c07b2d4e8fa6d1c0b94f7e232a',
      kind: 'console',
      key: 'console:U0EXAMPLE01:39ea51c07b2d4e8f',
      opener: 'U0EXAMPLE01',
      opener_name: 'Dana Kim',
      title: 'Add retry with backoff to the uploader',
      state: 'live',
      share: [
        { subject: 'user:U0EXAMPLE02', role: 'collaborator', label: 'Lin Chen', added_by: 'U0EXAMPLE01', added_at: at(-13) },
        { subject: 'group:S0EXAMPLE77', role: 'viewer', label: '@platform-team', added_by: 'U0EXAMPLE01', added_at: at(-13) },
      ],
      created_at: at(-15),
    },
    {
      id: 'arb_7c40d2e19a8b4f63b5e0a1d27c9f4e11',
      kind: 'console',
      key: 'console:U0EXAMPLE01:7c40d2e19a8b4f63',
      opener: 'U0EXAMPLE01',
      opener_name: 'Dana Kim',
      title: 'Why did the last checkout deploy fail?',
      state: 'live',
      created_at: at(-51),
    },
    {
      id: 'arb_b81f6a3d0c5e47929d4a7e60f1c2b3a4',
      kind: 'console',
      key: 'console:U0EXAMPLE01:b81f6a3d0c5e4792',
      opener: 'U0EXAMPLE01',
      opener_name: 'Dana Kim',
      title: 'Summarise this week\'s open incidents for the platform team.',
      state: 'starting',
      created_at: at(0),
    },
    {
      id: 'arb_2d9c7e5a1b3f48608a6c4e2f0b1d3c5e',
      kind: 'thread',
      key: 'thread:U0EXAMPLE04:2d9c7e5a1b3f4860',
      opener: 'U0EXAMPLE04',
      opener_name: 'Priya Nair',
      title: 'Who is on call for payments this weekend, and is anything already firing?',
      state: 'live',
      created_at: at(-8),
    },
    {
      id: 'arb_e4a10b7c6d2f4985a3c1e5d7f9b0a2c4',
      kind: 'workflow',
      key: 'workflow:svc:platform:e4a10b7c6d2f4985',
      opener: 'svc:platform',
      opener_name: 'platform',
      title: 'On-call alert triage',
      state: 'live',
      created_at: at(-2),
    },
    {
      id: 'arb_5f3b9d1e7a2c4064b8e6a4c2d0f1e3b5',
      kind: 'project',
      key: 'project:svc:application:5f3b9d1e7a2c4064',
      opener: 'svc:application',
      opener_name: 'application',
      title: 'Upgrade the HTTP client in acme/checkout',
      state: 'live',
      created_at: at(-26),
    },
  ],
  shared: [
    {
      id: 'arb_a6c8e0f2b4d6481a9c7e5a3b1d0f2e4c',
      kind: 'console',
      key: 'console:U0EXAMPLE02:a6c8e0f2b4d6481a',
      opener: 'U0EXAMPLE02',
      opener_name: 'Lin Chen',
      title: 'How is the new address form doing since we turned the flag on?',
      state: 'live',
      share: [
        { subject: 'user:U0EXAMPLE01', role: 'collaborator', label: 'Dana Kim', added_by: 'U0EXAMPLE02', added_at: at(-32) },
        { subject: 'user:U0EXAMPLE03', role: 'viewer', label: 'Sam Ortiz', added_by: 'U0EXAMPLE02', added_at: at(-32) },
      ],
      created_at: at(-33),
    },
    {
      id: 'arb_0b2d4f6a8c1e4357a9b1c3d5e7f90a2c',
      kind: 'console',
      key: 'console:U0EXAMPLE03:0b2d4f6a8c1e4357',
      opener: 'U0EXAMPLE03',
      opener_name: 'Sam Ortiz',
      title: 'Was the warehouse refresh late this morning?',
      state: 'live',
      share: [{ subject: 'group:S0EXAMPLE77', role: 'viewer', label: '@platform-team', added_by: 'U0EXAMPLE03', added_at: at(-67) }],
      created_at: at(-70),
    },
  ],
};

/** A session that comes back all day; without a reason it ends because it completed. One that follows was asked under what the routine listed before it had posted. */
interface Routine { kind: SessionsKind; opener: AccessPrincipal; title: string; minutes: number; reason?: string; follows?: boolean }

const ROUTINE: Routine[] = [
  { kind: 'workflow', opener: DATA, title: 'Warehouse freshness', minutes: 2 },
  { kind: 'thread', opener: PRIYA, title: 'Which release has the new tax rates?', minutes: 34, reason: 'idle' },
  { kind: 'project', opener: PROJECTS, title: 'Give a cart without a currency the shop default', minutes: 22 },
  { kind: 'console', opener: LIN, title: 'Compare the error rate of the last two releases', minutes: 41, reason: 'idle' },
  { kind: 'workflow', opener: PLATFORM, title: 'On-call alert triage', minutes: 3 },
  { kind: 'thread', opener: SAM, title: 'Did the orders export finish?', minutes: 32, reason: 'idle' },
  { kind: 'project', opener: APPLICATION, title: 'Upgrade axios in acme/web-storefront', minutes: 48 },
  { kind: 'workflow', opener: DATA, title: 'Warehouse freshness', minutes: 2 },
  { kind: 'thread', opener: NOOR, title: 'Why is the October invoice so high?', minutes: 38, reason: 'idle' },
  { kind: 'dashboard', opener: APPLICATION, title: 'Release notes draft', minutes: 5 },
  { kind: 'console', opener: DANA, title: 'Draft the write-up of the queue backlog', minutes: 64, reason: 'idle' },
  { kind: 'project', opener: PROJECTS, title: 'Answer the review of acme/checkout-api #431', minutes: 17 },
  { kind: 'thread', opener: TOMAS, title: 'Who can approve a change to the staging database?', minutes: 31, reason: 'idle' },
  { kind: 'workflow', opener: PLATFORM, title: 'On-call alert triage', minutes: 4 },
  { kind: 'thread', opener: LIN, title: 'Is the canary healthy enough to go on?', minutes: 45, reason: 'stopped', follows: true },
  { kind: 'project', opener: APPLICATION, title: 'Upgrade the HTTP client in acme/billing-service', minutes: 9, reason: 'error' },
  { kind: 'workflow', opener: DATA, title: 'Warehouse freshness', minutes: 2 },
  { kind: 'thread', opener: PRIYA, title: 'Summarise the support tickets about refunds', minutes: 36, reason: 'idle' },
  { kind: 'console', opener: SAM, title: 'List the tables nobody has read this quarter', minutes: 52, reason: 'idle' },
];

const SOURCES: Record<SessionsKind, OriginSource> = { thread: 'slack', console: 'chat', workflow: 'workflow', dashboard: 'dashboard', project: 'project' };

function past(id: string, { kind, opener, title, minutes, reason = 'completed', follows }: Routine, ended: number, earlier: string): [string, Sample] {
  const failed = reason === 'error';
  const turn = `${kind}:${id.slice(4, 20)}`;
  const time = (ms: number) => new Date(ms).toISOString();
  const opened = ended - minutes * 60_000;
  return [id, {
    view: {
      id, kind, opener, title, reason,
      key: `${kind}:${opener.id}:${id.slice(4, 20)}`,
      source: SOURCES[kind],
      ceiling: CEILING,
      used: { read: ['github'], write: [] },
      ...(follows ? { draws_on: [earlier] } : {}),
      ...(kind === 'workflow' || kind === 'project' ? { posts: [slackPost('C0EXAMPLE42', time(ended))] } : {}),
      state: failed ? 'failed' : 'done',
      runner: `arbetern-run-${id.slice(4, 12)}`,
      created_at: time(opened), checked_in_at: time(opened), active_at: time(ended), ended_at: time(ended),
      idle_seconds: 1800,
      max_steps: 60,
      last_speaker: opener,
      events: 2,
      turns: 1,
      usage: { requests: 2, input: 18800, output: 1220, cache_read: 12200, cache_write: 1600, model_ms: 8400, cost_usd: 0.04 },
      role: opener === DANA ? 'opener' : '',
      may_ask: false,
      may_share: false,
      harness: { instructions: INSTRUCTIONS, skills: [], tools: LIGHT_TOOLS, model: 'sonnet', model_name: 'Sonnet', model_source: 'routed', api: 'messages', effort: 'medium', size: 'light', source: 'planner', notes: [] },
    },
    events: [
      { seq: 1, at: time(opened), type: 'turn.started', turn, text: title, by: opener.name, by_id: opener.id },
      { seq: 2, at: time(opened + 42_000), type: 'turn.ended', turn, outcome: failed ? 'failed' : 'succeeded', steps: 0, text: failed ? '' : 'Done. This is one of the made-up sessions that fill a busy day.' },
    ],
  }];
}

const DAY_MS = 86_400_000;

function routineOf(days: number, count: number) {
  const start = Date.parse(`${day(days)}T00:00:00Z`);
  const passed = Math.min(Date.now() - start, DAY_MS);
  const id = (i: number) => `arb_${(0xe0d00000 - days * 0x1000 + i).toString(16)}39b7d5f3a1c0e2096a8b0d2f`;
  return Array.from({ length: count }, (_, i) => ROUTINE[i % ROUTINE.length]).flatMap((routine, i) =>
    routine ? [past(id(i), routine, start + passed * (1 - (i + 0.5) / count), id(i + ROUTINE.length - 1))] : []);
}

Object.assign(SESSIONS, Object.fromEntries([...routineOf(0, 240), ...routineOf(-1, 9)]));

const summaryOf = ({ id, kind, key, opener, title, state, reason, created_at, ended_at }: Made<SessionView>): Made<SessionsSummary> =>
  ({ id, kind, key, opener: opener?.id, opener_name: opener?.name, title, state, reason, created_at, ended_at });

const endedOn = (date: string): Made<SessionsAnswer> => ({ sessions: Object.values(SESSIONS).map(s => s.view).filter(view => view.ended_at?.startsWith(date)).map(summaryOf), shared: [] });

export const reads: Reads = {
  '/api/sessions': ({ query }) => {
    const date = query.get('day');
    return date ? endedOn(date) : OPEN;
  },
  '/api/sessions/{id}': ({ parts }) => SESSIONS[parts.id ?? '']?.view,
  '/api/sessions/{id}/events': ({ parts, query }) => {
    const session = SESSIONS[parts.id ?? ''];
    const after = Number(query.get('after')) || 0;
    return session && { state: session.view.state, events: session.events.filter(e => e.seq > after) };
  },
  '/api/sessions/{id}/confirmations': ({ parts }) => {
    const session = SESSIONS[parts.id ?? ''];
    return session && { confirmations: session.confirmations ?? [] };
  },
  '/api/sessions/{id}/inference': ({ parts }) => {
    const session = SESSIONS[parts.id ?? ''];
    return session && { inference: session.inference ?? [] };
  },
  '/api/sessions/{id}/share': ({ parts }) => {
    const session = SESSIONS[parts.id ?? ''];
    return session && { share: (session.view.share ?? []).map(entry => ({ ...entry, can: entry.role })) };
  },
};

export const streams: Streams = {
  '/api/sessions/{id}/stream': ({ parts, query }) => {
    const session = SESSIONS[parts.id ?? ''];
    if (!session) return [];
    const after = Number(query.get('after')) || 0;
    const events = session.events.filter(e => e.seq > after);
    return [
      { event: 'session', data: { ...session.view, has_harness: !!session.view.harness } },
      { event: 'events', id: String(session.events.at(-1)?.seq ?? 0), data: { events } },
      { event: 'confirmations', data: { confirmations: session.confirmations ?? [] } },
      { event: 'presence', data: { people: session.people ?? [] } },
    ];
  },
};
