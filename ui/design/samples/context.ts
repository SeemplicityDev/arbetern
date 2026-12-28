import type { Answer } from '../../js/api.js';
import type { CommandsUserContextTurn } from '../../js/api.gen.js';
import type { Made, Reads } from '../sample-api.js';
import { at } from './clock.js';

const HELP = 'C0EXAMPLE10';
const RELEASES = 'C0EXAMPLE11';
const INCIDENTS = 'C0EXAMPLE14';

const DANA = 'U0EXAMPLE01';
const LIN = 'U0EXAMPLE02';
const SAM = 'U0EXAMPLE03';
const PRIYA = 'U0EXAMPLE04';

const TURNS: Made<CommandsUserContextTurn>[] = [
  {
    id: 'c012example', identity: LIN, at: at(-38), channel: HELP,
    question: 'Why is the nightly build of acme/web-app red since Tuesday?',
    answer: 'The build fails in `lint`, not in the tests. A rule added on Tuesday flags 14 files under `src/legacy/`.\n\n• The change: <https://github.com/acme/web-app/pull/2291|#2291>\n• Fastest fix: exclude `src/legacy/` until it is migrated.',
  },
  {
    id: 'c011example', identity: DANA, at: at(-96), channel: RELEASES,
    question: 'Which pull requests still wait for review before the release branch is cut?',
    answer: 'Three wait for review in acme/web-app and one in acme/billing-service. The oldest is two days old.',
  },
  {
    id: 'c010example', identity: PRIYA, at: at(-205), channel: INCIDENTS,
    question: 'Summarise the checkout alerts of the last hour for the incident channel.',
    answer: 'Error rate rose to 4% at 09:05 UTC and is back under 1% since 09:40. One provider timed out.',
  },
  {
    id: 'c009example', identity: SAM, at: at(-340), channel: HELP,
    question: 'What changed in acme/infra-live since the last deploy?',
    answer: 'Two changes: the node pool of the workers grew from 6 to 8, and the queue alarm now pages after 10 minutes.',
  },
  {
    id: 'c008example', identity: DANA, at: at(-1130),
    question: 'Summarise my open tickets.',
    answer: 'You have **4 open tickets**. Two are in review, one waits for a customer and one has had no update for nine days.',
  },
  {
    id: 'c007example', identity: LIN, at: at(-1490), channel: RELEASES,
    question: 'Draft the release notes from the merged pull requests.',
    answer: 'Drafted. 31 pull requests in four groups: checkout, billing, infrastructure and fixes.',
  },
  {
    id: 'c006example', identity: SAM, at: at(-2960), channel: HELP,
    question: 'Is the queue backlog back to normal?',
    answer: 'Yes. It has stayed under 200 messages since 09:00 UTC.',
  },
];

const inChannel = (id: string) => TURNS.filter(turn => turn.channel === id);

const OVERVIEW: Made<Answer<'GET', '/api/context'>> = {
  built: true,
  retention_days: 30,
  about_max: 4000,
  organization: {
    askers: 6,
    about: {
      text: `Acme makes checkout software for online shops: a web application, a billing service and the infrastructure both run on.

Three teams work on it. Platform owns the infrastructure and the delivery pipeline, Payments owns billing, and Storefront owns the web application.
A release goes out every second Thursday from the release branch.`,
      edited_by: DANA,
      editor_name: 'Dana Kim',
      edited_at: at(-4350),
    },
    summary: `The organization builds and runs a web application with a billing service and its own infrastructure. People ask mostly about delivery: why a build or a deploy failed, which pull requests wait for review, and what changed in a service since its last release.

Requests about incidents come in bursts: a summary of the alerts of the last hour, who is on call, and a timeline for the write-up. Most answers are wanted short, with a link to the run, the pull request or the dashboard.`,
    summary_at: at(-172),
    updated: at(-22),
    metrics: {
      turns: 184,
      repos: [
        { name: 'acme/web-app', count: 41 },
        { name: 'acme/infra-live', count: 23 },
        { name: 'acme/billing-service', count: 17 },
        { name: 'acme/automation', count: 9 },
        { name: 'acme/docs', count: 4 },
      ],
      first_seen: at(-41760),
      last_seen: at(-38),
      active_days: 26,
      per_week: 44.4,
      busiest_hour: 9,
    },
    places: { public: 97, private: 21, direct: 38, console: 28 },
    repositories: [
      { name: 'acme/web-app', description: 'The storefront and the checkout pages.', language: 'TypeScript', pushed_at: at(-52), turns: 41 },
      { name: 'acme/infra-live', description: 'The clusters, queues and alarms of every environment.', language: 'HCL', pushed_at: at(-410), turns: 23 },
      { name: 'acme/billing-service', description: 'Invoices, payment providers and refunds.', language: 'Go', pushed_at: at(-190), turns: 17 },
      { name: 'acme/automation', language: 'Python', pushed_at: at(-2900), turns: 9 },
      { name: 'acme/docs', description: 'The handbook and the runbooks.', language: 'Markdown', pushed_at: at(-7300), turns: 4 },
      { name: 'acme/design-tokens', description: 'Colours, sizes and typefaces shared by the web application and the emails.', language: 'TypeScript', pushed_at: at(-11800), turns: 0 },
      { name: 'acme/load-tests', language: 'JavaScript', pushed_at: at(-64000), turns: 0 },
    ],
  },
  channels: [
    { id: HELP, label: '#platform-help', public: true, turns: 58, askers: 5, last_seen: at(-38), written: true },
    { id: RELEASES, label: '#release-train', public: true, turns: 39, askers: 4, last_seen: at(-96), written: true },
    { id: INCIDENTS, label: '#incident-room', public: false, turns: 17, askers: 3, last_seen: at(-205), written: false },
    { id: 'C0EXAMPLE12', note: 'The bot cannot see this channel — it is probably private and the bot is not a member.', public: false, turns: 4, askers: 1, last_seen: at(-6200), written: false },
  ],
  hidden_channels: 0,
  people: [
    { id: DANA, name: 'Dana Kim', title: 'Staff platform engineer', turns: 52, last_seen: at(-96), written: true, open: true, you: true },
    { id: LIN, name: 'Lin Chen', title: 'Release manager', turns: 47, last_seen: at(-38), written: true, open: true },
    { id: SAM, name: 'Sam Ortiz', title: 'Site reliability engineer', turns: 36, last_seen: at(-340), written: true, open: true },
    { id: PRIYA, name: 'Priya Nair', title: 'Backend engineer', turns: 29, last_seen: at(-205), written: false, open: true },
    { id: 'U0EXAMPLE05', name: 'Noor Haddad', turns: 14, last_seen: at(-4400), written: false, open: true },
    { id: 'U0EXAMPLE06', name: 'Tomas Vega', title: 'Data engineer', turns: 6, last_seen: at(-9100), written: false, open: true },
  ],
};

const HELP_CHANNEL: Made<Answer<'GET', '/api/context/channels/{id}'>> = {
  id: HELP,
  label: '#platform-help',
  public: true,
  askers: 5,
  summary: `People come here when a build, a deploy or a queue misbehaves. They ask why something failed, what changed since the last release and whether a backlog has cleared.

Answers are expected in a few lines, with the failing step named and a link to the run or the pull request.`,
  summary_at: at(-410),
  updated: at(-22),
  metrics: {
    turns: 58,
    repos: [
      { name: 'acme/web-app', count: 19 },
      { name: 'acme/infra-live', count: 12 },
      { name: 'acme/automation', count: 5 },
    ],
    first_seen: at(-40100),
    last_seen: at(-38),
    active_days: 21,
    per_week: 14.6,
    busiest_hour: 9,
  },
  turns: inChannel(HELP),
};

const LIN_PROFILE: Made<Answer<'GET', '/api/context/people/{id}'>> = {
  identities: [LIN],
  person: { name: 'Lin Chen', title: 'Release manager', timezone: 'Europe/Lisbon' },
  summary: `Lin runs the weekly release. Asks which pull requests still wait before the branch is cut, drafts the release notes from what was merged, and checks why a nightly build is red.

Likes lists grouped by service, with the pull request numbers kept.`,
  summary_at: at(-900),
  bytes: 18240,
  updated: at(-22),
  metrics: {
    turns: 47,
    channels: [
      { name: RELEASES, label: '#release-train', count: 28 },
      { name: HELP, label: '#platform-help', count: 13 },
      { name: 'D0EXAMPLE02', label: 'Direct message', count: 6 },
    ],
    repos: [
      { name: 'acme/web-app', count: 22 },
      { name: 'acme/billing-service', count: 8 },
    ],
    first_seen: at(-38800),
    last_seen: at(-38),
    active_days: 17,
    per_week: 12.2,
    busiest_hour: 8,
  },
  turns: TURNS.filter(turn => turn.identity === LIN),
};

export const reads: Reads = {
  '/api/context': () => OVERVIEW,
  '/api/context/requests': () => ({ requests: TURNS, whole: true }),
  '/api/context/channels/{id}': ({ parts }) => (parts.id === HELP ? HELP_CHANNEL : undefined),
  '/api/context/people/{id}': ({ parts }) => (parts.id === LIN ? LIN_PROFILE : undefined),
};
