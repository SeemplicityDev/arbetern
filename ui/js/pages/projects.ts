import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { GitOpsAnswer, ProjectsProject as Project, ProjectsRepo as Repo, ProjectsSignal as Signal, ProjectsStats as Stats } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { state, mayManage } from '../state.js';
import { fmtInt, plural, sharePct, hasTime, safeId } from '../format.js';
import { gitopsApi, syncGitops, gitopsWarningFor, PROJECT_RUN_AS } from '../lib/automation.js';
import { BEST_FIRST, finder, hasWords } from '../lib/search.js';
import { toast } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { statusBlock } from '../parts/marks.js';
import { pageHead, sectionHead, facts, tag } from '../parts/layout.js';
import { loading, couldNotLoad, noMatch, firstUse, message } from '../parts/states.js';
import { table, nextSort, sortRows } from '../parts/table.js';
import type { Sort } from '../parts/table.js';
import { search as searchBox, select } from '../parts/fields.js';
import { gitopsFacts, gitopsProblems } from '../parts/gitops.js';
import { ago } from '../parts/people.js';
import { standing, repoLabel, signalOf } from './project/model.js';
import { openProjectForm, loadPicks } from './project/form.js';

const POLL_MS = 30000;
const STATUSES = [['', 'Any status'], ['working', 'Working'], ['watching', 'Watching'], ['failed', 'Last run failed'], ['paused', 'Paused'], ['new', 'Not run yet']];
const ABOUT = 'A project keeps fixing what a Datadog query, Dependabot or a Jira query finds in its repositories: it runs a session for each finding and follows the pull request that comes back.';

interface State {
  list: Project[] | null;
  error: ApiError | null;
  gitops: GitOpsAnswer | null;
  syncing: boolean;
  query: string;
  /** The standing the list is narrowed to; '' is any. */
  status: string;
  sort: Sort | null;
}

interface Handlers {
  reload: () => void;
  query: (value: string) => void;
  status: (value: string) => void;
  sort: (key: string) => void;
  clear: () => void;
  sync: () => Promise<void>;
  create: () => Promise<void>;
}

type Figure = Exclude<keyof Stats, 'daily' | 'updated_at' | 'waiting'>;

const stat = (p: Project, key: Figure) => (p.stats && p.stats[key]) || 0;
const decided = (p: Project) => stat(p, 'prs_merged') + stat(p, 'prs_closed');

const repoOf = (p: Project): Partial<Repo> => p.repo || {};
const signalPart = (p: Project): Partial<Signal> => p.signal || {};
const isRanked = (s: State) => hasWords(s.query) && !s.sort;

const find = finder<Project>([
  { text: p => p.name || p.id },
  { text: p => [p.id, repoLabel(repoOf(p))], weight: 0.8 },
  { text: p => p.description, weight: 0.6 },
  { text: p => [signalOf(p).option, signalPart(p).type, p.run_as || PROJECT_RUN_AS, standing(p).word], weight: 0.5 },
  { text: p => signalPart(p).query, weight: 0.3, prose: true },
]);

function shownRows(list: Project[], s: State) {
  const rows = find(list.filter(p => !s.status || standing(p).is === s.status), s.query);
  return sortRows(rows, isRanked(s) ? null : s.sort || { key: 'name', down: false }, {
    name: p => (p.name || p.id).toLowerCase(),
    open: p => stat(p, 'prs_open'),
    merged: p => stat(p, 'prs_merged'),
    rate: p => (decided(p) ? stat(p, 'merge_rate') : -1),
    resolved: p => stat(p, 'resolved'),
  });
}

function nameCell(p: Project, gitops: GitOpsAnswer | null) {
  const id = safeId(p.id);
  const warned = gitopsWarningFor(gitops, 'projects', p.id);
  return html`<div class="name-line"><span class="title">${id ? html`<a href="/ui/project/${id}">${p.name || p.id}</a>` : p.name || p.id}</span>${p.source === 'gitops' ? tag('From git') : nothing}${warned ? html`<span class="tag" title=${warned}>Sync warning</span>` : nothing}</div>
    ${p.description ? html`<div class="small dim">${p.description}</div>` : nothing}
    <div class="small dim wrap">${repoLabel(p.repo)}, runs as ${p.run_as || PROJECT_RUN_AS}</div>`;
}

const waitsText = (n: number) => (n === 1 ? 'A pull request waits for a person' : `${fmtInt(n)} pull requests wait for a person`);

function statusCell(p: Project) {
  const st = standing(p);
  const waits = stat(p, 'prs_waiting');
  return html`${st.mark
    ? statusBlock(st.mark, st.word, st.more || (hasTime(p.last_tick) ? html`Last run ${ago(p.last_tick)}` : ''))
    : html`<div class="status-block">${icon('clock', { size: 18, cls: 'dim' })}<div><span>${st.word}</span></div></div>`}
    ${waits ? html`<div class="row-waits">${statusBlock('waiting', waitsText(waits))}</div>` : nothing}`;
}

const openCell = (p: Project) => html`${fmtInt(stat(p, 'prs_open'))}${stat(p, 'prs_done') ? html`<div class="small dim">${fmtInt(stat(p, 'prs_done'))} ready</div>` : nothing}`;

function listView(s: State, on: Handlers) {
  const manage = mayManage('projects') && state.settings.projects;
  const newButton = manage ? html`<button type="button" class="button primary" @click=${on.create}>${icon('plus', { size: 16, weight: 'bold' })}New project</button>` : nothing;
  if (s.error && !s.list) {
    return html`${pageHead({ title: 'Projects' })}${s.error.status === 503
      ? message({ kind: 'info', title: 'Projects are not turned on in this deployment', note: 'Whoever runs arbetern turns them on. The rest of the console works without them.' })
      : couldNotLoad({ title: 'The projects could not be listed', error: s.error, note: 'Your projects still run.', retry: on.reload })}`;
  }
  if (!s.list) return html`${pageHead({ title: 'Projects' })}${loading('projects')}`;
  if (!s.list.length) {
    const git = s.gitops && s.gitops.enabled ? ' Create one here, or add a descriptor to the repository they are read from.' : '';
    return html`${pageHead({ title: 'Projects' })}${gitopsProblems(s.gitops)}${firstUse({
      title: 'No projects yet',
      note: manage ? ABOUT + git : `${ABOUT} A project admin can create one.`,
      action: newButton,
    })}`;
  }
  const working = s.list.filter(p => standing(p).is === 'working').length;
  const rows = shownRows(s.list, s);
  const filtered = !!(hasWords(s.query) || s.status);
  return html`${pageHead({ title: 'Projects', note: `${plural(s.list.length, 'project')}${working ? `, ${working} working now` : ''}. ${ABOUT}`, actions: newButton })}
    ${gitopsProblems(s.gitops)}
    <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${searchBox({ label: 'Find a project, by name, repository or query', placeholder: 'Find a project', value: s.query, onInput: on.query })}
      ${select({ label: 'Status', value: s.status, options: STATUSES, onChange: on.status })}
      <p class="count small dim" aria-live="polite">${filtered ? `${rows.length} of ${s.list.length}` : plural(rows.length, 'project')}${isRanked(s) && rows.length > 1 ? BEST_FIRST : ''}</p>
    </form>
    ${rows.length ? html`<div class="table-scroll">${table({
      label: 'Projects',
      rows,
      key: p => p.id,
      sort: s.sort,
      onSort: on.sort,
      columns: [
        { name: 'Project', sort: 'name', head: true, cell: p => nameCell(p, s.gitops) },
        { name: 'Status', width: '190px', cell: statusCell },
        { name: 'Open', sort: 'open', width: '62px', num: true, cell: openCell },
        { name: 'Merged', sort: 'merged', width: '76px', num: true, cell: p => fmtInt(stat(p, 'prs_merged')) },
        { name: 'Merge rate', sort: 'rate', width: '98px', num: true, cell: p => sharePct(stat(p, 'merge_rate'), decided(p)) },
        { name: 'Resolved', sort: 'resolved', width: '84px', num: true, cell: p => fmtInt(stat(p, 'resolved')) },
      ],
    })}</div>` : noMatch({ title: 'No project matches', note: 'Try another word, or look at every status.', clear: on.clear })}`;
}

function summaryView(s: State, on: Handlers) {
  const list = s.list;
  if (!list) return nothing;
  const total = (key: Figure) => fmtInt(list.reduce((n, p) => n + stat(p, key), 0));
  return html`${list.length ? html`<section aria-labelledby="all-title">
      ${sectionHead('All projects', null, { id: 'all-title' })}
      ${facts([
        ['Sessions working now', total('active_sessions')],
        ['Pull requests open', total('prs_open')],
        ['Of those, ready to merge', total('prs_done')],
        ['Of those, waiting for a person', total('prs_waiting')],
        ['Pull requests merged', total('prs_merged')],
        ['Fixes that stayed quiet', total('resolved')],
        ['Findings waiting for a session', total('backlog')],
      ])}
      <p class="small dim">Open a project to see its tasks, its pull requests and its setup.</p>
    </section>` : nothing}
    ${s.gitops && s.gitops.enabled ? html`<section aria-labelledby="git-title">
      ${sectionHead('Read from git', null, { id: 'git-title' })}
      ${gitopsFacts('projects', s.gitops, { syncing: s.syncing, onSync: on.sync })}
    </section>` : nothing}`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { list: null, error: null, gitops: null, syncing: false, query: '', status: '', sort: null };

    const draw = () => ctx.render(html`<main class="page">${listView(s, on)}</main>
      ${s.list && (s.list.length || (s.gitops && s.gitops.enabled)) ? html`<aside class="pane" aria-label="All projects">${summaryView(s, on)}</aside>` : nothing}`);

    const load = () => api.swr(['/api/projects', gitopsApi('projects')], ([list, gitops]) => {
      if (!ctx.alive()) return;
      s.error = list.error || null;
      if (!list.error) s.list = Array.isArray(list.data) ? list.data : [];
      s.gitops = gitops.data || null;
      draw();
    });

    const on: Handlers = {
      reload: () => load(),
      query: value => { s.query = value; draw() },
      status: value => { s.status = value; draw() },
      sort: key => { s.sort = nextSort(s.sort, key); draw() },
      clear() {
        s.query = '';
        s.status = '';
        draw();
      },
      async sync() {
        s.syncing = true;
        draw();
        try {
          await syncGitops('projects', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) { await load(); draw() }
        }
      },
      async create() {
        const picks = await loadPicks();
        if (!ctx.alive()) return;
        openProjectForm(null, {
          ...picks,
          onSaved(saved) {
            toast(`${(saved && saved.name) || 'The project'} was created`);
            if (saved && safeId(saved.id)) ctx.go(`/ui/project/${saved.id}`);
            else load();
          },
        });
      },
    };

    ctx.every(POLL_MS, load);
    draw();
    return load();
  },
};
