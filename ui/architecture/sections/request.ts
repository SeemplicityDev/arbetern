import { html, render } from '../../js/view.js';
import { secondsText } from '../../js/lib/schedule.js';
import { table } from '../../js/parts/table.js';
import { DEFAULTS, DOCS } from '../facts.gen.js';
import { code, inShort, more, readMore, steps } from '../parts.js';

const { sessions } = DEFAULTS;

const ENTRIES: [from: string, how: string, as: string][] = [
  ['Slack: a channel, a thread or a group message', 'A message that mentions arbetern. The person who started a thread can then just reply, until someone else writes in it. From there on every request needs the mention, and other replies are left alone, so people can talk to each other.', 'The person who wrote'],
  ['Slack: a direct message to arbetern', 'Any message.', 'The person who wrote'],
  ['The console', 'The start box on Overview and on Sessions, in a browser behind the sign-in proxy or in the desktop app.', 'The person signed in'],
  ['The API', 'A request to open a session, sent with an API key that may write sessions.', 'The key'],
  ['A schedule or a signal', 'A workflow’s trigger, a dashboard’s refresh or a project’s signal.', 'A service principal'],
];

const KINDS: [kind: string, opened: string, as: string][] = [
  ['thread', 'A mention in a channel or a thread, or a direct message', 'The person who wrote'],
  ['console', 'The console’s start box, or an API key', 'The person signed in, or the key'],
  ['workflow', 'A workflow that starts: on its schedule, by hand, or after another one', 'The workflow’s service principal'],
  ['dashboard', 'A prompt dashboard that is written again', 'The dashboard’s service principal'],
  ['project', 'A task of a project, or a round on its pull requests', 'The project’s service principal'],
];

export function drawRequest(host: HTMLElement) {
  const open = new Set<string>();
  const draw = () => render(html`
    ${inShort('A request comes from Slack, the console or a schedule. arbetern finds out who asks and what the policy allows them, finds or opens the session of that conversation, starts a pod and plans beside it, and hands the pod its harness when it checks in. The work then goes through the gateway, and the session ends when it has been quiet.')}
    ${steps([
      ['Who, and may they', 'arbetern takes the person from Slack, or from the console’s sign-in proxy, and reads the access policy: may they use it, and which integrations may they read and write.'],
      ['Session', 'One open session for a Slack thread, a direct message or a console chat. A follow-up joins the running session. In Slack, someone whose access does not cover what the session has used gets a session of their own in the same thread.'],
      ['Route, pod, plan', 'The planner’s route picks the model and the pod size, then the Kubernetes Job starts. While it starts, the plan says what a short request refers to and picks up to four skills. A plan that is ready before the pod checks in costs no time.'],
      ['Check-in', 'The supervisor in the pod calls the gateway with the token of its one session and is handed the harness. The session is live from then on. The supervisor then fetches what the work needs and starts opencode.'],
      ['Work', 'opencode reaches the model, the tools and git only through the gateway, which adds the credentials and checks every call against the access of the person who asked and of the opener.'],
      ['End', `After ${secondsText(sessions.idleSeconds)} without a request, or ${secondsText(sessions.lifetimeSeconds)} in all, the session ends and its pod is removed. What lasts is in the state bucket. The next mention starts a new session with the thread so far, no weaker than the last one.`],
      ['Unattended', 'Workflows, prompt dashboards and projects open the same kind of session, as a service principal, with a harness from their definition and not from the planner.'],
    ])}
    <h3 class="subhead">Where a request comes from</h3>
    ${table({
      label: 'Where a request comes from',
      rows: ENTRIES,
      columns: [
        { name: 'From', head: true, width: '24%', cell: ([from]) => from },
        { name: 'How', cell: ([, how]) => how },
        { name: 'It runs as', width: '22%', cell: ([, , as]) => as },
      ],
    })}
    ${more(open, 'session', 'What a session is', () => html`
      ${table({
        label: 'The kinds of session',
        rows: KINDS,
        columns: [
          { name: 'Kind', head: true, width: '16%', cell: ([kind]) => code(kind) },
          { name: 'Opened by', cell: ([, opened]) => opened },
          { name: 'Runs as', width: '32%', cell: ([, , as]) => as },
        ],
      })}
      <p class="guide-text">A session’s id is ${code('arb_')} and 32 hex characters, and its Job is ${code('arbetern-session-')} with the same characters. The supervisor in the pod asks the gateway for the next request and holds the line open until one comes. It sends back what happens: a turn started, text, a tool called, a tool done, a note, a turn ended. The console shows these as they arrive, to everyone who may see the session. Slack gets one “Still working” line while a request runs long, and then the answer.</p>`, draw)}
    ${readMore(DOCS.sessions, DOCS.slack)}`, host);
  draw();
}
