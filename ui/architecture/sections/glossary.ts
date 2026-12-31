import { render } from '../../js/view.js';
import { table } from '../../js/parts/table.js';

const TERMS: [term: string, meaning: string][] = [
  ['Session', 'One conversation: one record, one opencode process, one pod.'],
  ['Harness', 'What a session runs with: instructions, context, skills, the list of tools, the model and the pod size.'],
  ['Opener, ceiling', 'The person who started the session. Nothing it does may go beyond their access.'],
  ['Planner', 'The small model arbetern hosts itself. It routes a request, reads what a short one refers to, picks skills and writes profiles.'],
  ['Route, plan', 'The planner’s two answers for a new session: the model and the pod size first, then what the request refers to and the skills.'],
  ['Tools on request', 'Tools a session may use that are not in its list, since the list has a limited size. The session looks one up and then calls it.'],
  ['Lineup', 'The models a deployment offers. One named without a version runs on its newest release.'],
  ['Gateway', 'The listener inside the cluster that is a pod’s only way out: to the model, the tools, git, the browser and downloads. The console’s Gateway page is something else: people connect an AI client of their own there.'],
  ['Service principal', 'The identity that workflows, dashboards and projects run as, declared in the access policy.'],
  ['Fence', 'The admission rules, network policies and quota around the session pods.'],
  ['Light pod, code pod', 'Tools only, or a workspace with a shell, checkouts and a browser.'],
  ['Subagent', 'A conversation of its own inside a session, for a part of a workflow task that can run beside the others.'],
  ['Signal, task, round', 'What a project watches, one problem it found there, and a later session on that problem’s open pull request.'],
  ['Work order', 'What a project’s session starts from: the problem, the rules, the project’s notes and how to report.'],
  ['Project memory', 'The notes in every work order, from the project’s admins, its earlier sessions and its reviewers.'],
  ['Connector', 'An MCP server whose tools arbetern offers beside those of its own integrations.'],
  ['Sensitive', 'Said of an integration whose results are never written to the state bucket.'],
  ['Lease', 'An object in the state bucket that says which replica does a piece of scheduled work.'],
];

export function drawGlossary(host: HTMLElement) {
  render(table({
    label: 'Glossary',
    rows: TERMS,
    columns: [
      { name: 'Term', head: true, width: '24%', cell: ([term]) => term },
      { name: 'Meaning', cell: ([, meaning]) => meaning },
    ],
  }), host);
}
