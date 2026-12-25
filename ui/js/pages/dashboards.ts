import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { DashboardsDashboard as Dashboard, GitOpsAnswer } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { plural, debounce, hasTime, millisOf } from '../format.js';
import { itemPath, gitopsApi, syncGitops, newSearch, searchRank, runSearch, labelsOf, gitopsWarningFor } from '../lib/automation.js';
import type { Search } from '../lib/automation.js';
import { icon } from '../parts/icons.js';
import { statusBlock } from '../parts/marks.js';
import { pageHead, facts, tag } from '../parts/layout.js';
import { loading, couldNotLoad, noMatch, firstUse } from '../parts/states.js';
import { table, nextSort, sortRows } from '../parts/table.js';
import type { Sort } from '../parts/table.js';
import { search as searchBox, select } from '../parts/fields.js';
import { gitopsFacts, gitopsProblems } from '../parts/gitops.js';
import { ago } from '../parts/people.js';
import { keyOf, nameOf, promptInputs, standing, refreshesEvery, sourceTypeName, plainName, viewersText } from './dashboard/model.js';

const POLL_MS = 30000;
const STATUSES = [['', 'Any status'], ['done', 'Refreshed'], ['failed', 'Failed'], ['new', 'Not refreshed yet'], ['template', 'Needs inputs']];

interface State {
  list: Dashboard[] | null;
  listError: ApiError | null;
  gitops: GitOpsAnswer | null;
  syncing: boolean;
  /** What is typed in the search box; search holds what was made of it. */
  query: string;
  search: Search;
  label: string;
  status: string;
  sort: Sort | null;
}

interface Handlers {
  reload: () => void;
  sort: (key: string) => void;
  search: (value: string) => void;
  label: (value: string) => void;
  status: (value: string) => void;
  clear: () => void;
  sync: () => Promise<void>;
}

const rank = (d: Dashboard) => (d.template_id ? 2 : d.kind === 'prompt' ? 1 : 0);
const reportsOf = (list: Dashboard[], d: Dashboard) => list.filter(x => x.template_id === d.id && x.label === d.label).length;
const two = (first: unknown, second: unknown) => html`${first}${second ? html`<div class="dim">${second}</div>` : nothing}`;

function nameCell(d: Dashboard, gitops: GitOpsAnswer | null) {
  const url = itemPath('dashboard', d.label, d.id);
  const warning = gitopsWarningFor(gitops, d.label, d.id);
  const viewers = d.viewers || [];
  const managed = d.source === 'gitops';
  return html`<div class="title">${url ? html`<a href=${url}>${nameOf(d)}</a>` : nameOf(d)}</div>
    ${d.description || d.short_name ? html`<div class="row-note dim">${d.description || d.short_name}</div>` : nothing}
    ${viewers.length ? html`<div class="row-note shown-to">${icon('lock', { size: 16, cls: 'dim' })}<span>Shown only to ${viewersText(viewers)}</span></div>` : nothing}
    ${managed || warning ? html`<div class="tags">${managed ? tag('From git') : nothing}${warning ? html`<span class="tag" title=${warning}>Warning from git</span>` : nothing}</div>` : nothing}`;
}

function showsCell(d: Dashboard, byKey: Map<string, Dashboard>) {
  if (d.template_id) {
    const from = byKey.get(`${d.label}/${d.template_id}`);
    return two('Report from a template', from ? nameOf(from) : d.template_id);
  }
  if (d.kind === 'prompt') {
    const inputs = promptInputs(d.prompt);
    return inputs.length ? two('Template for reports', `${plural(inputs.length, 'input')}: ${inputs.map(plainName).join(', ')}`) : 'Report from a prompt';
  }
  const sources = d.sources || [];
  return two(plural(sources.length, 'source'), [...new Set(sources.map(x => sourceTypeName(x.type)))].join(', '));
}

function refreshCell(d: Dashboard, list: Dashboard[]) {
  const st = standing(d);
  if (st.is === 'template') {
    const made = reportsOf(list, d);
    return html`<div class="status-block">${icon('info', { size: 18, cls: 'dim' })}<div><span>${st.word}</span><div class="dim">${made ? `${plural(made, 'report')} made` : 'No report yet'}</div></div></div>`;
  }
  if (!st.mark) return html`<div class="status-block">${icon('clock', { size: 18, cls: 'dim' })}<div><span>${st.word}</span></div></div>`;
  return statusBlock(st.mark, st.word, hasTime(d.last_sync) ? ago(d.last_sync) : '');
}

function listView(s: State, on: Handlers) {
  const list = s.list;
  if (s.listError && !list) {
    return html`${pageHead({ title: 'Dashboards' })}${couldNotLoad({ title: 'The dashboards could not be listed', error: s.listError, note: 'They still refresh on their own schedule.', retry: on.reload })}`;
  }
  if (!list) return html`${pageHead({ title: 'Dashboards' })}${loading('dashboards')}`;
  if (!list.length) {
    return html`${pageHead({ title: 'Dashboards' })}${gitopsProblems(s.gitops)}${firstUse({
      title: 'No dashboards yet',
      note: 'A dashboard shows data that arbetern reads on a schedule, or a report it writes from a prompt. Ask arbetern for one in a session, or add its descriptor to the repository that dashboards are read from.',
    })}`;
  }
  const failed = list.filter(d => standing(d).is === 'failed').length;
  const note = `${plural(list.length, 'dashboard')}${failed ? `, ${failed} failed on ${failed === 1 ? 'its' : 'their'} last refresh` : ''}. Each shows data read on a schedule, or a report written from a prompt.`;
  const labels = labelsOf(list);
  const byKey = new Map(list.map(d => [keyOf(d), d]));
  const rows = sortRows(
    searchRank(s.search, list.filter(d => (!s.label || d.label === s.label) && (!s.status || standing(d).is === s.status))),
    s.search.q && !s.sort ? null : s.sort || { key: 'team', down: false },
    {
      name: d => nameOf(d).toLowerCase(),
      refreshed: d => millisOf(d.last_sync),
      team: d => `${d.label} ${rank(d)} ${nameOf(d).toLowerCase()}`,
    },
  );
  const filtered = !!(s.search.q || s.label || s.status);
  return html`${pageHead({ title: 'Dashboards', note })}
    ${gitopsProblems(s.gitops)}
    <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${searchBox({ label: 'Find a dashboard, by name or by what it shows', placeholder: 'Find a dashboard', value: s.query, onInput: on.search })}
      ${labels.length > 1 ? select({ label: 'Team', value: s.label, options: [['', 'All teams'], ...labels.map(l => [l, l || 'No team'])], onChange: on.label }) : nothing}
      ${select({ label: 'Status', value: s.status, options: STATUSES, onChange: on.status })}
      <p class="count small dim" aria-live="polite">${filtered ? `${rows.length} of ${list.length}` : plural(rows.length, 'dashboard')}${s.search.q && s.search.semantic ? ', closest in meaning first' : ''}</p>
    </form>
    ${rows.length ? table({
      label: 'Dashboards',
      rows,
      key: keyOf,
      sort: s.sort,
      onSort: on.sort,
      columns: [
        { name: 'Dashboard', sort: 'name', head: true, cell: d => nameCell(d, s.gitops) },
        { name: 'Shows', width: '22%', cell: d => showsCell(d, byKey) },
        { name: 'Last refresh', sort: 'refreshed', width: '18%', cell: d => refreshCell(d, list) },
        { name: 'Refreshes', width: '13%', cell: d => refreshesEvery(d.sync_interval) },
        { name: 'Team', sort: 'team', width: '12%', cell: d => two(d.label, d.run_as && d.run_as !== d.label ? `Runs as ${d.run_as}` : '') },
      ],
    }) : noMatch({ title: 'No dashboard matches', note: 'Try another name, or look in all teams.', clear: on.clear })}`;
}

function summaryView(s: State, on: Handlers) {
  const list = s.list;
  if (!list) return nothing;
  const count = (is: string) => list.filter(d => standing(d).is === is).length;
  return html`${list.length ? html`<h2 class="type-details">All dashboards</h2>
    <p class="small dim">Open a dashboard to see what it shows, or to refresh it now.</p>
    ${facts([
      ['Refreshed', count('done')],
      ['Failed on their last refresh', count('failed')],
      ['Not refreshed yet', count('new')],
      ['Templates for reports', count('template')],
      ['Reports made from a template', list.filter(d => d.template_id).length],
      ['Shown to named viewers only', list.filter(d => (d.viewers || []).length).length],
    ])}` : nothing}
    ${s.gitops && s.gitops.enabled ? html`<h3 class="subhead">Read from git</h3>${gitopsFacts('dashboards', s.gitops, { syncing: s.syncing, onSync: on.sync })}` : nothing}`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      list: null, listError: null, gitops: null, syncing: false,
      query: '', search: newSearch(), label: ctx.query.get('label') || '', status: '', sort: null,
    };

    const draw = () => ctx.render(html`<main class="page">${listView(s, on)}</main>
      <aside class="pane" aria-label="All dashboards">${summaryView(s, on)}</aside>`);

    const loadList = () => api.swr(['/api/dashboards', gitopsApi('dashboards')], ([list, gitops]) => {
      if (!ctx.alive()) return;
      s.listError = list.error || null;
      if (!list.error) s.list = list.data || [];
      s.gitops = gitops.data || null;
      if (s.label && s.list && !s.list.some(d => d.label === s.label)) s.label = '';
      draw();
    });

    const semantic = debounce(async (q: string) => {
      await runSearch('dashboards', s.search, q);
      if (ctx.alive()) draw();
    }, 300);

    const on: Handlers = {
      reload: () => loadList(),
      sort: key => { s.sort = nextSort(s.sort, key); draw() },
      search(value) {
        s.query = value;
        // The text match shows at once; the ranking by meaning replaces it when the server answers.
        s.search = { q: value.trim(), order: null, semantic: false };
        draw();
        semantic(value);
      },
      label: value => { s.label = value; draw() },
      status: value => { s.status = value; draw() },
      clear() {
        s.query = '';
        s.search = newSearch();
        s.label = '';
        s.status = '';
        draw();
      },
      async sync() {
        s.syncing = true;
        draw();
        try {
          await syncGitops('dashboards', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) { await loadList(); draw() }
        }
      },
    };

    ctx.every(POLL_MS, loadList);
    draw();
    return loadList();
  },
};
