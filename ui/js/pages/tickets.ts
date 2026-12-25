import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { AtlassianOwnIssue as Ticket } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { fmtInt, plural, errorSentence, safeExternalUrl } from '../format.js';
import { pageHead, outLink, tag } from '../parts/layout.js';
import { table, sortRows, nextSort } from '../parts/table.js';
import type { Column, Sort } from '../parts/table.js';
import { search, select } from '../parts/fields.js';
import { loading, couldNotLoad, noMatch, firstUse, notice } from '../parts/states.js';
import { statusBlock } from '../parts/marks.js';
import { icon } from '../parts/icons.js';
import { ago } from '../parts/people.js';

const POLL_MS = 30000;

type Role = '' | 'assigned' | 'reported';
type Standing = 'working' | 'review' | 'paused' | '';

const ROLES: [Role, string][] = [['', 'All tickets'], ['assigned', 'Assigned to arbetern'], ['reported', 'Reported by arbetern']];
const PRIORITIES = ['blocker', 'critical', 'highest', 'high', 'medium', 'low', 'lowest'];
const STANDINGS: Standing[] = ['working', 'review', 'paused', ''];

interface State {
  list: Ticket[] | null;
  error: ApiError | null;
  query: string;
  role: Role;
  project: string;
  sort: Sort | null;
}

interface Handlers {
  query: (value: string) => void;
  role: (value: string) => void;
  project: (value: string) => void;
  sort: (key: string) => void;
  clear: () => void;
  retry: () => void;
}

const roleOf = (value: string): Role => (value === 'assigned' || value === 'reported' ? value : '');

// Jira writes the offset of a time as +0000, which not every browser reads as a date.
const iso = (time: string | undefined) => String(time || '').replace(/([+-]\d{2})(\d{2})$/, '$1:$2');

// Jira statuses are free text; the words most workflows use decide the shape.
function standingOf(status: string): Standing {
  const word = String(status || '');
  if (/review/i.test(word)) return 'review';
  if (/progress|doing|active/i.test(word)) return 'working';
  if (/block|wait|hold/i.test(word)) return 'paused';
  return '';
}

function priorityRank(priority: string | undefined) {
  const at = PRIORITIES.indexOf(String(priority || '').toLowerCase());
  return at < 0 ? PRIORITIES.length : at;
}

const haystack = (i: Ticket) => [i.key, i.summary, i.status, i.priority, i.issue_type, i.assignee, i.reporter, i.project, i.team, i.sprint, ...(i.labels || [])].join('\n').toLowerCase();

const SORTS: Record<string, (i: Ticket) => string | number> = {
  summary: i => i.summary || '',
  status: i => `${STANDINGS.indexOf(standingOf(i.status))} ${i.status || ''}`,
  priority: i => priorityRank(i.priority),
  updated: i => Date.parse(iso(i.updated)) || 0,
};

function shownRows(s: State, list: Ticket[]) {
  const words = s.query.toLowerCase().split(/\s+/).filter(Boolean);
  const { role } = s;
  const rows = list.filter(i => (!role || i[role]) && (!s.project || i.project === s.project) && (!words.length || words.every(w => haystack(i).includes(w))));
  return sortRows(rows, s.sort, SORTS);
}

const projectsOf = (list: Ticket[]) => [...new Set(list.flatMap(i => (i.project ? [i.project] : [])))].sort((a, b) => a.localeCompare(b));
const isMixed = (list: Ticket[]) => list.some(i => i.assigned) && list.some(i => i.reported);

function statusCell(i: Ticket) {
  const shape = standingOf(i.status);
  const word = i.status || 'No status';
  return shape ? statusBlock(shape, word) : html`<div class="status-block">${icon('clock', { size: 18, cls: 'dim' })}<div><span>${word}</span></div></div>`;
}

function ticketCell(i: Ticket) {
  const labels = i.labels || [];
  return html`${outLink(safeExternalUrl(i.browse), i.summary || i.key)}
    <div class="ticket-more small dim"><span>${[i.key, i.issue_type].filter(Boolean).join(', ')}</span>${labels.map(tag)}</div>`;
}

const COLUMNS: Column<Ticket>[] = [
  { name: 'Ticket', head: true, sort: 'summary', cell: ticketCell },
  { name: 'Status', sort: 'status', width: '18%', cell: statusCell },
  { name: 'Priority', sort: 'priority', width: '10%', cell: i => i.priority || html`<span class="dim">Not set</span>` },
  { name: 'Team', width: '13%', cell: i => html`${i.team || html`<span class="dim">No team</span>`}${i.sprint ? html`<div class="small dim">${i.sprint}</div>` : nothing}` },
  { name: 'Assignee', width: '14%', cell: i => html`${i.assignee || html`<span class="dim">Unassigned</span>`}${i.reporter ? html`<div class="small dim">reported by ${i.reporter}</div>` : nothing}` },
  { name: 'Updated', sort: 'updated', width: '12%', cell: i => html`${ago(iso(i.updated), 'Not recorded')}${i.created ? html`<div class="small dim">created ${ago(iso(i.created))}</div>` : nothing}` },
];

function filtersView(s: State, on: Handlers, list: Ticket[], rows: Ticket[]) {
  const projects = projectsOf(list);
  const all = list.length;
  return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
    ${search({ label: 'Find a ticket', value: s.query, onInput: on.query })}
    ${isMixed(list) ? select({ label: 'Assigned or reported', value: s.role, options: ROLES, onChange: on.role }) : nothing}
    ${projects.length > 1 ? select({ label: 'Project', value: s.project, options: [['', 'All projects'], ...projects], onChange: on.project }) : nothing}
    <p class="count small dim" aria-live="polite">${rows.length === all ? plural(all, 'ticket') : `${fmtInt(rows.length)} of ${plural(all, 'ticket')}`}</p>
  </form>`;
}

function failedView(error: ApiError, on: Handlers) {
  const off = error.status === 503;
  return couldNotLoad({
    title: off ? 'Jira is not connected, so tickets cannot be listed' : 'The tickets could not be read',
    note: off ? 'The rest of the console works. Whoever runs arbetern connects Jira; Connections shows what is set up.' : `${errorSentence(error)} The tickets are untouched in Jira; only this list is missing.`,
    retry: on.retry,
  });
}

function listView(s: State, on: Handlers) {
  const { list } = s;
  if (!list) return s.error ? failedView(s.error, on) : loading('tickets', 6);
  if (!list.length) {
    return firstUse({
      title: 'No open tickets',
      note: 'No unresolved Jira issue is assigned to arbetern’s account or was reported by it. Assign one to that account in Jira, or ask arbetern to open one, and it is listed here.',
    });
  }
  const rows = shownRows(s, list);
  return html`${filtersView(s, on, list, rows)}
    ${rows.length
      ? html`<div class="table-scroll">${table({ label: 'Tickets', columns: COLUMNS, rows, key: i => i.key, sort: s.sort, onSort: on.sort })}</div>`
      : noMatch(s.query.trim()
        ? { title: 'No ticket matches', note: 'Try another word, or look at all tickets of all projects.', clear: on.clear }
        : { title: 'No open ticket in this selection', note: 'Other projects, or the other side of assigned and reported, may have some.', clear: on.clear, clearLabel: 'Show all tickets' })}`;
}

function pageView(s: State, on: Handlers) {
  return html`<main class="page">
    ${s.error && s.list ? notice({
      kind: 'alert',
      text: `The list could not be refreshed, so it shows what was read before. ${errorSentence(s.error)}`,
      action: html`<button type="button" class="button" @click=${on.retry}>Try again</button>`,
    }) : nothing}
    ${pageHead({ title: 'Tickets', note: 'Unresolved Jira issues that are assigned to arbetern’s own account or were reported by it, the most recently updated first.' })}
    ${listView(s, on)}
  </main>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { list: null, error: null, query: '', role: '', project: '', sort: null };
    const draw = () => ctx.render(pageView(s, on));

    const load = (revalidate = false) => api.swr('/api/tickets', r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) {
        s.list = Array.isArray(r.data) ? r.data : [];
        if (!isMixed(s.list)) s.role = '';
        if (s.project && !projectsOf(s.list).includes(s.project)) s.project = '';
      }
      draw();
    }, { revalidate });

    const on: Handlers = {
      query: value => { s.query = value; draw() },
      role: value => { s.role = roleOf(value); draw() },
      project: value => { s.project = value; draw() },
      sort: key => { s.sort = nextSort(s.sort, key); draw() },
      clear: () => { s.query = ''; s.role = ''; s.project = ''; draw() },
      retry: () => load(true),
    };

    ctx.every(POLL_MS, () => load());
    draw();
    return load();
  },
};
