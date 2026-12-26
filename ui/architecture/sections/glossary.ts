import { render } from '../../js/view.js';
import { table } from '../../js/parts/table.js';

const TERMS: [term: string, meaning: string][] = [
  ['Session', 'One conversation: one record, one opencode process, one pod.'],
  ['Harness', 'What a session runs with: instructions, context, skills, the list of tools, the model and the pod size.'],
  ['Opener, ceiling', 'The person who started the session. Nothing it does may go beyond their access.'],
  ['Planner', 'The small model arbetern hosts itself. It routes a request, rewrites it, picks skills and writes profiles.'],
  ['Route, plan', 'The planner’s two answers for a new session: the model and the pod size first, then the request and the skills.'],
  ['Gateway', 'The listener inside the cluster that is a pod’s only way out: to the model, the tools, git, the browser and downloads.'],
  ['Service principal', 'The identity that workflows, dashboards and projects run as, declared in the access policy.'],
  ['Fence', 'The admission rules, network policies and quota around the session pods.'],
  ['Light pod, code pod', 'Tools only, or a workspace with a shell, checkouts and a browser.'],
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
