import { html, render } from '../../js/view.js';
import { plural } from '../../js/format.js';
import { secondsText } from '../../js/lib/schedule.js';
import { table } from '../../js/parts/table.js';
import { DEFAULTS, DOCS } from '../facts.gen.js';
import { inShort, readMore, terms } from '../parts.js';

const { planner } = DEFAULTS;

const FALLBACKS: [when: string, then: string][] = [
  ['No planner is set up', 'The default model on a code pod, and a default harness: every skill the person may use, the tools that fit, and their own words.'],
  [`The route takes longer than ${secondsText(planner.routeTimeoutSeconds)}`, 'The default model on a code pod, which fits any work. The plan is still asked.'],
  [`The plan takes longer than ${secondsText(planner.planTimeoutSeconds)}`, 'The model and the pod stay as the route chose them. The harness is the default one.'],
  ['It cannot be reached, or answers with an error', 'Defaults at once. After three failures in a row it is left alone for 15 seconds.'],
  ['A follow-up in a running session', 'Never planned: it goes to the session as written.'],
];

export function drawPlanner(host: HTMLElement) {
  render(html`
    ${inShort('Optional. A small model that llama.cpp serves on CPU, asked twice for each new session of a person. The route picks the model, its effort and the pod size before anything starts. The plan runs while the pod starts: it says what a short request refers to and picks up to four skills. It can grant nothing, and when it is slow or down the session starts with defaults and is never held up.')}
    ${terms([
      ['The route decides', 'Whether the work is on code, which gives a code pod or a light one, and how hard it is: quick, standard or hard. The session then runs on the cheapest model of the lineup that takes that kind of work at that level, at the model’s strongest effort for a hard request and at medium for any other, unless the lineup says otherwise. Where the model leans at least one in five towards the more demanding reading, that reading wins; a level won that way brings the stronger model without its strongest effort. In a thread that had a session before, the new one starts no weaker than that one. A model the person picked in the console is kept, and the route then only sets its effort and sizes the pod.'],
      ['A deployment adds its own rules', 'Which requests it wants served differently, in plain words, and the level, the model or the effort they get. The route names the one rule a request clearly fits, or none, in the same answer. A rule changes neither the pod nor what the session may reach.'],
      ['The plan decides', 'What a short request refers to, such as “it” or “same as last time”; up to four skills; and, where a deployment asks for it, the integrations the work needs. The tools of those, and of the ones the skills name, are the first a session lists. It reads the list of what this person’s access allows, three of their earlier requests, the end of the thread and the request. Every token is time a person waits, so it reads little.'],
      ['It also writes profiles', `Once an hour, for at most ${plural(planner.profilesPerHour, 'person', 'people')} a pass, as many again for channels and the organization, and only while no route or plan needs it.`],
    ])}
    <h3 class="subhead">When it is slow or down</h3>
    ${table({
      label: 'What happens when the planner is slow or down',
      rows: FALLBACKS,
      columns: [
        { name: 'When', head: true, width: '36%', cell: ([when]) => when },
        { name: 'Then', cell: ([, then]) => then },
      ],
    })}
    <p class="guide-text">A request through the API that names its skills is only routed: the session gets exactly those. Workflows, prompt dashboards and projects skip the planner. A workflow names its model and its pod size, light unless it says code. A dashboard runs on the default model in a light pod. A project always gets a code pod and may name its model. Each call to the planner is kept with its session, and the session’s page shows it under “inference model” to the opener and to state viewers.</p>
    ${readMore(DOCS.planner, DOCS.configuration)}`, host);
}
