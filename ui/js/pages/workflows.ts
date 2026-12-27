import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { GitOpsAnswer, WorkflowsWorkflow as Workflow } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { mayManage } from '../state.js';
import { plural, debounce, hasTime, millisOf } from '../format.js';
import { itemPath, gitopsApi, syncGitops, newSearch, searchRank, runSearch, labelsOf } from '../lib/automation.js';
import type { Search } from '../lib/automation.js';
import { toast } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { statusBlock } from '../parts/marks.js';
import { pageHead, sectionHead, facts } from '../parts/layout.js';
import { loading, couldNotLoad, noMatch, firstUse } from '../parts/states.js';
import { table, nextSort, sortRows } from '../parts/table.js';
import type { Sort } from '../parts/table.js';
import { search as searchBox, select } from '../parts/fields.js';
import { gitopsFacts, gitopsProblems } from '../parts/gitops.js';
import { ago } from '../parts/people.js';
import { keyOf, nameOf, standing, startsText, triggerOf } from './workflow/model.js';
import { openWorkflowForm } from './workflow/form.js';
import { runStrip } from './workflow/runs.js';

const STATUSES = [['', 'Any status'], ['working', 'Working'], ['done', 'Done'], ['failed', 'Failed'], ['paused', 'Paused'], ['new', 'Not run yet']];
const POLL_MS = 30000;

interface State {
  list: Workflow[] | null;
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
  create: () => Promise<void>;
}

function nameCell(w: Workflow) {
  const url = itemPath('workflow', w.label, w.id);
  const note = w.description || w.short_name;
  return html`<div class="title">${url ? html`<a href=${url}>${nameOf(w)}</a>` : nameOf(w)}</div>
    ${note ? html`<div class="row-note dim">${note}</div>` : nothing}`;
}

function lastRunCell(w: Workflow) {
  const st = standing(w);
  const when = hasTime(w.last_run) && st.is !== 'working' ? ago(w.last_run) : '';
  const status = st.mark ? statusBlock(st.mark, st.word, st.more || when)
    : html`<div class="status-block">${icon('clock', { size: 18, cls: 'dim' })}<div><span>${st.word}</span></div></div>`;
  return html`${status}${runStrip(w)}`;
}

function listView(s: State, on: Handlers) {
  const manage = mayManage('workflows');
  const newButton = manage ? html`<button type="button" class="button primary" @click=${on.create}>${icon('plus', { size: 16, weight: 'bold' })}New workflow</button>` : nothing;
  if (s.listError && !s.list) {
    return html`${pageHead({ title: 'Workflows' })}${couldNotLoad({ title: 'The workflows could not be listed', error: s.listError, note: 'Your workflows still run.', retry: on.reload })}`;
  }
  if (!s.list) return html`${pageHead({ title: 'Workflows' })}${loading('workflows')}`;
  const working = s.list.filter(w => w.running).length;
  const note = s.list.length ? `${plural(s.list.length, 'workflow')}${working ? `, ${working} working now` : ''}. Each runs unattended as a session of its service principal.` : '';
  if (!s.list.length) {
    return html`${pageHead({ title: 'Workflows' })}${firstUse({
      title: 'No workflows yet',
      note: manage ? 'A workflow does the same job on a schedule, or when something happens. Create one here, or add a descriptor to the repository they are read from.' : 'A workflow does the same job on a schedule, or when something happens. A workflow admin can create one.',
      action: newButton,
    })}`;
  }
  const labels = labelsOf(s.list);
  const rows = sortRows(
    searchRank(s.search, s.list.filter(w => (!s.label || w.label === s.label) && (!s.status || standing(w).is === s.status))),
    s.search.q && !s.sort ? null : s.sort || { key: 'team', down: false },
    { name: w => nameOf(w).toLowerCase(), ran: w => millisOf(w.last_run), team: w => `${w.label} ${nameOf(w).toLowerCase()}` },
  );
  const filtered = !!(s.search.q || s.label || s.status);
  return html`${pageHead({ title: 'Workflows', note, actions: newButton })}
    ${gitopsProblems(s.gitops)}
    <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${searchBox({ label: 'Find a workflow, by name or by what it does', placeholder: 'Find a workflow', value: s.query, onInput: on.search })}
      ${labels.length > 1 ? select({ label: 'Team', value: s.label, options: [['', 'All teams'], ...labels.map(l => [l, l || 'No team'])], onChange: on.label }) : nothing}
      ${select({ label: 'Status', value: s.status, options: STATUSES, onChange: on.status })}
      <p class="count small dim" aria-live="polite">${filtered ? `${rows.length} of ${s.list.length}` : plural(rows.length, 'workflow')}${s.search.q && s.search.semantic ? ', closest in meaning first' : ''}</p>
    </form>
    ${rows.length ? table({
      label: 'Workflows',
      rows,
      key: keyOf,
      sort: s.sort,
      onSort: on.sort,
      columns: [
        { name: 'Workflow', sort: 'name', head: true, cell: nameCell },
        { name: 'Last run', sort: 'ran', width: '22%', cell: lastRunCell },
        { name: 'Starts (UTC)', width: '22%', cell: w => html`<span title=${triggerOf(w) === 'schedule' && w.cron ? w.cron : nothing}>${startsText(w)}</span>` },
        { name: 'Team', sort: 'team', width: '16%', cell: w => w.label },
      ],
    }) : noMatch({ title: 'No workflow matches', note: 'Try another name, or look in all teams.', clear: on.clear })}`;
}

function summaryView(s: State, on: Handlers) {
  const list = s.list;
  if (!list) return nothing;
  const count = (is: string) => list.filter(w => standing(w).is === is).length;
  const stopped = list.filter(w => !w.enabled && w.disabled_reason).length;
  return html`${list.length ? html`<section aria-labelledby="all-title">
      ${sectionHead('All workflows', null, { id: 'all-title' })}
      ${facts([
        ['Working now', count('working')],
        ['Failed on their last run', count('failed')],
        ['Paused', count('paused') - stopped],
        ['Paused themselves', stopped],
        ['Not run yet', count('new')],
      ])}
      <p class="small dim">Open a workflow to see its runs and what it does.</p>
    </section>` : nothing}
    ${s.gitops && s.gitops.enabled ? html`<section aria-labelledby="git-title">
      ${sectionHead('Read from git', null, { id: 'git-title' })}
      ${gitopsFacts('workflows', s.gitops, { syncing: s.syncing, onSync: on.sync })}
    </section>` : nothing}`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      list: null, listError: null, gitops: null, syncing: false,
      query: '', search: newSearch(), label: ctx.query.get('label') || '', status: '', sort: null,
    };

    const draw = () => ctx.render(html`<main class="page">${listView(s, on)}</main>
      <aside class="pane" aria-label="All workflows">${summaryView(s, on)}</aside>`);

    const loadList = () => api.swr(['/api/workflows', gitopsApi('workflows')], ([list, gitops]) => {
      if (!ctx.alive()) return;
      s.listError = list.error || null;
      if (!list.error) s.list = list.data || [];
      s.gitops = gitops.data || null;
      if (s.label && s.list && !s.list.some(w => w.label === s.label)) s.label = '';
      draw();
    });

    const semantic = debounce(async (q: string) => {
      await runSearch('workflows', s.search, q);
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
          await syncGitops('workflows', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) { await loadList(); draw() }
        }
      },
      async create() {
        const skills = await api.settle(api.get('/api/skills'));
        if (!ctx.alive()) return;
        openWorkflowForm(null, {
          skills: skills.data || [],
          label: s.label,
          onSaved(saved) {
            toast(`${nameOf(saved)} was created`);
            ctx.go(itemPath('workflow', saved.label, saved.id) || '/ui/workflows');
          },
        });
      },
    };

    ctx.every(POLL_MS, loadList);
    draw();
    return loadList();
  },
};
