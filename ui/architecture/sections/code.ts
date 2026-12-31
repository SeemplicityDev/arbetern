import { html, render } from '../../js/view.js';
import { secondsText } from '../../js/lib/schedule.js';
import { table } from '../../js/parts/table.js';
import { DEFAULTS, DOCS, PATHS } from '../facts.gen.js';
import { code, inShort, more, readMore } from '../parts.js';

const names = (list: readonly string[], between = ' ') => list.map((name, i) => html`${i ? between : ''}${code(name)}`);

const PARTS: [part: string, what: string, where: unknown][] = [
  ['Server', 'Takes requests from Slack and the console, opens sessions, and runs the gateway, the schedules and the reading from git. It holds no state; replicas share scheduled work through leases in the bucket.', names(PATHS.server)],
  ['Planner', 'The small model, served by llama.cpp.', names(PATHS.planner)],
  ['Session pods', 'opencode with its supervisor, one Job for each session, light or code.', names(PATHS.pods)],
  ['Subscription pods', 'Optional. One always-on pod for each person who connected their own AI plan, which answers the model calls of that person’s sessions until the plan’s limit is reached.', names(PATHS.subscriptions)],
  ['Gateway for AI clients', 'Optional. arbetern as an MCP server for people’s own AI clients, which read the integrations, the skills and what is remembered with the access of their person.', names(PATHS.gateway)],
  ['Models', 'The lineup a deployment offers and the provider that serves it, Anthropic or Databricks. A model named without a version runs on its newest release.', names(PATHS.models)],
  ['Instructions and skills', 'The rule blocks every session follows, the skills it can be offered, what it is told of its deployment, and arbetern’s own guides, which it reads when it is asked about arbetern.', names(PATHS.instructions)],
  ['Integrations', 'A client for each outside system, the tools sessions call, and connectors to MCP servers.', names(PATHS.integrations)],
  ['Browser and downloads', 'Which hosts a code session reaches through the gateway, and the sign-ins the gateway adds for them.', names(PATHS.code)],
  ['Unattended work', 'Workflows, dashboards and projects.', names(PATHS.unattended)],
  ['Usage', 'What model calls cost, how fast the platform answers, and what became of the pull requests it opened.', names(PATHS.usage)],
  ['State', 'One S3 bucket, with the leases, the queue and the journal of running work in it, and an optional S3 Vectors index for search by meaning.', names(PATHS.state)],
  ['Console', 'The pages, the design guide and this guide. Scripts call the API behind the pages with a key of their own; the API reference in the profile menu lists it.', names(PATHS.console)],
  ['Desktop app', 'A macOS app that shows the console in a window of its own and tells you when something waits for you.', names(PATHS.desktop)],
];

const TOPICS: [topic: string, files: string[]][] = [
  ['Setting up, and every setting', [DOCS.setup, DOCS.configuration]],
  ['Sessions, their limits, the gateway and the Kubernetes side', [DOCS.sessions]],
  ['Slack', [DOCS.slack]],
  ['What a code session can use: a browser, downloads, containers', [DOCS.browser, DOCS.downloads, DOCS.containers]],
  ['Access: the policy, roles, API keys, the audit log', [DOCS.access, DOCS.sensitive]],
  ['What the database tools may return', [DOCS.databases]],
  ['MCP connectors', [DOCS.connectors]],
  ['Sessions on a person’s own AI plan', [DOCS.subscriptions]],
  ['Reading through arbetern with an AI client of one’s own', [DOCS.gateway]],
  ['The planner', [DOCS.planner]],
  ['Workflows and dashboards', [DOCS.workflows]],
  ['Projects', [DOCS.projects]],
  ['Definitions from git', [DOCS.gitops]],
  ['Stored state, what is remembered, and recovery', [DOCS.state]],
  ['The log', [DOCS.logging]],
  ['The console’s design', [DOCS.design]],
  ['The desktop app', [DOCS.desktop]],
  ['This guide, and how to keep it true', [DOCS.architecture]],
];

const STATE: [prefix: string, holds: string][] = [
  ['policy/guardrail.json', 'The access policy'],
  ['audit/<day>/', `The audit log, written by each replica every ${secondsText(DEFAULTS.audit.flushSeconds)}`],
  ['api-keys/, desktop/', 'API keys, each with the hash of its token and never the token, and linked desktop devices'],
  ['sessions/<id>.json, sessions/<id>/', 'A session’s record with its harness and usage; under it the transcript, the planner’s calls, the confirmations and the files it handed over'],
  ['session-keys/, session-branches/, session-threads/, session-index/, session-asked/', 'Which conversation has which open session, the branches a conversation may push, the sessions that wrote in a Slack thread, the lists of open and ended sessions, and the confirmations that wait for a person'],
  ['workflows/, dashboards/, projects/, project-state/', 'Definitions, run history, the latest data of a dashboard, and a project’s ledger and memory'],
  ['skills/, mcp/', 'Stored skills and connectors'],
  ['user-context/, user-profiles/, preferences/, inbox/', 'What is kept of a person’s requests, the profile the planner wrote, their theme and their notices'],
  ['subscriptions/', 'Whose AI plan is connected, in which pod, how far it is used and what it served each day; never the token'],
  ['gateway/', 'Which MCP clients a person connected and what they called each day; never what was read'],
  ['context/', 'What is remembered of each channel and of the organization, put together from everyone’s requests'],
  ['billing/, metrics/, pulls/, budgets/', 'The ledgers behind the Usage page, and how many database rows each person looked up this hour'],
  ['queue/, journal/, locks/', 'Work that waits, work that is running, and the leases replicas share it by'],
  ['gitops/, catalog/', 'How the last reading from git went, and what the search index holds'],
];

export function drawCode(host: HTMLElement) {
  const open = new Set<string>();
  const draw = () => render(html`
    ${inShort('A Go server (Slack, the console and its API, the gateway, the scheduler), an optional planner, a chart of Job templates with the fence around them, one S3 bucket, this console and a desktop app.')}
    ${table({
      label: 'The parts and where they live',
      rows: PARTS,
      columns: [
        { name: 'Part', head: true, width: '17%', cell: ([part]) => part },
        { name: 'What it is', cell: ([, what]) => what },
        { name: 'In the repository', width: '34%', cell: ([, , where]) => where },
      ],
    })}
    ${more(open, 'docs', 'Where each topic is written down', () => table({
      label: 'Where each topic is written down',
      rows: TOPICS,
      columns: [
        { name: 'Topic', head: true, width: '50%', cell: ([topic]) => topic },
        { name: 'File', cell: ([, files]) => names(files, ', ') },
      ],
    }), draw)}
    ${more(open, 'integrations', 'Integrations', () => html`<p class="guide-text">Slack, GitHub, Jira and Confluence, AWS (Cost Explorer, Athena, S3), Azure Cost Management, Chorus, ClickHouse, Databricks SQL, Datadog, Document360, Figma, Freshdesk with Freshchat and Freshworks CRM, Google Drive and Sheets, Grafana, PostgreSQL, Salesforce, NVD, PyPI, public web pages, arbetern itself, and any MCP server that is added as a connector. ${code(DOCS.setup)} gives the name each one has in the access policy.</p>`, draw)}
    ${more(open, 'state', 'What is in the state bucket', () => html`
      ${table({
        label: 'What is in the state bucket',
        rows: STATE,
        columns: [
          { name: 'Under', head: true, width: '44%', cell: ([prefix]) => code(prefix) },
          { name: 'Is', cell: ([, holds]) => holds },
        ],
      })}
      <p class="guide-text">arbetern never deletes session records, their events or the audit log. The bucket’s lifecycle rules do, once a deployment sets a time for them. The results of a sensitive integration, and what a session wrote after it read them, are not stored.</p>`, draw)}
    ${more(open, 'recovery', 'When a replica of the server goes away', () => html`
      <p class="guide-text">A session goes on. Its record is in the bucket, and its pod asks the gateway, which every replica serves. Schedules, the reading from git and the sweeps run on the one replica that holds a lease, and another takes the lease over. A replica that is told to stop, as in a rollout, first finishes the model answers and tool calls it is in the middle of, while the others take everything new. What nobody waits for, such as remembering a finished request, is in a queue in the bucket that every replica works on.</p>
      <p class="guide-text">A workflow’s run is in a journal while it works. When its replica is lost, another starts the run once more from the beginning, unless it had already changed something: then it is left at that, and the workflow’s history says that it was interrupted. A project needs no journal, since its ledger says what was under way.</p>`, draw)}
    ${readMore(DOCS.readme, DOCS.state)}`, host);
  draw();
}
