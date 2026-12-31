import * as api from '../../api.js';
import { to } from '../../api.js';
import type { ApiError } from '../../api.js';
import type { AccessEntry } from '../../api.gen.js';
import { own } from '../../data.js';
import { valueOf } from '../../dom.js';
import { html, nothing } from '../../view.js';
import { fmtDateTime, fmtClock, fmtDay, fmtInt, fmtDuration, plural, utcDay, sessionPath } from '../../format.js';
import { nameOf, hasName, isPersonId, onNames } from '../../lib/people.js';
import { SERVICE_PREFIX } from '../../lib/policy.js';
import { loading, couldNotLoad, noMatch, none } from '../../parts/states.js';
import { table, nextSort } from '../../parts/table.js';
import type { Sort } from '../../parts/table.js';
import { search as searchBox } from '../../parts/fields.js';
import { status } from '../../parts/marks.js';
import { person } from '../../parts/people.js';
import type { MarkKind } from '../../parts/marks.js';
import type { PageContext } from '../../router.js';

const DAY_RE = /^\d{4}-\d{2}-\d{2}$/;
const MOST = 500;
const SHORT = 80;
const KEY_PREFIX = 'key:';
const KINDS: Record<string, string> = {
  tool: 'Tool call', confirm: 'Asked to confirm', deny: 'Refused', policy: 'Policy saved', key: 'API key changed',
  api: 'API call', device: 'Desktop device', share: 'Session shared', join: 'Session joined', context: 'Context written', subscription: 'Subscription changed', gateway: 'MCP client',
};
// The server writes these details itself and names people in them by id.
const NAMED_KINDS = ['device', 'share', 'join', 'key', 'policy', 'subscription'];
const PERSON_IN_TEXT = /\b(?:user:)?([UW][A-Z0-9]{8,11})\b/g;

const dayPath = (day: string) => '/ui/access?tab=audit' + (day === utcDay() ? '' : '&day=' + day);

function shiftDay(day: string, by: number) {
  const next = new Date(new Date(day + 'T00:00:00Z').getTime() + by * 86400000).toISOString().slice(0, 10);
  return next > utcDay() ? utcDay() : next;
}

const idsIn = (text: unknown) => [...String(text).matchAll(PERSON_IN_TEXT)].map(m => m[1] ?? '').filter(id => /\d/.test(id));
const withNames = (text: unknown) => String(text).replace(PERSON_IN_TEXT, (all, id: string) => (/\d/.test(id) ? nameOf(id) : all));
const namesPeople = (e: AccessEntry) => !!e.detail && NAMED_KINDS.includes(e.kind ?? '');
const detailOf = (e: AccessEntry) => (namesPeople(e) ? withNames(e.detail) : e.detail || '');

function verdictOf(e: AccessEntry): [MarkKind, string] | null {
  if (e.kind === 'confirm') return e.allowed ? ['done', 'Approved'] : ['failed', 'Not approved'];
  if (e.allowed) return ['done', 'Allowed'];
  return ['deny', 'tool', 'gateway'].includes(e.kind ?? '') ? ['failed', 'Denied'] : null;
}

function whoText(e: AccessEntry) {
  const id = e.principal || '';
  if (e.key) return `${e.key} API key`;
  return id.startsWith(SERVICE_PREFIX) ? `${id.slice(SERVICE_PREFIX.length)} service` : nameOf(id);
}

function whoCell(e: AccessEntry) {
  const id = e.principal || '';
  if (e.key) return html`${e.key} <span class="dim">API key</span>`;
  if (!id) return html`<span class="dim">Not recorded</span>`;
  if (id.startsWith(KEY_PREFIX)) return html`<span class="dim">An API key that has no name now</span> <span class="code">${id.slice(KEY_PREFIX.length)}</span>`;
  if (id.startsWith(SERVICE_PREFIX)) return html`<span class="code">${id.slice(SERVICE_PREFIX.length)}</span> <span class="dim">service</span>`;
  if (isPersonId(id) && !hasName(id)) return html`<details class="cell who-id"><summary>${nameOf(id)}</summary><span class="code">${id}</span></details>`;
  return person(id);
}

function whatCell(e: AccessEntry) {
  const kind = own(KINDS, e.kind) || e.kind || '';
  return html`${e.kind === 'tool' && e.tool ? nothing : html`<div>${kind}</div>`}
    ${e.tool ? html`<div class="code wrap">${e.tool}</div>` : nothing}
    ${e.integration ? html`<div class="small dim"><span class="code">${e.integration}</span> ${e.action || ''}</div>` : nothing}`;
}

function detailCell(e: AccessEntry) {
  const parts = [e.reason, detailOf(e), e.args].filter(Boolean).map(String);
  // A person the directory cannot name is "Someone" in the line; what was recorded, with the id, opens under it.
  const unnamed = namesPeople(e) && idsIn(e.detail).some(id => !hasName(id));
  const opened = unnamed ? [e.reason, e.detail, e.args].filter(Boolean).map(String) : parts;
  const dropped = e.dropped ? html`<div class="small dim">${plural(e.dropped, 'entry', 'entries')} before this one could not be recorded</div>` : nothing;
  if (!parts.length) return dropped;
  const first = parts[0] ?? '';
  if (parts.length === 1 && first.length <= SHORT && !unnamed) return html`<span class="wrap">${first}</span>${dropped}`;
  return html`<details class="cell"><summary class=${/^[{[]/.test(first) ? 'wrap data' : 'wrap'}>${first.length > SHORT ? first.slice(0, SHORT) + '…' : first}</summary><pre tabindex="0">${opened.join('\n\n')}</pre></details>${dropped}`;
}

interface State {
  /** The UTC day on screen, as YYYY-MM-DD. */
  day: string;
  entries: AccessEntry[] | null;
  error: ApiError | null;
  query: string;
  sort: Sort;
}

interface Handlers {
  filter: (value: string) => void;
  clear: () => void;
  sort: (key: string) => void;
  /** Moves by so many days. */
  step: (by: number) => void;
  day: (value: string) => void;
  today: () => void;
}

/** The audit log of one UTC day: every tool call, clone, push and refusal, what people read with their own MCP clients, and every change to the policy, a key, a device or a subscription. */
export function auditTab(ctx: PageContext, draw: () => void) {
  const s: State = { day: '', entries: null, error: null, query: '', sort: { key: 'time', down: false } };

  function load() {
    const day = s.day;
    return api.swr(to('/api/access/audit', { day }), r => {
      if (!ctx.alive() || day !== s.day) return;
      s.error = r.error || null;
      if (!r.error) s.entries = r.data.entries || [];
      draw();
    });
  }

  const on: Handlers = {
    filter: value => { s.query = value; draw() },
    clear: () => { s.query = ''; draw() },
    sort: key => { s.sort = nextSort(s.sort, key); draw() },
    step: by => ctx.go(dayPath(shiftDay(s.day, by))),
    day: value => { if (DAY_RE.test(value) && value <= utcDay()) ctx.go(dayPath(value)) },
    today: () => ctx.go(dayPath(utcDay())),
  };

  function rowsOf() {
    const q = s.query.trim().toLowerCase();
    const entries = s.entries || [];
    const found = !q ? entries : entries.filter(e => {
      const verdict = verdictOf(e);
      return [JSON.stringify(e), whoText(e), own(KINDS, e.kind) || '', verdict ? verdict[1] : '', detailOf(e)].join('\n').toLowerCase().includes(q);
    });
    // The server answers newest first.
    return s.sort.down ? found : found.slice().reverse();
  }

  function body() {
    if (s.error && !s.entries) {
      const refused = s.error.status === 403;
      return couldNotLoad({ title: `The audit log of ${fmtDay(s.day)} could not be read`, error: refused ? null : s.error, note: refused ? 'The server refused: the audit log is for access admins.' : 'Other days may still open.', retry: load });
    }
    if (!s.entries) return loading('the audit log', 6);
    if (!s.entries.length) return none(`Nothing was recorded on ${fmtDay(s.day)}.`);
    const rows = rowsOf();
    if (!rows.length) return noMatch({ title: 'No entry matches', note: 'The filter looks at who, what, the verdict and the detail of this day.', clear: on.clear, clearLabel: 'Clear the filter' });
    return html`<div class="table-scroll audit-table">${table({
      label: `Audit log of ${fmtDay(s.day)}`,
      rows,
      sort: s.sort,
      onSort: on.sort,
      columns: [
        { name: 'Time (UTC)', sort: 'time', width: '104px', cell: e => html`<span class="clock" title=${fmtDateTime(e.at)}>${fmtClock(e.at)}</span>` },
        { name: 'Who', width: '150px', cell: whoCell },
        { name: 'What', width: '210px', cell: whatCell },
        { name: 'Verdict', width: '132px', cell: e => { const v = verdictOf(e); return v ? status(v[0], v[1]) : nothing } },
        { name: 'Reason and detail', cell: detailCell },
        { name: 'Took', num: true, width: '76px', cell: e => (e.took_ms ? fmtDuration(e.took_ms) : '') },
        { name: 'Session', width: '70px', cell: e => (sessionPath(e.session) ? html`<a href=${sessionPath(e.session)}>Open<span class="visually-hidden"> the session of this entry</span></a>` : nothing) },
      ],
    })}</div>
    ${s.entries.length >= MOST ? html`<p class="small dim table-note">These are the latest ${fmtInt(MOST)} entries of this day. Earlier ones are not shown.</p>` : nothing}`;
  }

  function view() {
    const today = utcDay();
    const shown = s.entries && s.entries.length ? rowsOf().length : 0;
    const count = !s.entries ? '' : s.query.trim() ? `${fmtInt(shown)} of ${plural(s.entries.length, 'entry', 'entries')}` : plural(s.entries.length, 'entry', 'entries');
    return html`<p class="tab-text">Every tool call, clone and push with every refusal and confirmation, everything people read with their own MCP clients, every change an API key made through the API, every session shared or joined, and every change to the policy, to a key, to a device, to a subscription or to what sessions are told about the organization, by UTC day.</p>
      <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
        ${searchBox({ label: 'Filter the entries of this day', placeholder: 'Filter entries', value: s.query, onInput: on.filter })}
        <button type="button" class="button" @click=${() => on.step(-1)}>Previous day</button>
        <input class="field day-field" type="date" aria-label="Day (UTC)" .value=${s.day} max=${today} @change=${(e: Event) => on.day(valueOf(e))}>
        <button type="button" class="button" ?disabled=${s.day >= today} @click=${() => on.step(1)}>Next day</button>
        ${s.day < today ? html`<button type="button" class="link" @click=${on.today}>Today</button>` : nothing}
        <p class="count small dim" aria-live="polite">${count}</p>
      </form>
      ${body()}`;
  }

  ctx.onLeave(onNames(() => { if (ctx.alive()) draw() }));

  return {
    load,
    view,
    route() {
      const asked = ctx.query.get('day') || '';
      const day = DAY_RE.test(asked) && asked <= utcDay() ? asked : utcDay();
      if (day === s.day) return;
      s.day = day;
      s.entries = null;
      s.error = null;
    },
  };
}
