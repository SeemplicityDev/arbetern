import * as api from '../../api.js';
import type { ApiError, Settled } from '../../api.js';
import type { AccessAction, AccessPolicy, CatalogTool, DashboardsDashboard, IntegrationView, McpConnector, PolicyCatalogAnswer, ProjectsProject, SlackGroup, WorkflowsWorkflow } from '../../api.gen.js';
import { own } from '../../data.js';
import { checkedOf, valueOf } from '../../dom.js';
import { html, nothing, repeat, live } from '../../view.js';
import { state, ROLE_LABELS, policyCards } from '../../state.js';
import { fmtInt, plural, hasTime, errorSentence, errorText } from '../../format.js';
import { logo } from '../../lib/logos.js';
import { runAsText, PROJECT_RUN_AS } from '../../lib/automation.js';
import { finder } from '../../lib/search.js';
import { nameOf, hasName, loadNames, onNames, subjectId } from '../../lib/people.js';
import {
  EVERYONE, fact, partsOf, subjectIn, serviceIn, factsOf, subjectsOf, servicesOf, integrationsOf, dropSubject, dropService,
  channelsOf, setChannels, diff, rebase, docOf, subjectOf, serviceError,
} from '../../lib/policy.js';
import type { Facts, FactValue, Op } from '../../lib/policy.js';
import { openSheet } from '../../lib/sheet.js';
import { toast } from '../../lib/toast.js';
import { sectionHead, tag } from '../../parts/layout.js';
import { loading, couldNotLoad, message, notice, none } from '../../parts/states.js';
import { select, textField, textArea, checkField, search as searchBox, textOf, tickOf } from '../../parts/fields.js';
import { confirmer } from '../../parts/confirm.js';
import type { Confirmer } from '../../parts/confirm.js';
import { person, ago, address } from '../../parts/people.js';
import { icon } from '../../parts/icons.js';
import type { PageContext } from '../../router.js';

const ROLES = Object.keys(ROLE_LABELS).filter(role => role !== 'access_admin');
const LEVELS: Record<AccessAction, string> = { read: 'read', write: 'read and write' };
const DERIVED_MODES = [['', 'Not set'], ['off', 'Off'], ['shadow', 'Shadow: checks and records, refuses nothing'], ['enforce', 'Enforce: refuses a call without it']];
const KIND_ORDER = [EVERYONE, 'domain', 'group', 'email', 'user'];
const KIND_NAMES = { group: 'Slack group', user: 'Slack user', email: 'Email address', domain: 'Email domain' };
const NOTE_WORDS = { 'not set up': 'Not set up', disabled: 'Disabled', 'no tools': 'No tools', unknown: 'Unknown here' };
const CHANGE_ORDER = ['service', 'use', 'role', 'start', 'grant', 'reach', 'channel', 'confirm', 'derived'];
const CHANGES_SHOWN = 3;
const GROUPS_BEFORE_SEARCH = 6;
const FIRST_COLUMN = 268;
const AUDIENCE_COLUMN = 118;
const SERVICE_COLUMN = 150;
const ASKING_COLUMN = 300;

/** Why an integration has nothing to offer here, or '' when it has. */
type Note = keyof typeof NOTE_WORDS | '';

/** How many workflows, dashboards and projects run as a service. */
type Usage = Record<'workflow' | 'dashboard' | 'project', number>;

interface Known {
  name: string;
  note: Note;
}

/** What the deployment offers around the policy: names, tools, Slack groups and what runs as each service. */
interface Info {
  /** The tools of each integration, by its id in the policy. */
  tools: Map<string, CatalogTool[]>;
  known: Map<string, Known>;
  /** What each tool does, by its name. */
  described: Map<string, string>;
  /** Null when the Slack groups could not be listed. */
  groups: SlackGroup[] | null;
  groupById: Map<string, SlackGroup>;
  usage: Map<string, Usage>;
}

interface Editor {
  /** The policy as it was read. */
  base: AccessPolicy | null;
  /** What base grants. */
  before: Facts | null;
  /** What is granted with the staged changes on top. */
  facts: Facts | null;
  /** The audiences shown as columns, also those nothing is ticked for yet. */
  columns: string[];
  info: Info | null;
  /** A service's Slack channels as they were typed, by its name. */
  typed: Map<string, string>;
  showAll: boolean;
}

/** The editor once a policy is read. */
interface Ready extends Editor {
  base: AccessPolicy;
  before: Facts;
  facts: Facts;
  info: Info;
}

interface Audience {
  name: string;
  /** What kind of audience it is, or its Slack handle. */
  kind: string;
  /** Its Slack id, when the directory has no name for it. */
  id?: string;
  /** The Slack user to show by name. */
  person?: string;
}

interface IntegrationRow {
  id: string;
  name: string;
  note: Note;
  tools: CatalogTool[];
  /** Whether the policy names it. */
  named: boolean;
}

interface GridColumn {
  key: string;
  width: number;
  head: unknown;
}

interface GridRow {
  key: string;
  head: unknown;
  cell: (column: string) => unknown;
}

interface GridGroup {
  title: string;
  note?: string;
  rows: GridRow[];
}

/** What the bar of unsaved changes says after a save or a reload. */
interface Problem {
  title: string;
  text: string;
  /** Offers to reload the policy and keep the changes. */
  reload?: boolean;
  /** Said as information, not as a failure. */
  info?: boolean;
}

interface State {
  error: ApiError | null;
  /** What could not be loaded beside the policy. */
  missing: string[];
  /** Staged changes the newer version made differently, so they were left out. */
  skipped: { version: number; ops: Op[] } | null;
  problem: Problem | null;
  saving: boolean;
  /** Whether the bar lists every change. */
  allChanges: boolean;
}

interface Handlers {
  fact: (k: string, value: boolean) => void;
  level: (k: string, which: AccessAction, checked: boolean) => void;
  channels: (name: string, value: string) => void;
  derived: (k: string, value: string) => void;
  showAll: (checked: boolean) => void;
  toggleChanges: () => void;
  hideSkipped: () => void;
  addAudiences: () => void;
  /** Adds the service of that name; a click opens the form that names one. */
  addService: (name: string | Event) => void;
  removeSubject: (subject: string) => void;
  removeService: (name: string) => void;
  discard: () => void;
  save: () => Promise<void>;
  rebase: () => Promise<void>;
}

interface Tab {
  s: State;
  confirm: Confirmer;
  on: Handlers;
}

/** What the tab asks for, in order; the projects only where the deployment has them. */
type Urls = ['/api/access/policy', '/api/access/catalog', '/api/integrations', '/api/mcp', '/api/workflows', '/api/dashboards', ...'/api/projects'[]];

/** The answers to them. */
type Loaded = [Settled<AccessPolicy>, Settled<PolicyCatalogAnswer>, Settled<IntegrationView[] | null>, Settled<McpConnector[] | null>, Settled<WorkflowsWorkflow[] | null>, Settled<DashboardsDashboard[] | null>, ...Settled<ProjectsProject[] | null>[]];

// What is staged outlives the page: it stays while the person looks at another page, and goes on top of the policy
// that is read when they come back.
const ed: Editor = { base: null, before: null, facts: null, columns: [], info: null, typed: new Map(), showAll: false };

// Nothing that reads the editor's parts runs before a policy is read, so a missing part is a bug.
function ready(e: Editor): asserts e is Ready {
  if (!e.base || !e.before || !e.facts || !e.info) throw new Error('The access policy is not read yet.');
}

function usageOf(workflows: WorkflowsWorkflow[] | null | undefined, dashboards: DashboardsDashboard[] | null | undefined, projects: ProjectsProject[] | null | undefined) {
  const usage = new Map<string, Usage>();
  const add = (service: string, what: keyof Usage) => {
    if (!service) return;
    const u = usage.get(service) || { workflow: 0, dashboard: 0, project: 0 };
    u[what]++;
    usage.set(service, u);
  };
  for (const w of workflows || []) add(runAsText(w), 'workflow');
  for (const d of dashboards || []) add(runAsText(d), 'dashboard');
  for (const p of projects || []) add(p.run_as || PROJECT_RUN_AS, 'project');
  return usage;
}

function infoOf(catalog: PolicyCatalogAnswer | undefined, cards: IntegrationView[] | null | undefined, connectors: McpConnector[] | null | undefined, usage: Map<string, Usage>): Info {
  const tools = new Map<string, CatalogTool[]>();
  for (const t of (catalog && catalog.tools) || []) {
    if (!tools.has(t.integration)) tools.set(t.integration, []);
    tools.get(t.integration)?.push(t);
  }
  const merged = policyCards(cards);
  const known = new Map([...merged].map(([id, c]): [string, Known] => [id, { name: c.name, note: c.configured ? '' : 'not set up' }]));
  for (const c of connectors || []) known.set('mcp:' + c.id, { name: c.name, note: c.enabled ? '' : 'disabled' });
  for (const [id, name] of Object.entries<string>((catalog && catalog.labels) || {})) if (!known.has(id)) known.set(id, { name, note: '' });
  const described = new Map<string, string>();
  for (const c of merged.values()) for (const t of c.tools) if (t.description) described.set(t.name, t.description);
  for (const c of connectors || []) for (const t of c.tools || []) if (t.description) described.set(t.name, t.description);
  const groups = catalog && Array.isArray(catalog.groups) ? catalog.groups : null;
  return { tools, known, described, groups, groupById: new Map((groups || []).map((g): [string, SlackGroup] => [g.id, g])), usage };
}

const kindOf = (s: string) => (s === EVERYONE ? EVERYONE : s.slice(0, s.indexOf(':')));
const usersIn = (subjects: string[]) => subjects.filter(s => s.startsWith('user:')).map(subjectId);
const intName = (id: string) => {
  ready(ed);
  return ed.info.known.get(id)?.name || id;
};
const namedIn = (kind: string, facts: Facts) => [...facts.keys()].map(partsOf).filter(p => p[0] === kind).map(p => p[1]);

// The id is shown only when the directory has no name for it.
function audienceOf(s: string): Audience {
  if (s === EVERYONE) return { name: 'Everyone', kind: 'Every full member' };
  const kind = kindOf(s);
  const value = s.slice(kind.length + 1);
  if (kind === 'group') {
    ready(ed);
    const group = ed.info.groupById.get(value);
    if (group) return { name: group.name, kind: group.handle ? '@' + group.handle : KIND_NAMES.group };
    const name = nameOf(value);
    return hasName(value) ? { name, kind: KIND_NAMES.group } : { name: 'A Slack group', kind: KIND_NAMES.group, id: value };
  }
  if (kind === 'user') {
    const name = nameOf(value);
    return hasName(value) ? { name, kind: KIND_NAMES.user, person: value } : { name, kind: KIND_NAMES.user, id: value };
  }
  return { name: value, kind: own(KIND_NAMES, kind) || kind };
}

const who = (s: string) => audienceOf(s).name;

function whoView(s: string) {
  const a = audienceOf(s);
  return a.person ? person(a.person) : address(a.name);
}

function audiences() {
  ready(ed);
  return [...new Set([...ed.columns, ...subjectsOf(ed.facts)])]
    .sort((a, b) => KIND_ORDER.indexOf(kindOf(a)) - KIND_ORDER.indexOf(kindOf(b)) || who(a).localeCompare(who(b)));
}

function integrationRows() {
  ready(ed);
  const named = new Set([...integrationsOf(ed.before), ...integrationsOf(ed.facts)]);
  const ids = new Set([...ed.info.tools.keys(), ...ed.info.known.keys(), ...named]);
  return [...ids].map((id): IntegrationRow => {
    const known = ed.info.known.get(id);
    const tools = ed.info.tools.get(id) || [];
    const note = tools.length ? '' : known ? known.note || 'no tools' : 'unknown';
    return { id, name: intName(id), note, tools, named: named.has(id) };
  }).sort((a, b) => Number(!!a.note) - Number(!!b.note) || a.name.localeCompare(b.name));
}

function usageText(service: string) {
  ready(ed);
  const u = ed.info.usage.get(service);
  return u ? Object.entries<number>(u).filter(([, n]) => n).map(([what, n]) => plural(n, what)).join(', ') : '';
}

function setFact(k: string, value: FactValue | false | undefined) {
  ready(ed);
  if (value === undefined || value === false || value === '') ed.facts.delete(k);
  else ed.facts.set(k, value);
}

function adopt(doc: AccessPolicy, ops: Op[], keepColumns: boolean) {
  ed.base = doc;
  ed.before = factsOf(doc);
  const r = rebase(ed.before, ops);
  ed.facts = r.facts;
  ed.columns = [...new Set([...subjectsOf(ed.facts), ...(keepColumns ? ed.columns : [])])];
  return r.skipped;
}

function staged() {
  if (!ed.facts) return { gone: [], ops: [] };
  ready(ed);
  const left = new Set(subjectsOf(ed.facts));
  const gone = subjectsOf(ed.before).filter(s => !left.has(s));
  const goneServices = servicesOf(ed.before).filter(name => !ed.facts.has(fact.service(name)));
  const ops = diff(ed.before, ed.facts).filter(op => {
    const kind = partsOf(op.key)[0];
    return !gone.includes(subjectIn(op.key)) && (kind === 'service' || !goneServices.includes(serviceIn(op.key)));
  });
  return { gone, ops };
}

/** How many changes to the access policy wait to be saved, on this page or after it was left. */
export function unsavedChanges() {
  const { gone, ops } = staged();
  return gone.length + ops.length;
}

window.addEventListener('beforeunload', event => {
  if (!unsavedChanges()) return;
  event.preventDefault();
  event.returnValue = true;
});

const levelText = (v: FactValue | undefined) => (v ? own(LEVELS, String(v)) : 'no access');
const code = (text: unknown) => html`<span class="code">${text}</span>`;

function opView(op: Op) {
  const [kind, a, b] = partsOf(op.key);
  const on = op.to !== undefined;
  switch (kind) {
    case 'use': return html`<strong>${whoView(a)}</strong> ${on ? 'may use' : 'may no longer use'} the assistant`;
    case 'role': return html`<strong>${whoView(b)}</strong> ${on ? 'becomes' : 'is no longer'} ${(own(ROLE_LABELS, a) || ([a] as const))[0].toLowerCase()}`;
    case 'start': return html`<strong>${whoView(b)}</strong> ${on ? 'may start' : 'may no longer start'} ${code(a)} runs`;
    case 'grant': return html`<strong>${whoView(b)}</strong> on ${intName(a)}: ${levelText(op.to)}, was ${levelText(op.from)}`;
    case 'service': return html`Service ${code(a)} ${on ? 'added' : 'removed'}`;
    case 'reach': return html`Service ${code(a)} on ${intName(b)}: ${levelText(op.to)}, was ${levelText(op.from)}`;
    case 'channel': return html`Service ${code(a)}: Slack channel ${code(b)} ${on ? 'added' : 'removed'}`;
    case 'confirm': return html`${code(a)} ${on ? 'asks to confirm first' : 'no longer asks to confirm'}`;
    case 'derived': return html`Derived check on ${intName(a)}: ${op.to || 'not set'}, was ${op.from || 'not set'}`;
    default: return html`${op.key}`;
  }
}

function changeLines() {
  const { gone, ops } = staged();
  const lines = gone.map(s => ({ order: 0, line: html`<strong>${whoView(s)}</strong> loses every permission` }));
  for (const op of ops) lines.push({ order: CHANGE_ORDER.indexOf(partsOf(op.key)[0]), line: opView(op) });
  return lines.sort((a, b) => a.order - b.order).map(l => l.line);
}

function grid({ label, columns, groups }: { label: string; columns: GridColumn[]; groups: GridGroup[] }) {
  const width = FIRST_COLUMN + columns.reduce((sum, c) => sum + c.width, 0);
  return html`<div class="grid-scroll" role="region" aria-label=${label} tabindex="0">
    <table class="grid" .style=${`width: ${width}px`}>
      <colgroup><col .style=${`width: ${FIRST_COLUMN}px`}>${repeat(columns, c => c.key, c => html`<col .style=${`width: ${c.width}px`}>`)}</colgroup>
      <thead><tr><td class="grid-corner"></td>${repeat(columns, c => c.key, c => c.head)}</tr></thead>
      ${groups.map(g => html`<tbody>
        <tr class="grid-group"><th colspan=${columns.length + 1} scope="rowgroup"><span>${g.title}${g.note ? html`<span class="dim small">${g.note}</span>` : nothing}</span></th></tr>
        ${repeat(g.rows, r => r.key, r => html`<tr><th scope="row">${r.head}</th>${repeat(columns, c => c.key, c => html`<td>${r.cell(c.key)}</td>`)}</tr>`)}
      </tbody>`)}
    </table>
  </div>`;
}

const rowHead = (title: unknown, sub: unknown) => html`<span class="row-title">${title}</span>${sub ? html`<span class="row-sub small dim">${sub}</span>` : nothing}`;

function integrationHead(r: IntegrationRow) {
  const names = (write: boolean) => r.tools.filter(t => !!t.write === write).map(t => t.name);
  const reads = names(false), writes = names(true);
  const more = r.tools.length || r.name !== r.id;
  return html`<span class="row-title">${logo(r.id)}<span>${r.name}</span>${r.note ? tag(NOTE_WORDS[r.note] || r.note) : nothing}</span>
    ${more ? html`<details class="row-more small">
      <summary>${r.tools.length ? plural(r.tools.length, 'tool') : 'Its name in the policy'}</summary>
      ${r.name !== r.id ? html`<p>In the policy: ${code(r.id)}</p>` : nothing}
      ${reads.length ? html`<p>Reads: <span class="code wrap">${reads.join(', ')}</span></p>` : nothing}
      ${writes.length ? html`<p>Writes: <span class="code wrap">${writes.join(', ')}</span></p>` : nothing}
    </details>` : nothing}`;
}

function box(k: string, label: string, on: Handlers) {
  ready(ed);
  return html`<label class="cell-box"><input type="checkbox" aria-label=${label} .checked=${live(ed.facts.has(k))} @change=${(e: Event) => on.fact(k, checkedOf(e))}></label>`;
}

function levels(k: string, holder: string, target: string, on: Handlers) {
  ready(ed);
  const level = ed.facts.get(k);
  return html`<span class="cell-levels">
    <label class="check"><input type="checkbox" aria-label="${holder} may read ${target}" .checked=${live(!!level)} ?disabled=${level === 'write'} @change=${(e: Event) => on.level(k, 'read', checkedOf(e))}><span>Read</span></label>
    <label class="check"><input type="checkbox" aria-label="${holder} may write to ${target}" .checked=${live(level === 'write')} @change=${(e: Event) => on.level(k, 'write', checkedOf(e))}><span>Write</span></label>
  </span>`;
}

function columnHead(t: Tab, { key, asks, title, sub, id = '', isNew, said, remove }: { key: string; asks: string; title: unknown; sub: unknown; id?: string; isNew: boolean; said: string; remove: () => void }) {
  if (t.confirm.isOpen(asks)) return { key, width: ASKING_COLUMN, head: html`<th scope="col" class="asking" data-column=${key}>${t.confirm.view(asks)}</th>` };
  return { key, head: html`<th scope="col" data-column=${key}>
    <span class="column-title wrap">${title}</span>
    <span class="small dim wrap">${sub}</span>
    ${id ? html`<details class="row-more small"><summary>Its id</summary><span class="code wrap">${id}</span></details>` : nothing}
    ${isNew ? html`<span>${tag('New')}</span>` : nothing}
    <button type="button" class="link" @click=${remove}>Remove<span class="visually-hidden"> ${said}</span></button>
  </th>` };
}

function peopleGrid(t: Tab, subjects: string[], services: string[], rows: IntegrationRow[]) {
  ready(ed);
  const stored = new Set(subjectsOf(ed.before));
  const columns = subjects.map(s => ({ width: AUDIENCE_COLUMN, ...columnHead(t, {
    key: s, asks: 'subject ' + s, title: whoView(s), sub: audienceOf(s).kind, id: audienceOf(s).id, isNew: !stored.has(s), said: who(s), remove: () => t.on.removeSubject(s),
  }) }));
  const groups: GridGroup[] = [
    { title: 'Assistant', rows: [{ key: 'use', head: rowHead('Use the assistant', 'Without it nothing below applies.'), cell: s => box(fact.use(s), `${who(s)} may use the assistant`, t.on) }] },
    { title: 'Console roles', note: 'Access admins are named in the deployment’s settings, not here.', rows: ROLES.map(role => {
      const [name = '', allows = ''] = ROLE_LABELS[role] ?? [];
      return { key: role, head: rowHead(name, allows), cell: s => box(fact.role(role, s), `${who(s)}: ${name}`, t.on) };
    }) },
  ];
  if (services.length) {
    groups.push({ title: 'Start runs', note: 'Run now and Render, without changing anything.', rows: services.map(name => ({
      key: name, head: rowHead(code(name), usageText(name) || 'Nothing runs as it.'), cell: s => box(fact.start(name, s), `${who(s)} may start ${name} runs`, t.on),
    })) });
  }
  groups.push({ title: 'Integrations', note: 'Write includes read.', rows: rows.map(r => ({
    key: r.id, head: integrationHead(r), cell: s => levels(fact.grant(r.id, s), who(s), r.name, t.on),
  })) });
  return grid({ label: 'What each audience may do', columns, groups });
}

function servicesGrid(t: Tab, services: string[], rows: IntegrationRow[]) {
  ready(ed);
  const stored = new Set(servicesOf(ed.before));
  const columns = services.map(name => ({ width: SERVICE_COLUMN, ...columnHead(t, {
    key: name, asks: 'service ' + name, title: code(name), sub: usageText(name) || 'Nothing runs as it', isNew: !stored.has(name), said: `the service ${name}`, remove: () => t.on.removeService(name),
  }) }));
  // A column holds one id a line, so the box is as tall as the ids in it.
  const channels = (name: string) => {
    const ids = channelsOf(ed.facts, name);
    return html`<textarea class="field mono cell-input" rows=${Math.max(1, ids.length)} maxlength="400" placeholder="Any" autocapitalize="characters" spellcheck="false" autocomplete="off"
      aria-label="Slack channels ${name} may post in" .value=${live(ed.typed.has(name) ? ed.typed.get(name) : ids.join(', '))} @input=${(e: Event) => t.on.channels(name, valueOf(e))}></textarea>`;
  };
  const groups: GridGroup[] = [
    { title: 'Service', rows: [{ key: 'channels', head: rowHead('Slack channels', 'Channel ids it may post in, comma-separated. Empty means any.'), cell: channels }] },
    { title: 'Integrations', note: 'Write includes read.', rows: rows.map(r => ({ key: r.id, head: integrationHead(r), cell: name => levels(fact.reach(name, r.id), name, r.name, t.on) })) },
  ];
  return grid({ label: 'What each service may reach', columns, groups });
}

function undeclared(t: Tab, services: string[]) {
  ready(ed);
  const names = [...ed.info.usage.keys()].filter(name => !services.includes(name)).sort();
  if (!names.length) return nothing;
  return html`<div class="undeclared" role="alert">
    ${icon('alert', { size: 20 })}
    <div>
      <h3 class="type-row">Runs name ${names.length === 1 ? 'a service' : 'services'} the policy does not declare</h3>
      <p class="small dim">They fail until the service is added.</p>
      <ul>${names.map(name => html`<li>${code(name)}<span class="small dim">${usageText(name)}</span><button type="button" class="button small" @click=${() => t.on.addService(name)}>Add<span class="visually-hidden"> the service ${name}</span></button></li>`)}</ul>
    </div>
  </div>`;
}

function strayTag(name: string) {
  ready(ed);
  for (const tools of ed.info.tools.values()) {
    const found = tools.find(x => x.name === name);
    if (found) return found.write ? 'Asks anyway' : 'A read, never asks';
  }
  return 'Not offered here';
}

function toolBox(t: Tab, name: string, note?: string) {
  ready(ed);
  const k = fact.confirm(name);
  const about = ed.info.described.get(name);
  return html`<label class="check"><input type="checkbox" .checked=${live(ed.facts.has(k))} @change=${(e: Event) => t.on.fact(k, checkedOf(e))}>
    <span>${code(name)}${note ? html` ${tag(note)}` : nothing}${about ? html`<span class="small dim ask-about">${about}</span>` : nothing}</span></label>`;
}

function confirmList(t: Tab) {
  ready(ed);
  const choosable = new Set<string>();
  const rows = [...ed.info.tools].map(([id, tools]) => {
    const writes = tools.filter(x => x.write).sort((a, b) => a.name.localeCompare(b.name));
    const offered = writes.filter(x => !x.confirm);
    const always = writes.filter(x => x.confirm);
    offered.forEach(x => choosable.add(x.name));
    return { id, name: intName(id), offered, always, any: writes.length > 0 };
  }).filter(r => r.any).sort((a, b) => a.name.localeCompare(b.name));
  const stray = [...new Set([...namedIn('confirm', ed.before), ...namedIn('confirm', ed.facts)])].filter(name => !choosable.has(name)).sort();
  if (!rows.length && !stray.length) return none('This deployment offers no write tool.');
  return html`<dl class="asks">
    ${rows.map(r => html`<dt>${logo(r.id)}<span>${r.name}</span></dt>
      <dd>${r.offered.map(x => toolBox(t, x.name))}
        ${r.always.length ? html`<p class="small dim">Always ${r.always.length === 1 ? 'asks' : 'ask'}: <span class="code wrap">${r.always.map(x => x.name).join(', ')}</span></p>` : nothing}</dd>`)}
    ${stray.length ? html`<dt><span>Other entries</span></dt><dd>${stray.map(name => toolBox(t, name, strayTag(name)))}</dd>` : nothing}
  </dl>`;
}

function derivedList(t: Tab) {
  ready(ed);
  const ids = [...new Set([...namedIn('derived', ed.before), ...namedIn('derived', ed.facts)])].sort();
  if (!ids.length) return nothing;
  return html`<section class="policy-section" aria-labelledby="policy-derived-title">
    ${sectionHead('Derived checks', plural(ids.length, 'integration'), { id: 'policy-derived-title' })}
    <p class="section-text small dim">Whether a person must also hold the access in the integration itself. Enforce on an integration without such a check denies every call to it.</p>
    <dl class="facts names derived">${ids.map(id => {
      const k = fact.derived(id);
      return html`<dt><span class="row-title">${logo(id)}<span>${intName(id)}</span></span></dt>
        <dd>${select({ label: `Derived check on ${intName(id)}`, value: String(ed.facts.get(k) || ''), options: DERIVED_MODES, onChange: value => t.on.derived(k, value) })}</dd>`;
    })}</dl>
  </section>`;
}

function problemView(t: Tab) {
  const p = t.s.problem;
  if (!p) return nothing;
  const again = p.reload ? html`<button type="button" class="button" @click=${t.on.rebase}>Reload and keep my changes</button>` : nothing;
  return message({ kind: p.info ? 'info' : 'alert', alert: !p.info, title: p.title, note: p.text, action: again });
}

function saveBar(t: Tab, lines: unknown[]) {
  const s = t.s;
  const shown = s.allChanges ? lines : lines.slice(0, CHANGES_SHOWN);
  return html`<div class="save-bar bleed" role="region" aria-label="Changes that are not saved">
    <div>
      <h3 class="type-row" id="policy-unsaved" aria-live="polite">${plural(lines.length, 'change is', 'changes are')} not saved</h3>
      <p class="small dim">Nobody’s access has changed yet.</p>
      <ul class="change-list small" id="policy-changes">${shown.map(line => html`<li>${line}</li>`)}</ul>
      ${lines.length > CHANGES_SHOWN ? html`<button type="button" class="link" aria-expanded=${s.allChanges ? 'true' : 'false'} aria-controls="policy-changes" @click=${t.on.toggleChanges}>${s.allChanges ? 'Show fewer' : `Show all ${fmtInt(lines.length)}`}</button>` : nothing}
    </div>
    ${t.confirm.isOpen('discard') ? t.confirm.view('discard') : html`<div class="actions">
      <button type="button" class="button" ?disabled=${s.saving} @click=${t.on.discard}>Discard</button>
      <button type="button" class="button primary" aria-busy=${s.saving ? 'true' : nothing} @click=${t.on.save}>Save changes</button>
    </div>`}
    ${problemView(t)}
  </div>`;
}

const reveal = (key: string) => requestAnimationFrame(() => {
  const head = [...document.querySelectorAll<HTMLElement>('[data-page="access"] th[data-column]')].find(el => el.dataset.column === key);
  if (head) head.scrollIntoView({ block: 'nearest', inline: 'nearest' });
});

function addService(name: string, draw: () => void) {
  ready(ed);
  ed.facts.set(fact.service(name), true);
  draw();
  reveal(name);
}

const findGroup = finder<SlackGroup>([{ text: g => g.name }, { text: g => g.handle, weight: 0.8 }]);

function openAudienceForm(draw: () => void) {
  ready(ed);
  const present = new Set(audiences());
  const groups = (ed.info.groups || []).filter(g => !present.has('group:' + g.id));
  const draft = { picked: new Set<string>(), find: '' };
  const hint = ed.info.groups
    ? 'One a line: an email address, which matches that person even as a guest; an email domain, which matches every full member with an address there; or a Slack user id.'
    : 'One a line: an email address, an email domain, or a Slack group or user id, or a Slack link to one. Slack groups could not be listed here.';
  const about = (g: SlackGroup) => [g.handle ? '@' + g.handle : '', plural(g.members, 'member')].filter(Boolean).join(', ');
  const sheet = openSheet({
    title: 'Add audiences',
    note: 'Each one becomes a column of checkboxes.',
    saveLabel: 'Add audiences',
    page: 'access',
    view() {
      const shown = findGroup(groups, draft.find);
      return html`
        ${present.has(EVERYONE) ? nothing : checkField({ name: 'everyone', label: 'Everyone: every full member of the workspace' })}
        ${ed.info.groups ? html`<fieldset class="form-row checks">
          <legend class="field-label">Slack groups</legend>
          ${groups.length > GROUPS_BEFORE_SEARCH ? searchBox({ label: 'Find a Slack group', value: draft.find, onInput: value => { draft.find = value; sheet.redraw() } }) : nothing}
          ${groups.length ? nothing : html`<p class="small dim">Every Slack group is already an audience.</p>`}
          ${groups.length && !shown.length ? html`<p class="small dim">No Slack group matches “${draft.find.trim()}”.</p>` : nothing}
          <div class="pick-list">${repeat(shown, g => g.id, g => html`<label class="check"><input type="checkbox" .checked=${live(draft.picked.has(g.id))}
            @change=${(e: Event) => { if (checkedOf(e)) draft.picked.add(g.id); else draft.picked.delete(g.id) }}><span>${g.name}<span class="small dim pick-about">${about(g)}</span></span></label>`)}</div>
        </fieldset>` : nothing}
        ${textArea({ name: 'subjects', label: 'People and domains', rows: 4, code: true, placeholder: 'someone@example.com', hint })}`;
    },
    save(values) {
      const picked = groups.filter(g => draft.picked.has(g.id)).map(g => 'group:' + g.id);
      if (tickOf(values, 'everyone')) picked.unshift(EVERYONE);
      const lines = textOf(values, 'subjects').split('\n').map(line => line.trim()).filter(Boolean);
      lines.forEach((line, i) => {
        try {
          picked.push(subjectOf(line));
        } catch (err) {
          throw new Error(lines.length > 1 ? `Line ${i + 1}: ${errorText(err)}` : errorText(err));
        }
      });
      const added = [...new Set(picked)].filter(s => !present.has(s));
      if (!added.length) throw new Error('Pick or type an audience that is not a column yet.');
      ed.columns.push(...added);
      loadNames(usersIn(added));
      return () => {
        draw();
        reveal(added[0] ?? '');
      };
    },
  });
}

function openServiceForm(draw: () => void) {
  ready(ed);
  const declared = new Set(servicesOf(ed.facts));
  const named = [...ed.info.usage.keys()].filter(n => !declared.has(n)).sort();
  openSheet({
    title: 'Add a service',
    note: 'A principal for work nobody is present for.',
    saveLabel: 'Add service',
    page: 'access',
    view: () => html`
      ${textField({ name: 'name', label: 'Name', maxlength: 127, placeholder: 'reports', code: true, required: true,
        hint: html`A workflow or dashboard runs as its “Runs as” service, else as its team; a project as its “Runs as” service, else as ${code(PROJECT_RUN_AS)}.` })}
      ${named.length ? html`<div class="form-row">
        <p class="field-label" id="service-named">Named by runs, not declared yet</p>
        <ul class="suggestions" aria-labelledby="service-named">${named.map(n => html`<li><button type="button" class="button small" @click=${(e: Event) => {
          const field = e.currentTarget instanceof HTMLButtonElement ? e.currentTarget.form?.elements.namedItem('name') : null;
          if (field instanceof HTMLInputElement) field.value = n;
        }}>${code(n)}</button><span class="small dim">${usageText(n)}</span></li>`)}</ul>
      </div>` : nothing}`,
    save(values) {
      const name = textOf(values, 'name');
      const problem = serviceError(name) || (declared.has(name) ? `${name} is already a service.` : '');
      if (problem) throw new Error(problem);
      return () => addService(name, draw);
    },
  });
}

/** The access-policy editor: a box to tick for each audience and each service, staged until saved as the policy document. */
export function policyTab(ctx: PageContext, draw: () => void) {
  const s: State = { error: null, missing: [], skipped: null, problem: null, saving: false, allChanges: false };
  const confirm = confirmer(() => draw());

  const urls: Urls = ['/api/access/policy', '/api/access/catalog', '/api/integrations', '/api/mcp', '/api/workflows', '/api/dashboards'];
  if (state.settings.projects) urls.push('/api/projects');

  function show([doc, catalog, cards, connectors, workflows, dashboards, projects = { data: [] }]: Loaded) {
    s.error = doc.error || null;
    if (!doc.error) {
      ed.info = infoOf(catalog.data, cards.data, connectors.data, usageOf(workflows.data, dashboards.data, projects.data));
      const skipped = adopt(doc.data, ed.facts && ed.before ? diff(ed.before, ed.facts) : [], true);
      if (skipped.length) s.skipped = { version: doc.data.version, ops: skipped };
      s.missing = ([['the tool catalogue', catalog], ['the integrations', cards], ['the connectors', connectors], ['the workflows', workflows], ['the dashboards', dashboards], ['the projects', projects]] as const)
        .filter(([, r]) => r.error).map(([what]) => what);
      ready(ed);
      loadNames([...usersIn(subjectsOf(ed.before)), doc.data.updated_by ?? '']);
    }
    draw();
  }

  const load = () => api.swr(urls, results => { if (ctx.alive()) show(results) });

  function changed() {
    if (s.problem && !s.problem.reload) s.problem = null;
    draw();
  }

  function forget() {
    ed.typed.clear();
    s.problem = null;
    s.skipped = null;
    s.allChanges = false;
  }

  const on: Handlers = {
    fact(k, value) { setFact(k, value || undefined); changed() },
    level(k, which, checked) { setFact(k, checked ? which : which === 'write' ? 'read' : undefined); changed() },
    channels(name, value) { ed.typed.set(name, value); ready(ed); setChannels(ed.facts, name, value); changed() },
    derived(k, value) { setFact(k, value); changed() },
    showAll(checked) { ed.showAll = checked; draw() },
    toggleChanges() { s.allChanges = !s.allChanges; draw() },
    hideSkipped() { s.skipped = null; draw() },
    addAudiences: () => openAudienceForm(draw),
    addService: name => (typeof name === 'string' ? addService(name, draw) : openServiceForm(draw)),
    removeSubject(subject) {
      ready(ed);
      const held = [...ed.facts.keys()].filter(k => subjectIn(k) === subject).length;
      const drop = () => {
        dropSubject(ed.facts, subject);
        ed.columns = ed.columns.filter(x => x !== subject);
        changed();
      };
      if (!held) { drop(); return }
      confirm.ask('subject ' + subject, { title: `Remove ${who(subject)}?`, note: `It loses ${plural(held, 'permission')} once you save.`, yes: 'Remove audience', run: drop });
    },
    removeService(name) {
      const used = usageText(name);
      confirm.ask('service ' + name, {
        title: `Remove the service ${name}?`,
        note: used ? `${used} run as it. Their runs fail once you save, until it is added again.` : 'Nothing runs as it. It leaves the policy once you save.',
        yes: 'Remove service',
        run() { ready(ed); dropService(ed.facts, name); ed.typed.delete(name); changed() },
      });
    },
    discard() {
      confirm.ask('discard', {
        title: 'Discard your changes?', note: 'The editor goes back to the stored policy.', yes: 'Discard changes', no: 'Keep them',
        run() {
          ready(ed);
          ed.facts = new Map(ed.before);
          ed.columns = subjectsOf(ed.before);
          forget();
        },
      });
    },
    async save() {
      if (s.saving) return;
      ready(ed);
      const loaded = ed.base.version;
      s.saving = true;
      s.problem = null;
      draw();
      try {
        const saved = await api.put('/api/access/policy', { ...docOf(ed.base, ed.facts), version: loaded });
        adopt(saved, [], false);
        forget();
        toast(`The access policy was saved as version ${fmtInt(saved.version)}`);
      } catch (err) {
        const status = err instanceof api.ApiError ? err.status : 0;
        if (status === 409) {
          s.problem = { reload: true, title: `Not saved: someone else saved the policy after you loaded version ${fmtInt(loaded)}`, text: 'Reload it to put your changes on top of theirs. Where they changed the same permission, theirs stays and yours is listed.' };
        } else if (status === 400) {
          s.problem = { title: 'The server refused this policy', text: errorSentence(err) };
        } else if (status === 403) {
          s.problem = { title: 'Not saved: you may not change the policy', text: errorSentence(err) };
        } else {
          s.problem = { title: 'The policy was not saved', text: `${errorSentence(err)} Your changes are still here; try again.` };
        }
      } finally {
        s.saving = false;
        if (ctx.alive()) draw();
      }
    },
    async rebase() {
      const r = await api.settle(api.get('/api/access/policy', { revalidate: true }));
      if (!ctx.alive()) return;
      if (r.error) {
        s.problem = { reload: true, title: 'The stored policy could not be read', text: errorSentence(r.error) };
      } else {
        ready(ed);
        const skipped = adopt(r.data, diff(ed.before, ed.facts), true);
        forget();
        if (skipped.length) s.skipped = { version: r.data.version, ops: skipped };
        else s.problem = { info: true, title: `Version ${fmtInt(r.data.version)} is loaded with your changes on top`, text: 'Review them and save again.' };
      }
      draw();
    },
  };
  const t: Tab = { s, confirm, on };

  function view() {
    if (!ed.base) {
      if (!s.error) return loading('the access policy', 6);
      const refused = s.error.status === 403;
      return couldNotLoad({ title: 'The access policy could not be read', error: refused ? null : s.error, note: refused ? 'The server refused: the access policy is for access admins.' : 'Nobody’s access has changed.', retry: load });
    }
    ready(ed);
    const doc = ed.base;
    const subjects = audiences();
    const services = servicesOf(ed.facts).sort();
    const rows = integrationRows();
    const hidden = rows.filter(r => r.note && !r.named).length;
    const shown = rows.filter(r => !r.note || r.named || ed.showAll);
    const lines = changeLines();
    const asked = namedIn('confirm', ed.facts).length;
    return html`
      <p class="tab-text">Version ${fmtInt(doc.version)}, ${hasTime(doc.updated_at)
        ? html`saved ${ago(doc.updated_at)}${doc.updated_by ? html` by ${person(doc.updated_by)}` : nothing}`
        : 'never saved from the console'}. Changes are staged here until you save them.</p>
      ${s.error ? notice({ kind: 'alert', text: `The stored policy could not be read again. This is version ${fmtInt(doc.version)}, as loaded earlier.`, action: html`<button type="button" class="button" @click=${load}>Try again</button>` }) : nothing}
      ${s.missing.length ? notice({ kind: 'alert', text: `Not loaded: ${s.missing.join(', ')}. Names, tools or run counts may be missing below.`, action: html`<button type="button" class="button" @click=${load}>Try again</button>` }) : nothing}
      ${s.skipped ? html`<div class="skipped" role="alert">
        ${icon('alert', { size: 20 })}
        <div>
          <h3 class="type-row">Version ${fmtInt(s.skipped.version)} is loaded with your changes on top, except these, which it changed differently</h3>
          <ul class="change-list small">${s.skipped.ops.map(op => html`<li>${opView(op)}</li>`)}</ul>
        </div>
        <button type="button" class="button" @click=${t.on.hideSkipped}>Hide this list</button>
      </div>` : nothing}
      ${hidden ? html`<label class="check show-all"><input type="checkbox" .checked=${live(ed.showAll)} @change=${(e: Event) => t.on.showAll(checkedOf(e))}><span>Show the ${plural(hidden, 'integration')} not offered here</span></label>` : nothing}

      <section class="policy-section" aria-labelledby="policy-people-title">
        ${sectionHead('People and groups', plural(subjects.length, 'audience'), { id: 'policy-people-title', end: html`<button type="button" class="button small" @click=${t.on.addAudiences}>${icon('plus', { size: 16, weight: 'bold' })}Add audiences</button>` })}
        <p class="section-text small dim">Tick what each audience may do; anything left blank is denied. Everyone is every full member of the workspace. Guests, bots and people from other workspaces only match an email or Slack user audience.</p>
        ${subjects.length ? peopleGrid(t, subjects, services, shown) : none('No audience yet, so nobody may use the assistant. Add one, such as your email domain, then tick what it may do.')}
      </section>

      <section class="policy-section" aria-labelledby="policy-services-title">
        ${sectionHead('Service principals', plural(services.length, 'service'), { id: 'policy-services-title', end: html`<button type="button" class="button small" @click=${t.on.addService}>${icon('plus', { size: 16, weight: 'bold' })}Add a service</button>` })}
        <p class="section-text small dim">Workflow runs, dashboard renders and project rounds act as a service and reach exactly what is ticked for it. Nobody is asked to confirm a service’s writes.</p>
        ${undeclared(t, services)}
        ${services.length ? servicesGrid(t, services, shown) : none('No service yet. Workflows, dashboards and projects each run as one.')}
      </section>

      <section class="policy-section" aria-labelledby="policy-confirm-title">
        ${sectionHead('Confirm first', `${plural(asked, 'tool')} added`, { id: 'policy-confirm-title' })}
        <p class="section-text small dim">Writes that wait for the asker’s approval in Slack or on the session page, on top of the tools that always ask.</p>
        ${confirmList(t)}
      </section>

      ${derivedList(t)}
      ${lines.length ? saveBar(t, lines) : nothing}`;
  }

  ctx.onLeave(onNames(() => { if (ctx.alive()) draw() }));

  return { load, view };
}
