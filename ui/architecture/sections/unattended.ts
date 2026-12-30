import { html, render } from '../../js/view.js';
import { plural } from '../../js/format.js';
import { DEFAULTS, DOCS } from '../facts.gen.js';
import { code, inShort, readMore, steps, terms } from '../parts.js';

const list = (items: unknown[]) => html`<ul class="plain-list">${items.map(item => html`<li>${item}</li>`)}</ul>`;

export function drawUnattended(host: HTMLElement) {
  render(html`
    ${inShort('The same sessions, run as a declared service principal, with a harness that comes from the definition and not from the planner. A workflow is a prompt, or a list of tasks, on a trigger. A dashboard is a page that a session writes, or read-only queries with no model at all. A project is a standing goal: a signal names problems, and each gets a session, a branch and a pull request.')}
    ${terms([
      ['Workflows', list([
        'Made by hand on the Workflows page or over the API, or kept in a git repository as a JSON definition with its prompts beside it. One that comes from git is changed in git; the console only pauses and resumes it.',
        'It starts on a schedule (cron, in UTC), by hand, or after another workflow succeeded or failed.',
        'Its tasks run in order in one session. A task can be read-only, have its result checked against a schema, have a time limit, or run only when an input says so. A task can also be a script with no model: its exit status decides.',
        'A task that asks for subagents can hand out parts of its work that do not need each other. They run side by side in the same session, under the rules of the task.',
        'It can take one item a run from a Jira query, from Freshdesk or from a Slack channel. The gateway then refuses a write to any other item of that source.',
        `${plural(DEFAULTS.workflows.failuresBeforeOff, 'failed run')} in a row turn it off. Runs that the infrastructure interrupted are not counted.`,
      ])],
      ['Dashboards', list([
        'A prompt dashboard is a page that a session writes each time it is refreshed, from a template with inputs where that helps.',
        'A sources dashboard runs read-only queries itself, with no session and no model.',
        'A list of viewers can limit who sees one.',
      ])],
      ['Projects', list([
        'A signal names the problems: error groups or a metric in Datadog, Dependabot alerts, or a Jira query.',
        html`Each problem gets one code session, which fixes it and pushes a branch under ${code('arbetern/')}.`,
        'arbetern opens the pull request. A project can ask for follow-through: later rounds answer failing checks and review comments, and then mark the pull request ready.',
        'A fix that needs changes in several repositories of a project that covers an organization stays one problem and one session, with a pull request in each repository, five at most.',
        'It keeps track of whether a merged fix stopped the problem.',
        'Projects are off until a deployment turns them on.',
      ])],
    ])}
    <h3 class="subhead">A project, tick by tick</h3>
    ${steps([
      ['Tick', 'The replica that holds the scheduling lease ticks each enabled project on its interval.'],
      ['Scan', 'It reads the signal and updates what it knows about each problem.'],
      ['Dispatch', 'Within the project’s limits it opens a session for one problem. Rounds on open pull requests go first.'],
      ['Fix', html`The session calls ${code('get_task')}, fixes, pushes its branch in each repository it changed and calls ${code('report_outcome')}.`],
      ['Pull request', 'arbetern checks each branch and opens its pull request, one for each repository.'],
      ['Follow', 'Checks, reviews, the merge and whether the problem came back go into the project’s figures.'],
    ])}
    <h3 class="subhead">Definitions from git</h3>
    <p class="guide-text">Workflows, dashboards, projects and skills can each be read from a git repository, every five minutes unless a deployment sets another interval. What comes from git is read-only in the console, except that a workflow or a project can be paused there. What was made by hand stays beside it and stays editable.</p>
    ${readMore(DOCS.workflows, DOCS.projects, DOCS.gitops)}`, host);
}
