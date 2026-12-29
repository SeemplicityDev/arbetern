import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type {
  GitOpsAnswer, McpConnector as Connector, ProjectsNote as Note, ProjectsProject as Project, ProjectsProjectView as ProjectView, ProjectsTaskView as Task, SkillsSkill as Skill,
} from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { mayManage } from '../state.js';
import { fmtDateTime, plural, hasTime, sentence } from '../format.js';
import { loadGitops, syncGitops, PROJECT_RUN_AS } from '../lib/automation.js';
import { pullTitle } from '../lib/pulls.js';
import { openSheet } from '../lib/sheet.js';
import { act, toast } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { mark } from '../parts/marks.js';
import { pageHead, tabs } from '../parts/layout.js';
import { loading, couldNotLoad, message } from '../parts/states.js';
import { textArea, textOf } from '../parts/fields.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { managedNote } from '../parts/gitops.js';
import { ago } from '../parts/people.js';
import { standing, signalOf, runsEvery, isFinished, pullOf, pullsOf } from './project/model.js';
import { openProjectForm, loadPicks } from './project/form.js';
import { workView, pullsView, backlogView, waitingPulls } from './project/work.js';
import { setupView, memoryView, paneView } from './project/about.js';

const POLL_WORKING_MS = 10000;
const POLL_IDLE_MS = 30000;
const AFTER_RUN_MS = 3000;
const DELETE_NOTE = 'This stops the project and removes its tasks, memory and statistics. Sessions still running can no longer report back; pull requests it opened stay on GitHub.';
const TABS: [key: string, name: string][] = [['', 'Work'], ['pulls', 'Pull requests'], ['backlog', 'Backlog'], ['memory', 'Memory'], ['setup', 'Setup']];

interface State {
  id: string;
  /** The part of the project that shows; '' is its work. */
  tab: string;
  item: ProjectView | null;
  error: ApiError | null;
  gitops: GitOpsAnswer | null;
  syncing: boolean;
  /** The rows whose details show, by key. */
  open: Set<string>;
  /** Whether the finished tasks show. */
  finished: boolean;
  /** The lists the setup names skills and connectors from; asked says they were asked for. */
  names: { skills: Skill[] | null; connectors: Connector[] | null; asked: boolean };
}

interface Handlers {
  reload: () => void;
  toggleRow: (key: string) => void;
  toggleFinished: () => void;
  showTask: (t: Task) => void;
  sync: () => Promise<void>;
  run: () => void;
  toggle: () => Promise<void>;
  edit: () => Promise<void>;
  remove: () => void;
  addNote: () => void;
  deleteNote: (n: Note) => void;
}

const tabHref = (id: string, tab: string) => `/ui/project/${id}${tab ? `?tab=${tab}` : ''}`;
const nameOf = (p: Pick<Project, 'name' | 'id'>) => p.name || p.id;

function statusView(p: ProjectView) {
  const st = standing(p);
  const active = (p.stats && p.stats.active_sessions) || 0;
  const every = runsEvery(p.interval).toLowerCase();
  const last = hasTime(p.last_tick) ? html`Its last run was ${ago(p.last_tick)}.` : nothing;
  const said = st.is === 'paused'
    ? (p.disabled_reason ? 'It paused itself after its runs kept failing. It starts no new work and follows no pull request until it is resumed.'
      : 'It starts no new work and follows no pull request until it is resumed. Sessions that are working still finish.')
    : st.is === 'working' ? html`${plural(active, 'session')} ${active === 1 ? 'is' : 'are'} working now. ${last}`
      : st.is === 'failed' ? html`${last} It failed, and the project tries again ${every}.`
        : st.is === 'watching' ? html`Nothing needs a session right now. ${last} It looks again ${every}.`
          : `It has not run yet. It runs ${every}.`;
  return html`<div class="status-block">${st.mark ? mark(st.mark) : icon('clock', { size: 18, cls: 'dim' })}<div><h2 class="type-row">${st.word}</h2><p class="small">${said}</p></div></div>`;
}

function alertsView(p: ProjectView, gitops: GitOpsAnswer | null) {
  const reason = p.enabled ? '' : String(p.disabled_reason || '').replace(/^auto-disabled\s+/i, '');
  return html`
    ${reason ? message({ kind: 'alert', title: 'Why it paused itself', note: `${sentence(reason)} Resume the project once the cause is fixed.` }) : nothing}
    ${p.state_error ? message({ kind: 'alert', title: 'Its tasks, backlog and memory could not be read', note: `${sentence(p.state_error)} The figures and the setup still show.` }) : nothing}
    ${p.last_error && !(p.disabled_reason && p.disabled_reason.includes(p.last_error))
      ? message({ kind: 'alert', title: 'The last run failed', note: `${sentence(p.last_error)}${hasTime(p.last_tick) ? ` It ran on ${fmtDateTime(p.last_tick)}.` : ''}` }) : nothing}
    ${p.source === 'gitops' ? managedNote('projects', gitops, p) : nothing}`;
}

// The one place on this page that waits for a person, so the one place in the signal colour.
function waitsView(p: ProjectView, on: Handlers) {
  const waiting = waitingPulls(p);
  if (!waiting.length) return nothing;
  return html`<section class="band bleed waits" aria-labelledby="waits-title">
    <div class="waits-head">${mark('asks')}<h2 class="type-row" id="waits-title">${waiting.length === 1 ? 'A pull request waits for a person' : `${waiting.length} pull requests wait for a person`}</h2></div>
    <ul>${waiting.map(({ task, change }) => html`<li>
      <div class="pull">${pullTitle(pullOf(change, p))}</div>
      <p class="small wrap">${change.review?.waiting || 'It needs an answer on the pull request.'}</p>
      <div class="actions"><button type="button" class="button small" @click=${() => on.showTask(task)}>Show the task</button></div>
    </li>`)}</ul>
  </section>`;
}

function pageView(s: State, on: Handlers, confirm: Confirmer) {
  const back = { href: '/ui/projects', label: 'All projects' };
  if (s.error) {
    const gone = s.error.status === 404;
    return html`${pageHead({ title: 'Project', back })}${s.error.status === 503
      ? message({ kind: 'info', title: 'Projects are not turned on in this deployment', note: 'Whoever runs arbetern turns them on. The rest of the console works without them.' })
      : couldNotLoad({
      title: gone ? 'There is no such project' : 'The project could not be read', error: gone ? null : s.error,
      note: gone ? 'It may have been deleted, or its address mistyped.' : 'The project itself still runs.', retry: gone ? undefined : on.reload,
    })}`;
  }
  const p = s.item;
  if (!p) return html`${pageHead({ title: 'Project', back })}${loading('the project', 3)}`;
  const tasks = p.tasks || [];
  const actions = mayManage('projects') && !confirm.isOpen('run') ? html`
    <button type="button" class="button primary" ?disabled=${!p.enabled} @click=${on.run}>Run now</button>
    <button type="button" class="button" @click=${act(on.toggle, 'The project was not changed.')}>${p.enabled ? 'Pause' : 'Resume'}</button>
    ${p.source === 'gitops' ? nothing : html`<button type="button" class="button" @click=${on.edit}>Edit</button>`}` : undefined;
  const count: Record<string, number> = { '': tasks.filter(t => !isFinished(t)).length, pulls: tasks.reduce((n, t) => n + pullsOf(t).length, 0), backlog: p.stats?.backlog || 0, memory: (p.memory || []).length };
  const view = s.tab === 'pulls' ? pullsView(p) : s.tab === 'backlog' ? backlogView(p, s, on) : s.tab === 'memory' ? memoryView(p, on, confirm)
    : s.tab === 'setup' ? setupView(p, s.names) : workView(p, s, on);
  return html`${pageHead({ title: nameOf(p), note: p.description, actions, back })}
    ${confirm.view('run')}
    ${statusView(p)}
    ${alertsView(p, s.gitops)}
    ${waitsView(p, on)}
    ${tabs('Parts of this project', TABS.map(([tab, name]) => ({ href: tabHref(p.id, tab), name, count: count[tab] })), tabHref(p.id, s.tab))}
    ${view}`;
}

export default {
  mount(ctx: PageContext) {
    const fresh = (): Omit<State, 'id' | 'tab'> => ({ item: null, error: null, gitops: null, syncing: false, open: new Set(), finished: false, names: { skills: null, connectors: null, asked: false } });
    const tabNow = () => {
      const tab = ctx.query.get('tab') || '';
      return TABS.some(([key]) => key === tab) ? tab : '';
    };
    const s: State = { id: ctx.params.id ?? '', tab: tabNow(), ...fresh() };
    let timer = 0;
    const confirm = confirmer(() => draw());

    const draw = () => ctx.render(html`<main class="page">${pageView(s, on, confirm)}</main>
      ${s.item ? html`<aside class="pane" aria-label="About this project">${paneView(s.item, s, on, confirm)}</aside>` : nothing}`);

    const pollSoon = (ms = s.item && s.item.stats && s.item.stats.active_sessions > 0 ? POLL_WORKING_MS : POLL_IDLE_MS) => {
      clearTimeout(timer);
      timer = ctx.later(ms, () => load(true));
    };

    // Only the setup names its skills and connectors, so their lists are read when it is first shown.
    async function loadNames() {
      const p = s.item;
      if (s.tab !== 'setup' || s.names.asked || !p || !((p.skills || []).length || (p.connectors || []).length)) return;
      const names = s.names;
      names.asked = true;
      const [skills, connectors] = await Promise.all([api.settle(api.get('/api/skills')), api.settle(api.get('/api/mcp'))]);
      if (!ctx.alive() || s.names !== names) return;
      names.skills = skills.error ? null : skills.data || [];
      names.connectors = connectors.error ? null : connectors.data || [];
      draw();
    }

    async function load(quiet = false) {
      clearTimeout(timer);
      const asked = s.id;
      const item = await api.settle(api.get(to('/api/projects/{id}', { id: asked })));
      if (!ctx.alive() || s.id !== asked) return;
      if (item.error) {
        if (quiet && s.item) { pollSoon(); return }
        s.error = item.error;
        s.item = null;
        draw();
        return;
      }
      const gitops = item.data.source === 'gitops' ? await loadGitops('projects') : null;
      if (!ctx.alive() || s.id !== asked) return;
      // A repaint drops the text a reader has selected, so a poll that brings nothing new paints nothing.
      if (!(quiet && item.data === s.item && gitops === s.gitops)) {
        s.item = item.data;
        s.gitops = gitops;
        s.error = null;
        ctx.title(nameOf(item.data));
        draw();
        loadNames();
      }
      pollSoon();
    }

    // A write answers with the project and its figures, without its tasks, backlog and notes: those stay as they were read.
    function adopt(saved: Project) {
      const old = s.item;
      if (!ctx.alive()) return;
      if (!saved || saved.id !== s.id || !old) { load(true); return }
      const stats = saved.stats ? { ...saved.stats, daily: saved.stats.daily || old.stats?.daily } : old.stats;
      s.item = { ...saved, stats, tasks: old.tasks, backlog: old.backlog, memory: old.memory, state_error: old.state_error };
      ctx.title(nameOf(saved));
      draw();
    }

    const on: Handlers = {
      reload: () => load(),
      toggleRow(key) {
        if (!s.open.delete(key)) s.open.add(key);
        draw();
      },
      toggleFinished: () => { s.finished = !s.finished; draw() },
      showTask(t) {
        s.open.add(`t:${t.id}`);
        if (isFinished(t)) s.finished = true;
        if (s.tab) ctx.go(tabHref(s.id, '')); else draw();
        requestAnimationFrame(() => {
          const row = document.getElementById(`task-${t.id}`);
          if (!row) return;
          row.focus({ preventScroll: true });
          row.scrollIntoView({ block: 'center' });
        });
      },
      async sync() {
        s.syncing = true;
        draw();
        try {
          await syncGitops('projects', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) { await load(true); draw() }
        }
      },
      run() {
        const p = s.item;
        if (!p) return;
        confirm.ask('run', {
          title: 'Run this project now?',
          note: `It ${signalOf(p).reads}, syncs the project’s pull requests and starts sessions if the limits allow. Each session runs in its own pod as ${p.run_as || PROJECT_RUN_AS}, and its model usage is metered on the Usage page.`,
          yes: 'Run now', no: 'Not now', danger: false, failed: 'The run did not start.',
          run: async () => {
            await api.post(to('/api/projects/{id}/run', { id: p.id }));
            toast(`A run of ${nameOf(p)} was started`);
            pollSoon(AFTER_RUN_MS);
          },
        });
      },
      async toggle() {
        const p = s.item;
        if (!p) return;
        const saved = await api.patch(to('/api/projects/{id}', { id: p.id }), { enabled: !p.enabled });
        toast(`${nameOf(p)} was ${p.enabled ? 'paused' : 'resumed'}`);
        adopt(saved);
      },
      async edit() {
        const p = s.item;
        if (!p) return;
        const picks = await loadPicks();
        if (!ctx.alive() || s.id !== p.id) return;
        openProjectForm(p, { ...picks, onSaved: saved => { toast(`${nameOf(saved && saved.id ? saved : p)} was saved`); adopt(saved) } });
      },
      remove() {
        const p = s.item;
        if (!p) return;
        confirm.ask('delete', {
          title: `Delete ${nameOf(p)}?`, note: DELETE_NOTE, yes: 'Delete project', failed: 'The project was not deleted.',
          run: async () => {
            await api.del(to('/api/projects/{id}', { id: p.id }));
            toast(`${nameOf(p)} was deleted`);
            ctx.go('/ui/projects');
          },
        });
      },
      addNote() {
        const p = s.item;
        if (!p) return;
        openSheet({
          title: 'Add a note', note: nameOf(p), saveLabel: 'Add note',
          view: () => textArea({
            name: 'text', label: 'Note', rows: 5, maxlength: 500, required: true, placeholder: 'The HTTP client already retries timeouts; do not wrap it in another retry loop.',
            hint: 'Up to 500 characters. Admin notes go into every work order, ahead of what sessions have learned.',
          }),
          async save(values) {
            if (!values.text) throw new Error('Write the note first.');
            const saved = await api.post(to('/api/projects/{id}/memory', { id: p.id }), { text: textOf(values, 'text') });
            return () => {
              if (!ctx.alive() || s.id !== p.id) return;
              toast('The note was added');
              if (saved && saved.id && s.item) { s.item = { ...s.item, memory: [...(s.item.memory || []), saved] }; draw() } else load(true);
            };
          },
        });
      },
      deleteNote(n) {
        const p = s.item;
        if (!p) return;
        confirm.ask(`note:${n.id}`, {
          title: 'Delete this note?', note: 'Work orders stop including it.', yes: 'Delete note', failed: 'The note was not deleted.',
          run: async () => {
            await api.del(to('/api/projects/{id}/memory/{note}', { id: p.id, note: n.id }));
            toast('The note was deleted');
            if (ctx.alive() && s.item && s.id === p.id) s.item = { ...s.item, memory: (s.item.memory || []).filter(x => x.id !== n.id) };
          },
        });
      },
    };

    ctx.onRoute(() => {
      if (ctx.params.id !== s.id) {
        Object.assign(s, { id: ctx.params.id ?? '', tab: tabNow(), ...fresh() });
        confirm.close();
        ctx.title('Project');
        draw();
        load();
        return;
      }
      const tab = tabNow();
      if (tab === s.tab) return;
      s.tab = tab;
      confirm.close();
      draw();
      loadNames();
    });
    draw();
    return load();
  },
};
