import type { Answer } from '../../js/api.js';
import type { Made, Reads } from '../sample-api.js';
import { at } from './clock.js';

const ME: Made<Answer<'GET', '/api/me'>> = {
  anonymous: false,
  kind: 'person',
  id: 'U0EXAMPLE01',
  email: 'dana.kim@example.com',
  name: 'Dana Kim',
  groups: ['S0EXAMPLE77'],
  may_use: true,
  reason: '',
  roles: ['access_admin', 'project_admin', 'connector_admin', 'state_viewer', 'workflow_admin', 'dashboard_admin', 'skill_admin'],
  access: { read: ['github', 'datadog', 'atlassian', 'slack', 'grafana'], write: ['github', 'atlassian'] },
  start: ['platform', 'application', 'data'],
};

const SETTINGS: Made<Answer<'GET', '/api/settings'>> = {
  header: 'arbetern',
  projects: true,
  subscriptions: true,
  gateway: true,
  version: 'v1.42.0',
  desktop: { bridge: 1, min_version: '0.1.0', refresh_idle_hours: 336, refresh_max_hours: 720, signin: true },
};

const ASKED: Made<Answer<'GET', '/api/me/confirmations'>> = {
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
      asked_at: at(-3),
      answer_by: at(7),
      session_title: 'Add retry with backoff to the uploader',
      session_kind: 'console',
    },
  ],
};

const CONTEXT: Made<Answer<'GET', '/api/me/context'>> = {
  identities: ['U0EXAMPLE01', 'dana_kim_example_com-1a2b3c4d'],
  person: { name: 'Dana Kim', title: 'Staff platform engineer', timezone: 'Europe/Berlin' },
  metrics: {
    turns: 18,
    channels: [
      { name: 'C0EXAMPLE10', label: '#platform-help', count: 6 },
      { name: 'C0EXAMPLE11', label: '#release-train', count: 2 },
      { name: 'D0EXAMPLE01', label: 'Direct message', count: 2 },
      { name: 'C0EXAMPLE12', count: 2, note: 'The bot cannot see this channel — it is probably private and the bot is not a member.' },
      { name: 'C0EXAMPLE13', count: 1, note: 'This channel is archived.' },
    ],
    repos: [
      { name: 'acme/web-app', count: 5 },
      { name: 'acme/infra-live', count: 3 },
      { name: 'acme/billing-service', count: 3 },
      { name: 'acme/automation', count: 2 },
      { name: 'acme/docs', count: 2 },
    ],
    first_seen: at(-25340),
    last_seen: at(-98),
    active_days: 13,
    per_week: 7.2,
    busiest_hour: 9,
    unnamed_channels: 2,
  },
  turns: [
    {
      id: 't018example',
      identity: 'U0EXAMPLE01',
      at: at(-98),
      channel: 'C0EXAMPLE10',
      question: 'why is the release branch of web-app red?',
      answer: '*The integration job fails since this morning.* Two invoice export tests time out because the new worker reads another queue.\n• Failing check: <https://github.com/acme/web-app/actions|integration>\n• First bad commit: `4be19c2`\nI can open a pull request with the one-line fix.',
    },
    {
      id: 't017example',
      identity: 'dana_kim_example_com-1a2b3c4d',
      at: at(-254),
      question: 'Which checks fail on the release branch, and since when?',
      answer: '## What failed\n\nThe `integration` job of **acme/web-app** fails on the release branch since commit `4be19c2`. Two tests time out:\n\n1. `invoice export retries once` waits for a queue that the new worker no longer reads.\n2. `invoice export gives up` passes alone and fails after the first.\n\n| Check | Result | Took |\n| --- | --- | --- |\n| unit | passed | 2 min |\n| integration | failed | 14 min |\n| lint | passed | 40 s |\n\n```sh\nmake test-integration FOCUS="invoice export"\n```\n\nThe fix is one line in the worker’s queue name. I can open a pull request for it.',
    },
    {
      id: 't016example',
      identity: 'U0EXAMPLE01',
      at: at(-846),
      channel: 'D0EXAMPLE01',
      question: 'open a PR for the cookie refresh fix',
      answer: 'Opened <https://github.com/acme/web-app/pull/1842|acme/web-app #1842>. It refreshes the session cookie when the tab wakes up and adds a test for a tab that slept past the cookie’s life.',
    },
    {
      id: 't015example',
      identity: 'dana_kim_example_com-1a2b3c4d',
      at: at(-2228),
      question: 'Round invoice totals after tax instead of before, and show me what changes for the invoices of last month.',
      answer: `Opened [acme/billing-service #977](https://github.com/acme/billing-service/pull/977).

For last month’s invoices the total changes on **37 of 4,210**, by one cent each. None changes by more.`,
    },
    {
      id: 't014example',
      identity: 'dana_kim_example_com-1a2b3c4d',
      at: at(-3309),
      question: 'Draft a page for the docs on linking the desktop app.',
      answer: `The draft is in [acme/docs #91](https://github.com/acme/docs/pull/91). It covers:

- starting the sign-in from the app
- approving it in the browser
- removing a device under Profile`,
    },
    {
      id: 't013example',
      identity: 'U0EXAMPLE01',
      at: at(-3767),
      channel: 'C0EXAMPLE10',
      question: 'when does the staging certificate end?',
      answer: 'On *2 January 2027*, in 9 days. The certificate check opened <https://github.com/acme/infra-live/pull/1530|a pull request> that renews it.',
    },
    {
      id: 't012example',
      identity: 'U0EXAMPLE01',
      at: at(-5175),
      channel: 'C0EXAMPLE11',
      question: 'is 2026.52 ready to cut?',
      answer: 'Not yet. Two pull requests with the release label are still open, and the nightly audit reports one advisory of high severity in the base image.',
    },
    {
      id: 't011example',
      identity: 'U0EXAMPLE01',
      at: at(-9153),
      channel: 'C0EXAMPLE10',
      question: 'what changed in billing-service since the last deploy?',
      answer: '*7 commits* by 3 people since the deploy of 16 December. The largest is the proration change; the rest are test and dependency updates.',
    },
  ],
  bytes: 48211,
  updated: at(-98),
  summary: `Dana works on the platform team and asks mostly about delivery: why a release branch is red, which pull requests wait for review, and what changed in a service since its last deploy. Questions come in short bursts in the morning, usually from the platform help channel.

Dana prefers answers that start with the conclusion and then name the evidence: the failing check, the commit, the log line. When a fix is small Dana asks for a pull request straight away and reviews it the same day.

Recurring subjects are certificate renewals, the nightly dependency audit, memory limits of the report workers and the cost report of the data team.`,
  summary_at: at(-92),
  summary_for: '5c1d0e9a7b3f2468a0e1c2d3b4f59687',
  fingerprint: '5c1d0e9a7b3f2468a0e1c2d3b4f59687',
  semantic: true,
  retention_days: 90,
  max_turns: 200,
};

const MODELS: Made<Answer<'GET', '/api/models'>> = { models: [{ id: 'opus', name: 'Opus' }, { id: 'sonnet', name: 'Sonnet' }, { id: 'haiku', name: 'Haiku' }] };

const MY_DEVICES: Made<Answer<'GET', '/api/desktop/devices'>> = {
  devices: [
    {
      id: 'd3f1a0c2e4b56789',
      person: 'U0EXAMPLE01',
      email: 'dana.kim@example.com',
      name: 'Dana’s MacBook Pro',
      platform: 'macos',
      app_version: '0.1.4',
      created_at: at(-6604),
      last_used_at: at(-36),
      expires_at: at(36762),
      idle_until: at(19482),
      current: false,
    },
    {
      id: '8b27c91e5f0a3d46',
      person: 'U0EXAMPLE01',
      email: 'dana.kim@example.com',
      name: 'Office desktop',
      platform: 'linux',
      app_version: '0.1.3',
      created_at: at(-19335),
      last_used_at: at(-9058),
      expires_at: at(23802),
      idle_until: at(10842),
      current: false,
    },
    {
      id: '5e90ab14c7d2f638',
      person: 'U0EXAMPLE01',
      email: 'dana.kim@example.com',
      name: '',
      platform: 'windows',
      app_version: '',
      created_at: at(-80),
      expires_at: at(42522),
      idle_until: at(19482),
      current: false,
    },
  ],
};

const ALL_DEVICES: Made<Answer<'GET', '/api/desktop/devices'>> = {
  devices: [
    {
      id: 'd3f1a0c2e4b56789',
      person: 'U0EXAMPLE01',
      email: 'dana.kim@example.com',
      name: 'Dana’s MacBook Pro',
      platform: 'macos',
      app_version: '0.1.4',
      created_at: at(-7199),
      last_used_at: at(-11),
      expires_at: at(36001),
      idle_until: at(20161),
      current: false,
    },
    {
      id: '8b27c91e5f0a3d46',
      person: 'U0EXAMPLE02',
      email: 'lin.chen@example.com',
      name: 'Office desktop',
      platform: 'linux',
      app_version: '0.1.3',
      created_at: at(-20159),
      last_used_at: at(-8639),
      expires_at: at(23041),
      idle_until: at(11521),
      current: false,
    },
    {
      id: '5e90ab14c7d2f638',
      person: 'U0EXAMPLE04',
      email: 'priya.nair@example.com',
      name: '',
      platform: 'windows',
      app_version: '',
      created_at: at(-69),
      expires_at: at(43201),
      idle_until: at(20161),
      current: false,
    },
    {
      id: '1c8e5a90b3d7f264',
      person: 'U0EXAMPLE06',
      email: 'tomas.vega@example.com',
      name: 'Tomas’s laptop with a rather long name for a computer',
      platform: 'macos',
      app_version: '0.1.4',
      created_at: at(-2879),
      last_used_at: at(-179),
      expires_at: at(40321),
      idle_until: at(20161),
      current: false,
    },
  ],
};

const NAMES: Record<string, string> = {
  U0EXAMPLE01: 'Dana Kim',
  U0EXAMPLE02: 'Lin Chen',
  U0EXAMPLE03: 'Sam Ortiz',
  U0EXAMPLE04: 'Priya Nair',
  U0EXAMPLE05: 'Noor Haddad',
  U0EXAMPLE06: 'Tomas Vega',
  S0EXAMPLE77: 'platform-team',
  S0EXAMPLE78: 'data-team',
};

const DIRECTORY: Made<Answer<'GET', '/api/directory'>> = {
  people: [
    { subject: 'user:U0EXAMPLE02', name: 'Lin Chen', email: 'lin.chen@example.com' },
    { subject: 'user:U0EXAMPLE03', name: 'Sam Ortiz', email: 'sam.ortiz@example.com' },
    { subject: 'user:U0EXAMPLE04', name: 'Priya Nair', email: 'priya.nair@example.com' },
    { subject: 'user:U0EXAMPLE05', name: 'Noor Haddad', email: 'noor.haddad@example.com' },
    { subject: 'user:U0EXAMPLE06', name: 'Tomas Vega', email: 'tomas.vega@example.com' },
  ],
  groups: [
    { subject: 'group:S0EXAMPLE77', name: 'Platform team', handle: 'platform-team', members: 7 },
    { subject: 'group:S0EXAMPLE78', name: 'Data team', handle: 'data-team', members: 9 },
  ],
};

const named = (text: string, query: string) => text.toLowerCase().includes(query.trim().toLowerCase());

export const reads: Reads = {
  '/api/me': () => ME,
  '/api/settings': () => SETTINGS,
  '/api/me/confirmations': () => ASKED,
  '/api/me/context': () => CONTEXT,
  '/api/me/preferences': () => ({}),
  '/api/models': () => MODELS,
  '/api/desktop/devices': ({ query }) => (query.get('all') ? ALL_DEVICES : MY_DEVICES),
  '/api/directory': ({ query }) => {
    const q = query.get('q') ?? '';
    return {
      people: (DIRECTORY.people ?? []).filter(p => named(`${p.name} ${p.email}`, q)),
      groups: (DIRECTORY.groups ?? []).filter(g => named(`${g.name} ${g.handle}`, q)),
    };
  },
  '/api/directory/names': ({ query }) => ({
    names: Object.fromEntries((query.get('ids') ?? '').split(',').flatMap(id => (NAMES[id] ? [[id, NAMES[id]]] : []))),
  }),
};
