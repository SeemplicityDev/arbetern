import { html, render } from '../../js/view.js';
import { plural } from '../../js/format.js';
import { table } from '../../js/parts/table.js';
import { DEFAULTS, DOCS } from '../facts.gen.js';
import { code, inShort, readMore, steps, terms } from '../parts.js';

const STANDINGS: [says: string, when: string, next: string][] = [
  ['Pull request open', 'Its checks are running, or something happened on it a moment ago.', 'A round starts if the checks or the reviewers leave something to do. If not, it is ready after a quiet while.'],
  ['Fixing', 'A round answers failing checks, review comments or a conflict with the base branch.', 'It pushes to the same branch, answers each comment, and the checks run again.'],
  ['Waits for a person', 'The session asked a question, or a change is not one it can make.', 'An answer on the pull request starts the next round. The question is posted once in the project’s Slack channel, and project admins see it on the Overview.'],
  ['Blocked by failing checks', 'The checks fail for a reason outside its changes.', 'It goes on by itself once they pass.'],
  ['Ready to merge', 'Every check passes and every comment has an answer.', 'A person reviews and merges it. With auto-merge on, GitHub does once the branch’s own rules are met.'],
  ['Out of rounds', 'It used up the rounds the project allows.', 'arbetern says what is left, and a person takes it from there.'],
];

const list = (items: unknown[]) => html`<ul class="plain-list">${items.map(item => html`<li>${item}</li>`)}</ul>`;

export function drawUnattended(host: HTMLElement) {
  render(html`
    ${inShort('The same sessions, run as a declared service principal, with a harness that comes from the definition and not from the planner. A workflow is a prompt, or a list of tasks, on a trigger. A dashboard is a page that a session writes, or read-only queries with no model at all. A project is a standing goal: a signal names problems, and each gets a session, a branch and a pull request that is followed until it is merged.')}
    ${terms([
      ['Workflows', list([
        'Made by hand on the Workflows page or over the API, or kept in a git repository as a JSON definition with its prompts beside it. One that comes from git is changed in git; the console only pauses and resumes it.',
        'It starts on a schedule (cron, in UTC), by hand, or after another workflow succeeded or failed.',
        'Its tasks run in order in one session. A task can be read-only, have its result checked against a schema, have a time limit, or run only when an input says so. A task can also be a script with no model: its exit status decides.',
        'A task that asks for subagents can hand out parts of its work that do not need each other. They run side by side in the same session, under the rules of the task.',
        'It can take one item a run from a Jira query, from Freshdesk or from a Slack channel. The gateway then refuses a write to any other item of that source.',
        `${plural(DEFAULTS.workflows.failuresBeforeOff, 'failed run')} in a row turn it off. A run that the infrastructure interrupted does not count, and is started once more unless it had already changed something.`,
      ])],
      ['Dashboards', list([
        'A prompt dashboard is a page that a session writes each time it is refreshed, from a template with inputs where that helps.',
        'A sources dashboard runs read-only queries itself, with no session and no model.',
        'A list of viewers can limit who sees one.',
      ])],
      ['Projects', list([
        'A signal names the problems: error groups or a metric in Datadog, Dependabot alerts, or a Jira query.',
        html`Each problem becomes a task. One code session fixes it and pushes a branch under ${code('arbetern/')}, and arbetern opens the pull request.`,
        'With follow-through on, later sessions, called rounds, answer failing checks and review comments until the pull request is ready.',
        'What its sessions learn, and what admins and reviewers say, goes into every later work order.',
        'Projects are off until a deployment turns them on.',
      ])],
    ])}
    <h3 class="subhead">A project, tick by tick</h3>
    ${steps([
      ['Tick', 'The replica that holds the scheduling lease ticks each enabled project on its interval.'],
      ['Scan', 'It reads the signal and updates what it knows about each problem.'],
      ['Dispatch', 'Within the project’s limits it opens a session for one problem. Rounds on open pull requests go first.'],
      ['Fix', html`The session reads its work order with ${code('get_task')}: the problem, the rules, the project’s notes and what else is open. It fixes, pushes its branch in each repository it changed and calls ${code('report_outcome')}.`],
      ['Pull request', 'arbetern checks each branch and opens its pull request, one for each repository.'],
      ['Follow', 'It reads the checks and the comments of every open pull request, and starts a round where one needs work.'],
      ['Verdict', 'A merged fix whose problem stays away counts as resolved. One whose problem comes back is worked on again.'],
    ])}
    <h3 class="subhead">How its pull requests stand</h3>
    ${table({
      label: 'How a project’s pull requests stand',
      rows: STANDINGS,
      columns: [
        { name: 'The project’s page says', head: true, width: '24%', cell: ([says]) => says },
        { name: 'When', width: '34%', cell: ([, when]) => when },
        { name: 'What comes next', cell: ([, , next]) => next },
      ],
    })}
    <p class="guide-text">These are the states of a project with follow-through on. Without it, a pull request is left to people once it is open.</p>
    <h3 class="subhead">What else shapes a project</h3>
    ${terms([
      ['Its limits', `How many pull requests may be open, how many sessions run at once and start in a day, and how often one problem is tried. ${plural(DEFAULTS.projects.failuresBeforePause, 'session')} in a row that could not be started pause it.`],
      ['Its conventions', 'What the repository asks of a pull request: a ticket in Jira for each fix, the name of the branch, the form of the title, the labels, and who writes the description.'],
      ['Several repositories', 'A project that covers an organization finds the repository a problem lives in. A fix that needs changes in several stays one task and one session, with a pull request in each, five at most.'],
      ['Questions about it', 'Mention arbetern under one of its notices in Slack. The session that answers knows the task and can read how it was worked on, but does not go on with the work.'],
    ])}
    <h3 class="subhead">Definitions from git</h3>
    <p class="guide-text">Workflows, dashboards, projects and skills can each be read from a git repository, every five minutes unless a deployment sets another interval. What comes from git is read-only in the console, except that a workflow or a project can be paused there. What was made by hand stays beside it and stays editable.</p>
    ${readMore(DOCS.workflows, DOCS.projects, DOCS.gitops)}`, host);
}
