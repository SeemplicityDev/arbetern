import { html, render } from '../../js/view.js';
import { fmtInt, plural } from '../../js/format.js';
import { table } from '../../js/parts/table.js';
import { DEFAULTS, DOCS } from '../facts.gen.js';
import { code, inShort, readMore, terms } from '../parts.js';

const { memory } = DEFAULTS;

const KEPT: [what: string, holds: string, told: string][] = [
  ['A person', `What they asked and what they were answered, until they have been silent for ${plural(memory.silentDays, 'day')}.`, `The planner, ${memory.requestsRecalled} of them, to resolve what a new request refers to. The person sees them on the Profile page.`],
  ['A person, summed up', 'Their profile: a few lines on what they work on and how they like their answers, which the planner writes from those requests in the background.', 'Every session the person opens, as a hint.'],
  ['A channel, the organization', 'What was asked in it, counted and summed up.', 'People, on the Context page. What was asked in public channels is open to everyone, the rest to state viewers. No session is told it.'],
  ['The organization, in an admin’s words', `What an access admin wrote on the Context page: what it builds, who its teams are, what its words mean. Up to ${fmtInt(memory.organizationText)} characters.`, 'Every session, unattended ones too.'],
  ['A Slack thread', 'Which sessions answered in it, and which posted there for a workflow or a project.', 'A new session in that thread, with what those sessions did and the changes one of them had not pushed. It gets at least the pod and the level of model of the last one.'],
  ['A project', 'Notes from its admins, its sessions and its reviewers, and a ledger of its problems, sessions and pull requests.', 'Every later session of the project is given the notes.'],
  ['A session', 'What it was asked and answered, its steps, and what each tool was called with.', 'Whoever may open it in the console, and another session that looks it up for them.'],
];

export function drawMemory(host: HTMLElement) {
  render(html`
    ${inShort('A session’s process is gone when the session ends. What should outlast it is written to the state bucket, and a later session is handed only the part that fits its person and its request.')}
    ${table({
      label: 'What outlasts a session',
      rows: KEPT,
      columns: [
        { name: 'Memory of', head: true, width: '22%', cell: ([what]) => what },
        { name: 'What is kept', cell: ([, holds]) => holds },
        { name: 'Who is given it', width: '37%', cell: ([, , told]) => told },
      ],
    })}
    <h3 class="subhead">How it is used</h3>
    ${terms([
      ['A project’s memory', html`A project works from its notes. A session saves what the next one should know with ${code('record_learning')}. A project admin adds and deletes notes on the project’s page, under Memory. When people close one of its pull requests without merging it, what they said becomes a note. Every work order carries them, the admins’ as they stand and the others marked as hints. There is room for a limited number; the oldest that no admin wrote makes way.`],
      ['Looking up a session', html`A session remembers nothing of another one, but it can look one up. ${code('find_sessions')} lists those behind a project, a workflow or a Slack thread, and ${code('read_session')} reads what one was asked, what it answered and how it got there. It finds only what the person asking may open in the console, and a private one, such as a direct message, only where nobody else reads along. Whoever sees the session afterwards needs the same access as for the one it read.`],
      ['Whose it is', 'A person’s requests and profile are shown to them and to state viewers, and never handed to a session of somebody else. What they asked in a public channel also counts into that channel’s summary, which everyone may read.'],
      ['What is not kept', 'What a tool returned. And once a session has read an integration marked sensitive, nothing it writes is kept: not in its transcript, not as the answer to a person’s request, not as a note of a project.'],
      ['Search by meaning', 'Optional. With an S3 Vectors index the planner is given the latest request and the ones closest in meaning, and workflows and dashboards are found by what they are about. Without one it is given the latest, and search goes by words.'],
    ])}
    ${readMore(DOCS.state, DOCS.projects, DOCS.sessions)}`, host);
}
