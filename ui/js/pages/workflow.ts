import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { GitOpsAnswer, WorkflowsTask as Task, WorkflowsWorkflow as Workflow } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { mayManage, mayStart } from '../state.js';
import { clip, firstLine, fmtDateTime, hasTime, plural, safeId, sentence } from '../format.js';
import { nextRun } from '../lib/schedule.js';
import { itemPath, loadGitops, runAsText, syncGitops } from '../lib/automation.js';
import { act, toast } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { mark } from '../parts/marks.js';
import { pageHead, sectionHead, facts, tag } from '../parts/layout.js';
import { loading, couldNotLoad, message } from '../parts/states.js';
import { table } from '../parts/table.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { gitopsFacts, managedNote } from '../parts/gitops.js';
import { person, ago } from '../parts/people.js';
import { inputsOf, isEvent, isManaged, itemsText, nameOf, pattern, standing, startsText, tasksOf, triggerOf } from './workflow/model.js';
import { RUN_NOTE, openRunForm, openWorkflowForm } from './workflow/form.js';
import { runsView } from './workflow/runs.js';
import type { RunsHandlers, RunsState } from './workflow/runs.js';

const BACK = { href: '/ui/workflows', label: 'All workflows' };
const DELETE_NOTE = 'This stops its schedule and removes its stored data. You cannot undo it.';
const POLL_MS = 30000;
const POLL_RUNNING_MS = 3000;
const AFTER_RUN_MS = 1500;
const ERROR_MOST = 160;

interface State extends RunsState {
  item: Workflow | null;
  error: ApiError | null;
  /** The same workflow under another team, when the address names a team it has left. */
  moved: Workflow | null;
  gitops: GitOpsAnswer | null;
  syncing: boolean;
}

interface Handlers extends RunsHandlers {
  reload: () => void;
  run: () => void;
  toggle: () => Promise<void>;
  edit: () => Promise<void>;
  remove: () => void;
  sync: () => Promise<void>;
}

const written = (text: string | undefined) => html`<pre class="output mono as-written" tabindex="0">${text || ''}</pre>`;

function statusView(w: Workflow) {
  const st = standing(w);
  const last = html`Last run ${ago(w.last_run)}.`;
  // An error of the item source belongs to no run, so nothing below tells it in full.
  const error = w.last_error === w.runs?.[0]?.error ? clip(firstLine(w.last_error), ERROR_MOST) : w.last_error;
  const said = st.is === 'working' ? 'A run is in progress.'
    : st.mark === 'stopped' ? sentence(w.disabled_reason)
      : st.is === 'paused' ? 'It does not start by itself until it is resumed.'
        : st.is === 'failed' ? html`${hasTime(w.last_run) ? last : nothing} ${sentence(error)}`
          : st.is === 'done' ? last : triggerOf(w) === 'manual' ? 'It starts only by hand.' : 'Its first run starts by itself.';
  return html`<div class="status-block">${st.mark ? mark(st.mark) : icon('clock', { size: 18, cls: 'dim' })}<div><h2 class="type-row">${st.word}</h2><p class="small wrap">${said}</p></div></div>`;
}

function inputsView(w: Workflow) {
  const inputs = inputsOf(w);
  if (!inputs.length && !w.items) return nothing;
  return html`<section aria-labelledby="inputs-title">
    ${sectionHead('Inputs', 'What a run is given', { id: 'inputs-title' })}
    ${inputs.length ? table({
      label: 'Inputs', rows: inputs, key: i => i.name,
      columns: [
        { name: 'Name', width: '24%', head: true, cell: i => html`<span class="code wrap">${i.name}</span>` },
        { name: 'What it is', cell: i => i.description },
        { name: 'Default', width: '24%', cell: i => (i.default ? html`<span class="code wrap">${i.default}</span>` : html`<span class="dim">None</span>`) },
      ],
    }) : nothing}
    ${w.items ? html`<p class="small">${itemsText(w.items)}</p>${w.items.query ? written(w.items.query) : nothing}` : nothing}
  </section>`;
}

const taskFlags = (t: Task) => [
  'run' in t ? 'Script' : '',
  !t.run && t.timeout ? `Timeout ${t.timeout}` : '',
  t.when ? `When ${t.when}` : '',
  t.read_only ? 'Read-only' : '',
  t.result_schema ? 'Result checked' : '',
  t.continue_on_error ? 'Continues on error' : '',
  t.subagents ? `Up to ${plural(t.subagents, 'subagent')} at once` : '',
].filter(Boolean);

function taskView(t: Task, i: number) {
  const flags = taskFlags(t);
  return html`<li>
    <h3>${i + 1}. ${t.name}</h3>
    ${flags.length ? html`<p class="tags">${flags.map(tag)}</p>` : nothing}
    ${written(t.run || t.prompt)}
  </li>`;
}

function workView(w: Workflow) {
  const tasks = tasksOf(w);
  return html`<section aria-labelledby="work-title">
    ${sectionHead('What it does', tasks.length ? `${plural(tasks.length, 'task')}, in order` : 'The prompt of every run', { id: 'work-title' })}
    ${tasks.length ? html`<ol class="task-list">${tasks.map(taskView)}</ol>` : written(w.prompt)}
  </section>`;
}

function errorView(s: State, on: Handlers) {
  const head = pageHead({ title: 'Workflow', back: BACK });
  if (s.moved) {
    return html`${head}${message({
      kind: 'info', title: `This workflow is under the team ${s.moved.label} now`,
      action: html`<a class="button" href=${itemPath('workflow', s.moved.label, s.moved.id)}>Open it there</a>`,
    })}`;
  }
  if (s.error?.status === 404) return html`${head}${couldNotLoad({ title: 'There is no such workflow', note: 'It may have been deleted, or its address mistyped.' })}`;
  return html`${head}${couldNotLoad({ title: 'The workflow could not be read', error: s.error, note: 'It still runs as it is set up.', retry: on.reload })}`;
}

function actionsView(w: Workflow, on: Handlers) {
  const manage = mayManage('workflows');
  const start = mayStart('workflows', w);
  if (!manage && !start) return undefined;
  return html`
    ${start ? html`<button type="button" class="button primary" ?disabled=${w.running} @click=${on.run}>Run now</button>` : nothing}
    ${manage ? html`<button type="button" class="button" @click=${act(on.toggle, 'The workflow was not changed.')}>${w.enabled ? 'Pause' : 'Resume'}</button>` : nothing}
    ${manage && !isManaged(w) ? html`<button type="button" class="button" @click=${on.edit}>Edit</button>` : nothing}`;
}

function pageView(s: State, on: Handlers, confirm: Confirmer) {
  if (s.error) return errorView(s, on);
  const w = s.item;
  if (!w) return html`${pageHead({ title: 'Workflow', back: BACK })}${loading('the workflow', 3)}`;
  return html`${pageHead({ title: nameOf(w), note: w.description, actions: confirm.isOpen('run') ? undefined : actionsView(w, on), back: BACK })}
    ${confirm.view('run')}
    ${statusView(w)}
    ${isManaged(w) ? managedNote('workflows', s.gitops, w) : nothing}
    ${runsView(w, s, on)}
    ${inputsView(w)}
    ${workView(w)}`;
}

function startsView(w: Workflow) {
  const type = triggerOf(w);
  const text = startsText(w);
  const [label, id] = (w.trigger?.ref || '').split('/');
  const from = isEvent(type) ? itemPath('workflow', label, id) : '';
  if (from) return html`<a href=${from}>${text}</a>`;
  return html`${text}${type === 'schedule' && w.cron && w.cron !== text ? html`<div class="dim code">${w.cron}</div>` : nothing}`;
}

function paneView(w: Workflow, s: State, on: Handlers, confirm: Confirmer) {
  const managed = isManaged(w);
  const skills = w.skills || [];
  const next = w.enabled && triggerOf(w) === 'schedule' ? nextRun(w.cron, hasTime(w.last_run) ? w.last_run : null) : null;
  return html`<section aria-labelledby="about-title">
      ${sectionHead('About', null, { id: 'about-title' })}
      ${facts([
        ['Team', w.label],
        ['Runs as', html`${runAsText(w)}${w.run_as ? nothing : html` <span class="dim">(its team)</span>`}`],
        ['Starts (UTC)', startsView(w)],
        ['Next run (UTC)', next ? fmtDateTime(next.toISOString(), true) : null],
        ['Pattern', pattern(w)],
        ['Model', w.model || 'Chosen for each run'],
        ['Pod size', w.size === 'code' ? 'Code: a shell and a workspace' : 'Light: tools only'],
        ['Pinned skills', skills.length ? html`<span class="tags end">${skills.map(id => tag(safeId(id) ? html`<a href=${`/ui/skill/${id}`}>${id}</a>` : id))}</span>` : 'None'],
        ['Created by', w.created_by ? person(w.created_by) : null],
        ['Created', hasTime(w.created_at) ? fmtDateTime(w.created_at) : null],
        ['Workflow ID', html`<span class="code wrap">${w.id}</span>`],
      ])}
    </section>
    ${managed && s.gitops?.enabled ? html`<section aria-labelledby="git-title">
      ${sectionHead('Read from git', null, { id: 'git-title' })}
      ${gitopsFacts('workflows', s.gitops, { syncing: s.syncing, onSync: on.sync })}
    </section>` : nothing}
    ${mayManage('workflows') && !managed ? (confirm.isOpen('delete') ? confirm.view('delete') : html`<div class="actions end"><button type="button" class="button danger" @click=${on.remove}>Delete workflow</button></div>`) : nothing}`;
}

export default {
  mount(ctx: PageContext) {
    const { label = '', id = '' } = ctx.params;
    const s: State = { item: null, error: null, moved: null, gitops: null, syncing: false, open: new Set(), allRuns: false };
    let timer = 0;
    // The newest run opens by itself with the page, and so does a run that was started here once it has ended.
    let awaited = true;
    let newest = '';
    const confirm = confirmer(() => draw());

    const draw = () => ctx.render(html`<main class="page">${pageView(s, on, confirm)}</main>
      ${s.error ? nothing : html`<aside class="pane" aria-label="About this workflow">${s.item ? paneView(s.item, s, on, confirm) : nothing}</aside>`}`);

    const pollSoon = (ms = s.item?.running ? POLL_RUNNING_MS : POLL_MS) => {
      clearTimeout(timer);
      timer = ctx.later(ms, () => load(true));
    };

    function show(w: Workflow) {
      const latest = w.runs?.[0]?.started_at || '';
      if (awaited && latest && latest !== newest) {
        s.open.add(latest);
        awaited = false;
      }
      newest = latest;
      s.item = w;
      s.error = null;
      ctx.title(nameOf(w));
      draw();
    }

    async function fail(error: ApiError) {
      s.error = error;
      s.moved = null;
      if (error.status === 404) {
        const all = await api.settle(api.get('/api/workflows'));
        if (!ctx.alive()) return;
        const found = (all.data || []).filter(w => w.id === id);
        s.moved = (found.length === 1 && found[0]) || null;
      }
      draw();
    }

    async function load(quiet = false) {
      clearTimeout(timer);
      const [item, gitops] = await Promise.all([api.settle(api.get(to('/api/workflows/{label}/{id}', { label, id }))), loadGitops('workflows')]);
      if (!ctx.alive()) return;
      if (item.error) {
        // A workflow that is gone must not stay on screen; any other failure of a later read may.
        if (!quiet || !s.item || item.error.status === 404) { await fail(item.error); return }
      } else if (!quiet || item.data !== s.item || gitops !== s.gitops) {
        s.gitops = gitops;
        show(item.data);
      }
      pollSoon();
    }

    // A write answers with the workflow as it is now; when the answer is not one, the workflow is read again.
    function adopt(saved: Workflow) {
      if (!ctx.alive()) return;
      if (saved && saved.id === id && saved.label === label) show(saved); else load(true);
    }

    const on: Handlers = {
      reload: () => { s.error = null; draw(); load() },
      toggleRun(startedAt) {
        if (!s.open.delete(startedAt)) s.open.add(startedAt);
        draw();
      },
      showAllRuns: () => { s.allRuns = true; draw() },
      run() {
        const w = s.item;
        if (!w) return;
        const started = () => {
          toast(`${nameOf(w)} started`);
          awaited = true;
          pollSoon(AFTER_RUN_MS);
        };
        if (inputsOf(w).length) { openRunForm(w, started); return }
        confirm.ask('run', {
          title: 'Run this workflow now?', note: RUN_NOTE, yes: 'Run now', no: 'Not now', danger: false, failed: 'The workflow was not started.',
          run: async () => { await api.post(to('/api/workflows/{label}/{id}/run', w), {}); started() },
        });
      },
      async toggle() {
        const w = s.item;
        if (!w) return;
        const saved = await api.patch(to('/api/workflows/{label}/{id}', w), { enabled: !w.enabled });
        toast(`${nameOf(w)} was ${w.enabled ? 'paused' : 'resumed'}`);
        adopt(saved);
      },
      async edit() {
        const w = s.item;
        const skills = await api.settle(api.get('/api/skills'));
        if (!ctx.alive() || !w) return;
        openWorkflowForm(w, {
          skills: skills.data || [],
          label: w.label,
          onSaved(saved) {
            toast(`${nameOf(saved)} was saved`);
            if (saved.label && saved.label !== label) { ctx.go(itemPath('workflow', saved.label, saved.id) || BACK.href); return }
            adopt(saved);
          },
        });
      },
      remove() {
        const w = s.item;
        if (!w) return;
        confirm.ask('delete', {
          title: `Delete ${nameOf(w)}?`, note: DELETE_NOTE, yes: 'Delete workflow', failed: 'The workflow was not deleted.',
          run: async () => {
            await api.del(to('/api/workflows/{label}/{id}', w));
            toast(`${nameOf(w)} was deleted`);
            ctx.go(BACK.href);
          },
        });
      },
      async sync() {
        s.syncing = true;
        draw();
        try {
          await syncGitops('workflows', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) { draw(); load(true) }
        }
      },
    };

    draw();
    return load();
  },
};
