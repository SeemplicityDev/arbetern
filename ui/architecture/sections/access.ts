import { html, render } from '../../js/view.js';
import { ROLE_LABELS } from '../../js/state.js';
import { table } from '../../js/parts/table.js';
import { fmtInt } from '../../js/format.js';
import { DEFAULTS, DOCS } from '../facts.gen.js';
import { code, inShort, more, readMore, terms } from '../parts.js';

const GATEWAY: [path: string, serves: string][] = [
  ['/v1/session/checkin, /poll, /events, /ended', 'The session’s mailbox: the harness and the requests go in, what happens comes out.'],
  ['/anthropic/v1/messages, /openai/v1/chat/completions', 'The model. The gateway adds the credential, lets through only the model the harness names, and keeps the session inside its token budget. For a person who connected an AI plan of their own, that plan is asked first.'],
  ['/mcp', 'The tools of the integrations, each call checked against the policy.'],
  ['/git/<owner>/<repo>/…', 'Git over HTTP to GitHub, with arbetern’s own credential.'],
  ['CONNECT host:port', 'The browser of a code session, to listed hosts only. The gateway signs it in, so the pod never has the password.'],
  ['/download/…', 'Downloads for a code session, from listed hosts only.'],
  ['/v1/session/attachments/<name>', 'A file the session hands over, which is kept beside its record.'],
  ['/v1/session/unpushed/<owner>/<repo>', 'What an ending session had not pushed, as a patch, for the next one to go on from.'],
];

const SPECIAL: [id: string, means: string][] = [
  ['web', 'Public pages. Granted like any integration, because an address can carry data out.'],
  ['arbetern', 'Its own workflows, dashboards, sessions and guides: looking them up is a read, making or deleting a dashboard a write.'],
  ['browser, downloads', 'The browser and the downloads of a code session. The browser needs write access, downloads need read access.'],
  ['mcp:<id>', 'A connector. Its tools marked read-only are reads; every other one is a write that a person confirms.'],
];

export function drawAccess(host: HTMLElement) {
  const open = new Set<string>();
  const draw = () => render(html`
    ${inShort('One policy document in the state bucket says who may use arbetern and who may read or write through each integration, and declares the service principals of unattended work. A session never does more than its opener may. Every tool call is checked as it is made, some writes wait for an approval, and what happens is written to the audit log. The pod’s only ways out are DNS and the gateway.')}
    ${terms([
      ['One policy', html`${code('policy/guardrail.json')} holds who may use arbetern, who may read and write each integration, which writes ask first, the console’s roles and the service principals. A subject is everyone, a Slack group, a person, an email address or a domain; what is not listed is denied. Access admins edit it on the console’s Access page, under Policy. A save that started from an older version is refused.`],
      ['The opener is the ceiling', 'A session is given the tools its opener may use and no others. When someone else writes in the thread, each call must be allowed for them and for the opener.'],
      ['Confirmations', 'Some writes always ask first, and the policy’s list adds more. The person the request runs for answers with Approve or Deny, in the Slack thread or in the console, within ten minutes. Unattended runs and API keys are never asked: their writes run when their own rule allows them, so keep those rules short.'],
      ['Git', 'Repositories are reached through the gateway, as arbetern’s own GitHub App. A push may create a branch, and may update only a branch that its conversation created. Anything else goes to a new branch and a pull request.'],
      ['The fence', html`The ${code('helm-sessions')} chart puts admission rules, network policies and a quota around the session pods. A pod’s token is good for one session and stops working the moment the session ends.`],
      ['Sensitive integrations', 'What a deployment marks sensitive never reaches the state bucket. The results stay in memory, a session that read them stores no text from then on, and the audit log keeps the size of its arguments in their place. A person’s console chat, a dashboard, a person’s own AI plan and their own AI client never get such data.'],
      ['Databases', `PostgreSQL and ClickHouse answer with schemas and aggregates, not with rows, and so do the Databricks workspaces a deployment names as holding data. A statement is parsed before it is sent and has to be a single read. Looking up rows by id is a grant of its own, with identifying text masked and ${fmtInt(DEFAULTS.databases.rowsPerHour)} rows an hour for each person.`],
      ['Audit', html`Every tool call that runs, every clone and push, every refusal by the policy, every confirmation, what people read with their own AI clients, and every change to the policy, an API key, a device, a subscription or who a session is shared with goes to ${code('audit/<day>/')} in the bucket, with credentials taken out and long arguments cut.`],
      ['Marks', 'What a session writes to another system, such as a pull request, a comment, a ticket or a Slack message outside its own thread, ends with one line that names the workflow, the project or the person it was written for, with a link to its page in the console. arbetern adds the line itself, so no prompt can leave it out.'],
    ])}
    ${more(open, 'gateway', 'The gateway, the pod’s only door', () => html`
      ${table({
        label: 'What the gateway serves',
        rows: GATEWAY,
        columns: [
          { name: 'Path', head: true, width: '40%', cell: ([path]) => code(path) },
          { name: 'Serves', cell: ([, serves]) => serves },
        ],
      })}
      <p class="guide-text">It listens on a port of its own inside the cluster, which nothing outside can reach. Between two requests it refuses tool calls and pushes.</p>`, draw)}
    ${more(open, 'principals', 'Principals, roles and special integrations', () => html`
      <p class="guide-text">A person is a Slack user; the console matches the signed-in email to one. A service principal, ${code('svc:<name>')}, stands for unattended work and must be declared in the policy. An API key, ${code('key:<id>')}, has a permission set of its own, and only a hash of its token is stored. The desktop app acts as the person who linked it, with a token for that one Mac. A person’s own AI client, such as Claude Code, reads through arbetern as that person and changes nothing. Bots, guests, people from other workspaces and deactivated accounts are outside: Slack messages from them are ignored.</p>
      ${table({
        label: 'The console’s roles',
        rows: Object.entries(ROLE_LABELS),
        columns: [
          { name: 'Role', head: true, width: '24%', cell: ([, [name]]) => name },
          { name: 'Allows', cell: ([, [, allows]]) => allows },
          { name: 'Granted by', width: '28%', cell: ([id]) => (id === 'access_admin' ? html`The setting ${code('ACCESS_ADMINS')}` : html`The policy’s role ${code(id)}`) },
        ],
      })}
      <p class="guide-text">Access admins are named in the deployment’s settings and never in the policy. A role does not replace the right to use arbetern.</p>
      ${table({
        label: 'Integrations that are not a product',
        rows: SPECIAL,
        columns: [
          { name: 'Integration', head: true, width: '24%', cell: ([id]) => code(id) },
          { name: 'What it stands for', cell: ([, means]) => means },
        ],
      })}
      <p class="guide-text">No tool can reach the state bucket.</p>`, draw)}
    ${readMore(DOCS.access, DOCS.sensitive, DOCS.databases, DOCS.sessions, DOCS.gateway)}`, host);
  draw();
}
