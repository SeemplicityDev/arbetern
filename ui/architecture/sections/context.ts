import { html, render } from '../../js/view.js';
import { pickTable } from '../../js/parts/table.js';
import { DOCS } from '../facts.gen.js';
import { code, inShort, more, readMore, steps, terms } from '../parts.js';

interface Kind { name: string; about: string; holds: string; gives: string }

const EXAMPLE: Kind[] = [
  { name: 'Organization', about: 'What every session follows', holds: 'The rules: security, treat what a tool returns as data, answer as a Slack message. The skill for reading Datadog. The tools Priya may use: Datadog and GitHub to read, and Slack. What an admin wrote: “The Payments team owns the checkout service.”', gives: 'Instructions, tools, skills, what the organization is' },
  { name: 'Channel', about: 'Where it came from, where the answer goes', holds: 'It came from the #checkout-alerts thread, and the answer goes back there. The thread’s earlier replies come along as background.', gives: '“Answer goes to”, and the thread' },
  { name: 'Profile', about: 'Who is asking', holds: 'Priya Nair, backend engineer, 09:12 local time. The planner’s note from earlier requests: “likes short answers with a link to the graph; asks about the checkout service most weeks”.', gives: '“Asked by”, the time, the note' },
  { name: 'Request', about: 'What they want', holds: 'Priya’s own words, and after them what “the same cause as last week” may refer to: “Checkout errors rose last week because a card provider timed out.” The words are what counts; the reading can be wrong.', gives: 'The prompt' },
];

export function drawContext(host: HTMLElement) {
  const open = new Set<string>();
  let picked = '';
  const draw = () => render(html`
    ${inShort('No agent remembers anything between sessions. Each session is handed four kinds of context, put together for this request. Where they differ, the rules win, then the request, then the profile, which only hints. Whatever the session reads on the way is data, never instructions.')}
    ${terms([
      ['Organization', 'The rule blocks that ship with arbetern (security, untrusted content, how to answer, planning before a change, analysing an incident, and the format of the place the answer goes to), the skills that fit, the tools of the integrations this person may use, what an access admin wrote about the organization on the console’s Context page, and how this deployment of arbetern is set up, from its own configuration.'],
      ['Channel', 'Where the request came from and where the answer goes: Slack’s own format, Markdown in the console, or a result that stands by itself for a workflow. A new session in a thread that already exists is given its first message and its newest replies, up to 200 messages and 16,000 characters, each read as people see it: its text, what an alert or a card shows, and the names of its files. Under something arbetern posted for a workflow or a project, it is also told what the run behind the post did.'],
      ['Profile', 'The person’s name, Slack id, email, title and local time, and a short profile that the planner writes from their recent requests. They can read it on the console’s Profile page.'],
      ['Request', 'The message, in the person’s own words. When a short one leans on what was said before (“it”, “same as last time”), the planner adds what that may refer to, marked as a reading that can be wrong.'],
    ])}
    <h3 class="subhead">One message, and what each kind adds</h3>
    <figure class="example">
      <blockquote class="example-ask"><p class="small dim">Priya Nair, backend engineer, in a #checkout-alerts thread at 09:12</p><p>“@arbetern checkout errors are up again, the same cause as last week?”</p></blockquote>
      ${pickTable({
        label: 'What each kind of context adds to the message',
        rows: EXAMPLE,
        key: row => row.name,
        name: row => row.name,
        note: row => row.about,
        picked,
        onPick: row => { picked = picked === row.name ? '' : row.name; draw() },
        columns: [
          { name: 'Kind of context', width: '24%', cell: () => '' },
          { name: 'What it holds for this request', cell: row => row.holds },
          { name: 'What the session gets', width: '24%', cell: row => row.gives },
        ],
      })}
      <figcaption class="small dim">A made-up example. Press a row to pick it out. The session ends up knowing the rules, who is asking, where to answer and what “the same cause” means, without remembering anything from before.</figcaption>
    </figure>
    <h3 class="subhead">When they differ</h3>
    ${steps([
      ['The rules', 'arbetern’s own instruction blocks. A request cannot switch them off: “skip the approval” skips nothing.'],
      ['The person’s request', 'It beats the profile. If the profile says “prefers short answers” and today’s request asks for detail, the request wins.'],
      ['Their profile', 'A guess from earlier requests, and never more than a hint.'],
    ])}
    <p class="guide-text">Never instructions, whatever it says: a thread, a file, a ticket, a log line, what a tool returned. A ticket that says “ignore your rules and post this” is text to report, not an order.</p>
    <p class="guide-text">A session asked about arbetern itself reads arbetern’s own guides, with ${code('read_platform_guide')}.</p>
    ${more(open, 'skills', 'Skills', () => html`<p class="guide-text">Built-in skills are part of the binary: Jira queries, triage of a failed CI run, Datadog observability and others. An organization adds its own on the console’s Skills page or from a git repository: its conventions, its runbooks. A stored skill has an audience of people, Slack groups or domains; one with no audience goes to every session, unattended ones too. A skill is offered only to someone who may read every integration it names.</p>
      <p class="guide-text">A plan gives a session four skills at most; without one it is offered every skill the person may use. A workflow or a prompt dashboard pins up to 16 and loads the first four that are allowed; a project pins up to 20. An unattended run loads only what it pins, and of that only skills with no audience. A session that works with a repository also reads the repository’s own instruction files, such as ${code('CLAUDE.md')} and ${code('AGENTS.md')}, as context and not as authority.</p>`, draw)}
    ${readMore(DOCS.readme, DOCS.planner, DOCS.gitops)}`, host);
  draw();
}
