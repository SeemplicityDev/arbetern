import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { GitOpsAnswer, SkillsSkill, WorkflowsItems, WorkflowsRunOutcome as RunOutcome, WorkflowsTask, WorkflowsTrigger, WorkflowsWorkflow as Workflow } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { checkedOf, valueOf } from '../dom.js';
import { html, nothing, repeat } from '../view.js';
import { mayManage, mayStart } from '../state.js';
import { fmtDateTime, fmtDuration, plural, debounce, hasTime, millisOf } from '../format.js';
import { cronText } from '../lib/schedule.js';
import { itemPath, gitopsApi, syncGitops, newSearch, searchRank, runSearch, runAsText, labelsOf } from '../lib/automation.js';
import type { Search } from '../lib/automation.js';
import { openSheet } from '../lib/sheet.js';
import { act, toast } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { mark, statusBlock } from '../parts/marks.js';
import { pageHead, facts, tag, fold } from '../parts/layout.js';
import { loading, couldNotLoad, noMatch, firstUse, message } from '../parts/states.js';
import { pickTable, nextSort, sortRows } from '../parts/table.js';
import type { Sort } from '../parts/table.js';
import { search as searchBox, select, textField, textArea, selectField, checkField, changedFields, textOf, tickOf } from '../parts/fields.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { gitopsFacts, gitopsProblems, managedNote } from '../parts/gitops.js';
import { person, ago } from '../parts/people.js';
import type { MarkKind } from '../parts/marks.js';

const RUN_NOTE = 'It runs unattended as a session of its service principal and counts toward usage.';
const DELETE_NOTE = 'This stops its schedule and removes its stored data. You cannot undo it.';
const TRIGGERS = [['schedule', 'On a schedule'], ['on_success', 'After another workflow succeeds'], ['on_failure', 'After another workflow fails'], ['manual', 'Only by hand']];
const SIZES = [['light', 'Light: tools only'], ['code', 'Code: a shell and a workspace']];
const STATUSES = [['', 'Any status'], ['working', 'Working'], ['done', 'Done'], ['failed', 'Failed'], ['paused', 'Paused'], ['new', 'Not run yet']];
const POLL_LIST_MS = 30000;
const POLL_RUNNING_MS = 3000;
const POLL_IDLE_MS = 30000;
const RUNS_IN_STRIP = 14;
const RUNS_LISTED = 8;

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
  /** The picked workflow as "label/id", or '' for none. */
  picked: string;
  item: Workflow | null;
  itemError: ApiError | null;
  /** The same workflow under another team, when the address names a team it has left. */
  moved: Workflow | null;
  openRuns: Set<string>;
  allRuns: boolean;
  showBody: boolean;
}

interface Handlers {
  reload: () => void;
  reloadItem: () => void;
  pick: (w: Workflow) => void;
  sort: (key: string) => void;
  search: (value: string) => void;
  label: (value: string) => void;
  status: (value: string) => void;
  clear: () => void;
  toggleRun: (key: string) => void;
  showAllRuns: () => void;
  toggleBody: () => void;
  sync: () => Promise<void>;
  create: () => Promise<void>;
  edit: () => Promise<void>;
  run: () => void;
  toggle: () => Promise<void>;
  remove: () => void;
}

const keyOf = (w: Workflow) => `${w.label}/${w.id}`;
const triggerOf = (w: Workflow) => (w.trigger && w.trigger.type) || (w.cron ? 'schedule' : 'manual');
const isEvent = (type: string) => type === 'on_success' || type === 'on_failure';

function standing(w: Workflow): { is: string; mark: MarkKind | ''; word: string; more?: string } {
  if (w.running) return { is: 'working', mark: 'working', word: 'Working' };
  if (!w.enabled) {
    return w.disabled_reason
      ? { is: 'paused', mark: 'stopped', word: 'Paused itself', more: w.consecutive_failures ? `Failed ${plural(w.consecutive_failures, 'time')} in a row` : '' }
      : { is: 'paused', mark: 'paused', word: 'Paused' };
  }
  if (w.last_error) return { is: 'failed', mark: 'failed', word: 'Failed' };
  if (hasTime(w.last_run)) return { is: 'done', mark: 'done', word: 'Done' };
  return { is: 'new', mark: '', word: 'Not run yet' };
}

function startsText(w: Workflow) {
  const type = triggerOf(w);
  const ref = (w.trigger && w.trigger.ref) || 'another workflow';
  if (type === 'schedule') return w.cron ? cronText(w.cron) : 'No schedule';
  if (type === 'on_success') return `After ${ref} succeeds`;
  if (type === 'on_failure') return `After ${ref} fails`;
  return 'By hand';
}

function pattern(w: Workflow) {
  if (Array.isArray(w.tasks) && w.tasks.length) return 'Subflows';
  if (isEvent(triggerOf(w))) return 'Event-triggered';
  return triggerOf(w) === 'manual' ? 'Manual' : 'Monoflow';
}

const lastRunCell = (w: Workflow) => {
  const st = standing(w);
  const when = hasTime(w.last_run) && st.is !== 'working' ? ago(w.last_run) : '';
  const status = st.mark ? statusBlock(st.mark, st.word, st.more || when)
    : html`<div class="status-block">${icon('clock', { size: 18, cls: 'dim' })}<div><span>${st.word}</span></div></div>`;
  return html`${status}${runStrip(w)}`;
};

const inputsText = (values: Record<string, string>) => Object.entries(values || {}).map(([k, v]) => `${k} ${v}`).join(', ');

function itemsText(items: WorkflowsItems) {
  const when = [items.once ? 'each item once' : '', items.within ? `created within ${items.within}` : '', items.match ? `text matching ${items.match}` : ''].filter(Boolean).join(', ');
  return `A run without a value for ${items.input} takes the oldest due item of ${items.source}${when ? ` (${when})` : ''}.`;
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
    { name: w => (w.name || w.id).toLowerCase(), ran: w => millisOf(w.last_run), team: w => `${w.label} ${(w.name || w.id).toLowerCase()}` },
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
    ${rows.length ? pickTable({
      label: 'Workflows',
      rows,
      key: keyOf,
      picked: s.picked,
      onPick: on.pick,
      sort: s.sort,
      onSort: on.sort,
      name: w => w.name || w.id,
      note: w => w.description || w.short_name || '',
      columns: [
        { name: 'Workflow', sort: 'name', width: '40%', cell: () => nothing },
        { name: 'Last run', sort: 'ran', width: '22%', cell: lastRunCell },
        { name: 'Starts (UTC)', width: '22%', cell: w => html`<span title=${triggerOf(w) === 'schedule' && w.cron ? w.cron : nothing}>${startsText(w)}</span>` },
        { name: 'Team', sort: 'team', width: '16%', cell: w => w.label },
      ],
    }) : noMatch({ title: 'No workflow matches', note: 'Try another name, or look in all teams.', clear: on.clear })}`;
}

// The list answers with how the newest runs ended; a single workflow comes with its run history instead.
const outcomesOf = (w: Workflow): RunOutcome[] => w.recent || (w.runs || []).slice(0, RUNS_IN_STRIP).map(r => (r.error ? 'failed' : 'done'));

function runStrip(w: Workflow) {
  const runs = outcomesOf(w).slice().reverse();
  if (!runs.length && !w.running) return nothing;
  const failed = runs.filter(r => r === 'failed').length;
  const said = runs.length ? `Last ${plural(runs.length, 'run')}: ${runs.length - failed} done, ${failed} failed${w.running ? ', one working now' : ''}` : 'Its first run is working now';
  return html`<div class="runs" role="img" aria-label=${said} title=${said}>${runs.map(r => html`<i class=${r === 'failed' ? 'failed' : nothing}></i>`)}${w.running ? html`<i class="working"></i>` : nothing}</div>`;
}

function runRows(w: Workflow, s: State, on: Handlers) {
  const runs = w.runs || [];
  const shown = s.allRuns ? runs : runs.slice(0, RUNS_LISTED);
  if (!runs.length) return html`<p class="pane-text dim">No runs yet.</p>`;
  return html`<ul class="pane-rows">${repeat(shown, r => r.started_at, r => {
    const open = s.openRuns.has(r.started_at);
    const tasks = Array.isArray(r.tasks) ? r.tasks : [];
    return html`<li>
      ${mark(r.error ? 'failed' : 'done')}
      <button type="button" class="run-open" aria-expanded=${open ? 'true' : 'false'} @click=${() => on.toggleRun(r.started_at)}>${fmtDateTime(r.started_at, true)}<span class="visually-hidden">, ${r.error ? 'failed' : 'done'}</span></button>
      <span class="dim num">${fmtDuration(r.duration_ms)}</span>
    </li>
    ${open ? html`<li class="run-more">
      ${r.triggered_by || r.inputs ? html`<p class="small dim">${[r.triggered_by ? `Started by ${r.triggered_by}` : '', r.inputs ? `with ${inputsText(r.inputs)}` : ''].filter(Boolean).join(' ')}</p>` : nothing}
      ${tasks.length ? html`<ol class="run-tasks small">${tasks.map(t => html`<li>${mark(t.error ? 'failed' : 'done', 16)}<span>${t.name}${t.error ? html`<span class="dim">: ${t.error}</span>` : nothing}</span><span class="dim num">${fmtDuration(t.duration_ms)}</span></li>`)}</ol>` : nothing}
      ${r.error ? html`<pre class="output mono run-error" tabindex="0">${r.error}</pre>` : nothing}
      ${r.result ? html`<pre class="output mono" tabindex="0">${r.result}</pre>` : nothing}
      ${!r.error && !r.result && !tasks.length ? html`<p class="small dim">No output was recorded.</p>` : nothing}
    </li>` : nothing}`;
  })}</ul>
  ${runs.length > RUNS_LISTED && !s.allRuns ? html`<p><button type="button" class="link" @click=${on.showAllRuns}>Show all ${runs.length} runs</button></p>` : nothing}`;
}

const taskFlags = (t: WorkflowsTask) => [
  'run' in t ? 'Script' : '',
  !t.run && t.timeout ? `Timeout ${t.timeout}` : '',
  t.when ? `When ${t.when}` : '',
  t.read_only ? 'Read-only' : '',
  t.result_schema ? 'Result checked' : '',
  t.continue_on_error ? 'Continues on error' : '',
].filter(Boolean);

function bodyView(w: Workflow) {
  const tasks = Array.isArray(w.tasks) ? w.tasks : [];
  if (!tasks.length) return html`<pre class="output mono as-written body-text" tabindex="0">${w.prompt || ''}</pre>`;
  return html`<ol class="task-list">${tasks.map((t, i) => html`<li>
    <h4 class="type-row">${i + 1}. ${t.name}</h4>
    ${taskFlags(t).length ? html`<p class="tags">${taskFlags(t).map(tag)}</p>` : nothing}
    <pre class="output mono as-written body-text" tabindex="0">${t.run || t.prompt || ''}</pre>
  </li>`)}</ol>`;
}

function inputsView(w: Workflow) {
  const inputs = Array.isArray(w.inputs) ? w.inputs : [];
  if (!inputs.length && !w.items) return nothing;
  return html`<h3 class="subhead">Inputs</h3>
    ${inputs.length ? html`<dl class="facts names">${inputs.map(i => html`<dt><span class="code">${i.name}</span></dt><dd>${i.description || ''}${i.default ? html` <span class="dim">Default ${i.default}</span>` : nothing}</dd>`)}</dl>` : nothing}
    ${w.items ? html`<p class="pane-text">${itemsText(w.items)}</p>${w.items.query ? html`<pre class="output mono as-written body-text" tabindex="0">${w.items.query}</pre>` : nothing}` : nothing}`;
}

function detailsView(s: State, on: Handlers, confirm: Confirmer) {
  const toList = html`<a class="back-link to-list" href="/ui/workflows">${icon('back', { size: 16 })}All workflows</a>`;
  if (s.itemError) {
    const gone = s.itemError.status === 404;
    return html`${toList}${s.moved
      ? message({ kind: 'info', title: `This workflow is under the team ${s.moved.label} now`, action: html`<a class="button" href=${itemPath('workflow', s.moved.label, s.moved.id)}>Open it there</a>` })
      : couldNotLoad({ title: gone ? 'There is no such workflow' : 'The workflow could not be read', error: gone ? null : s.itemError, note: gone ? 'It may have been deleted, or its address mistyped.' : '', retry: gone ? undefined : on.reloadItem })}`;
  }
  const w = s.item;
  if (!w) return html`${toList}${loading('the workflow', 3)}`;
  const st = standing(w);
  const managed = w.source === 'gitops';
  const manage = mayManage('workflows');
  const type = triggerOf(w);
  const skills = w.skills || [];
  const said = st.is === 'working' ? 'A run is in progress.'
    : st.mark === 'stopped' ? w.disabled_reason
      : st.is === 'paused' ? 'It does not start by itself until it is resumed.'
        : st.is === 'failed' ? w.last_error
          : st.is === 'done' ? html`Last run ${ago(w.last_run)}.` : 'It has not run yet.';
  return html`${toList}
    <h2 class="type-details">${w.name || w.id}</h2>
    ${w.description ? html`<p class="small dim">${w.description}</p>` : nothing}
    <div class="status-block">${st.mark ? mark(st.mark) : icon('clock', { size: 18, cls: 'dim' })}<div><h3>${st.word}</h3><p class="small wrap">${said}</p></div></div>
    ${confirm.isOpen('run') ? confirm.view('run') : html`<div class="actions">
      ${mayStart('workflows', w) ? html`<button type="button" class="button primary" ?disabled=${w.running} @click=${on.run}>Run now</button>` : nothing}
      ${manage ? html`<button type="button" class="button" @click=${act(on.toggle, 'The workflow was not changed.')}>${w.enabled ? 'Pause' : 'Resume'}</button>` : nothing}
      ${manage && !managed ? html`<button type="button" class="button" @click=${on.edit}>Edit</button>` : nothing}
    </div>`}
    ${managed ? managedNote('workflows', s.gitops, w) : nothing}
    ${facts([
      ['Team', w.label],
      ['Runs as', html`${runAsText(w)}${w.run_as ? nothing : html` <span class="dim">(its team)</span>`}`],
      ['Starts (UTC)', html`${startsText(w)}${type === 'schedule' && w.cron && cronText(w.cron) !== w.cron ? html`<div class="dim code">${w.cron}</div>` : nothing}`],
      ['Pattern', pattern(w)],
      ['Model', w.model || 'Chosen for each run'],
      ['Pod size', w.size === 'code' ? 'Code: a shell and a workspace' : 'Light: tools only'],
      ['Pinned skills', skills.length ? html`<span class="tags end">${skills.map(tag)}</span>` : 'None'],
      ['Created by', w.created_by ? person(w.created_by) : null],
      ['Created', hasTime(w.created_at) ? fmtDateTime(w.created_at) : null],
      ['Workflow ID', html`<span class="code">${w.id}</span>`],
    ])}
    <h3 class="subhead">Runs (UTC)</h3>
    ${runStrip(w)}
    ${runRows(w, s, on)}
    ${inputsView(w)}
    <h3 class="subhead">${Array.isArray(w.tasks) && w.tasks.length ? plural(w.tasks.length, 'task') + ', in order' : 'Prompt'}</h3>
    ${fold({ open: s.showBody, text: s.showBody ? 'Hide' : 'Show', onToggle: on.toggleBody })}
    ${s.showBody ? bodyView(w) : nothing}
    ${manage && !managed ? (confirm.isOpen('delete') ? confirm.view('delete') : html`<div class="actions end"><button type="button" class="button danger" @click=${on.remove}>Delete workflow</button></div>`) : nothing}`;
}

function summaryView(s: State, on: Handlers) {
  const list = s.list;
  if (!list) return nothing;
  const count = (is: string) => list.filter(w => standing(w).is === is).length;
  const stopped = list.filter(w => !w.enabled && w.disabled_reason).length;
  return html`<h2 class="type-details">All workflows</h2>
    <p class="small dim">Pick a workflow to see its runs and what it does.</p>
    ${facts([
      ['Working now', count('working')],
      ['Failed on their last run', count('failed')],
      ['Paused', count('paused') - stopped],
      ['Paused themselves', stopped],
      ['Not run yet', count('new')],
    ])}
    ${s.gitops && s.gitops.enabled ? html`<h3 class="subhead">Read from git</h3>${gitopsFacts('workflows', s.gitops, { syncing: s.syncing, onSync: on.sync })}` : nothing}`;
}

/** A task as the form holds it: a script has the key run, a prompt task does not. */
type TaskDraft = Partial<WorkflowsTask>;

interface Fields {
  name: string;
  label: string;
  description: string;
  enabled: boolean;
  trigger: string;
  ref: string;
  run_as: string;
  model: string;
  size: string;
  cron: string;
  prompt: string;
}

interface Body {
  name: string;
  label: string;
  description: string;
  enabled: boolean;
  trigger: WorkflowsTrigger;
  run_as: string;
  model: string;
  size: string;
  skills: string[];
  cron?: string;
  prompt: string;
  tasks: TaskDraft[];
}

interface OfferedSkill {
  id: string;
  name: string;
  description?: string;
  /** Pinned, but no longer among the skills. */
  missing?: boolean;
}

const textKey = (t: TaskDraft) => ('run' in t ? 'run' : 'prompt');

function trimmed(t: TaskDraft) {
  const out: TaskDraft = { ...t, name: (t.name || '').trim() };
  out[textKey(t)] = (t[textKey(t)] || '').trim();
  return out;
}

function openForm(w: Workflow | null, { skills, label, onSaved }: { skills: SkillsSkill[]; label: string; onSaved: (saved: Workflow) => void }) {
  const isNew = !w;
  const e: Partial<Workflow> = w || { label, enabled: true };
  const trigger: WorkflowsTrigger = e.trigger || {};
  const draft: { mode: 'tasks' | 'prompt'; tasks: TaskDraft[]; skills: Set<string> } = {
    mode: Array.isArray(e.tasks) && e.tasks.length ? 'tasks' : 'prompt',
    tasks: Array.isArray(e.tasks) ? e.tasks.map(t => ({ ...t })) : [],
    skills: new Set(e.skills || []),
  };
  const known = new Set(skills.map(k => k.id));
  const offered: OfferedSkill[] = [...skills.filter(k => k.kind === 'builtin' || k.enabled), ...[...draft.skills].filter(id => !known.has(id)).map(id => ({ id, name: id, missing: true }))];

  const read = (values: Fields) => {
    const body: Body = {
      name: values.name, label: values.label, description: values.description, enabled: values.enabled,
      trigger: { type: values.trigger, ref: values.ref }, run_as: values.run_as, model: values.model, size: values.size,
      skills: offered.filter(k => draft.skills.has(k.id)).map(k => k.id),
      prompt: '',
      tasks: [],
    };
    if (values.cron) body.cron = values.cron;
    if (draft.mode === 'tasks') body.tasks = draft.tasks.map(trimmed).filter(t => t.name || t[textKey(t)]);
    else body.prompt = values.prompt;
    return body;
  };
  const before = isNew ? null : read({
    name: e.name || '', label: e.label || '', description: e.description || '', enabled: !!e.enabled, trigger: trigger.type || 'schedule', ref: trigger.ref || '',
    run_as: e.run_as || '', model: e.model || '', size: e.size || 'light', cron: e.cron || '', prompt: e.prompt || '',
  });

  const sheet = openSheet({
    title: isNew ? 'New workflow' : 'Edit workflow',
    note: isNew ? 'It runs unattended when its trigger fires. Creating it starts no run.' : e.name || e.id,
    saveLabel: isNew ? 'Create workflow' : 'Save changes',
    view: () => html`
      ${textField({ name: 'name', label: 'Name', value: e.name || '', maxlength: 120, required: true })}
      ${textField({ name: 'label', label: 'Team', value: e.label || '', maxlength: 63, code: true, hint: isNew
        ? 'The team that owns it, in lowercase letters, digits and hyphens.'
        : 'Lowercase letters, digits and hyphens. A new team moves the workflow to a new address with its run history and schedule. With “Runs as” empty, it then runs as the new team.' })}
      ${textField({ name: 'description', label: 'Description', value: e.description || '' })}
      <div class="form-row form-pair">
        ${selectField({ name: 'trigger', label: 'Starts', value: trigger.type || 'schedule', options: TRIGGERS })}
        ${textField({ name: 'ref', label: 'The other workflow', value: trigger.ref || '', placeholder: 'team/workflow-id', code: true, hint: 'Only for a workflow that starts after another one.' })}
      </div>
      ${textField({ name: 'cron', label: 'Schedule, as cron in UTC', value: e.cron || '', placeholder: '0 5 * * *', code: true, hint: 'Only for a workflow on a schedule. “0 5 * * *” is every day at 05:00, “*/15 * * * *” every 15 minutes, “@every 1h” every hour.' })}
      ${textField({ name: 'run_as', label: 'Runs as', value: e.run_as || '', placeholder: e.label || '', code: true, hint: 'The service principal its runs act as. It must be a service in the access policy. Empty runs it as its team.' })}
      <div class="form-row form-pair">
        ${textField({ name: 'model', label: 'Model', value: e.model || '', maxlength: 100, placeholder: 'Chosen for each run', code: true, hint: 'A model family, which runs on its newest release, or a model ID.' })}
        ${selectField({ name: 'size', label: 'Pod size', value: e.size || 'light', options: SIZES, hint: 'Work in a repository checkout and script tasks need Code.' })}
      </div>
      <fieldset class="form-row checks">
        <legend class="field-label">Pinned skills</legend>
        ${offered.length ? offered.map(k => html`<label class="check" title=${k.missing ? 'This skill no longer exists' : k.description || nothing}><input type="checkbox" .checked=${draft.skills.has(k.id)}
          @change=${(ev: Event) => { if (checkedOf(ev)) draft.skills.add(k.id); else draft.skills.delete(k.id) }}><span>${k.name || k.id}</span></label>`) : html`<p class="small dim">No skills exist yet.</p>`}
        <p class="field-hint small dim">Given to every run on top of what the planner picks.</p>
      </fieldset>
      ${checkField({ name: 'enabled', label: 'Starts by itself', checked: !!e.enabled, hint: 'Off pauses it: it then runs only when started by hand.' })}
      <fieldset class="form-row choices">
        <legend class="field-label">What it does</legend>
        <label class="check"><input type="radio" name="mode" value="prompt" .checked=${draft.mode === 'prompt'} @change=${() => { draft.mode = 'prompt'; sheet.redraw() }}><span>One prompt</span></label>
        <label class="check"><input type="radio" name="mode" value="tasks" .checked=${draft.mode === 'tasks'} @change=${() => { draft.mode = 'tasks'; sheet.redraw() }}><span>Tasks in order, each given what the one before it said</span></label>
      </fieldset>
      ${draft.mode === 'prompt'
        ? textArea({ name: 'prompt', label: 'Prompt', value: e.prompt || '', rows: 12, code: true })
        : html`<div class="form-row task-editor">
          ${draft.tasks.map((t, i) => html`<div class="task-edit">
            <div class="task-edit-head"><span class="type-row">${i + 1}.</span>
              <input class="field" type="text" aria-label="Name of task ${i + 1}" placeholder="Task name" .value=${t.name || ''} @input=${(ev: Event) => { t.name = valueOf(ev) }}>
              ${'run' in t ? tag('Script') : nothing}
              <button type="button" class="button" @click=${() => { draft.tasks.splice(i, 1); sheet.redraw() }}>Remove</button>
            </div>
            <textarea class="field mono" rows="6" aria-label="${textKey(t) === 'run' ? 'Script' : 'Prompt'} of task ${i + 1}" placeholder=${textKey(t) === 'run' ? 'Script' : 'Task prompt'} spellcheck="false"
              .value=${t[textKey(t)] || ''} @input=${(ev: Event) => { t[textKey(t)] = valueOf(ev) }}></textarea>
          </div>`)}
          ${draft.tasks.length ? nothing : html`<p class="small dim">No tasks yet.</p>`}
          <div class="actions">
            <button type="button" class="button" @click=${() => { draft.tasks.push({ name: '', prompt: '' }); sheet.redraw() }}>Add a task</button>
            <button type="button" class="button" @click=${() => { draft.tasks.push({ name: '', run: '' }); sheet.redraw() }}>Add a script</button>
          </div>
        </div>`}`,
    async save(values) {
      const body = read({
        name: textOf(values, 'name'), label: textOf(values, 'label'), description: textOf(values, 'description'), enabled: tickOf(values, 'enabled'),
        trigger: textOf(values, 'trigger'), ref: textOf(values, 'ref'), run_as: textOf(values, 'run_as'), model: textOf(values, 'model'), size: textOf(values, 'size'),
        cron: textOf(values, 'cron'), prompt: textOf(values, 'prompt'),
      });
      if (!body.name) throw new Error('Give the workflow a name.');
      if (!body.label) throw new Error('Name the team that owns it.');
      if (draft.mode === 'tasks') {
        if (!body.tasks.length) throw new Error('Add at least one task, or pick “One prompt”.');
        body.tasks.forEach((t, i) => { if (!t.name || !t[textKey(t)]) throw new Error(`Task ${i + 1} needs both a name and a ${textKey(t) === 'run' ? 'script' : 'prompt'}.`) });
      } else if (!body.prompt.trim()) {
        throw new Error('Write the prompt, or pick “Tasks in order”.');
      }
      const changes = before ? changedFields(before, body) : body;
      if (!changes) return undefined;
      const saved = w ? await api.patch(to('/api/workflows/{label}/{id}', w), changes) : await api.post('/api/workflows', body);
      return () => onSaved(saved);
    },
  });
}

function openRunForm(w: Workflow, onRun: () => void) {
  const inputs = Array.isArray(w.inputs) ? w.inputs : [];
  openSheet({
    title: 'Run this workflow now?',
    note: w.name || w.id,
    saveLabel: 'Run now',
    view: () => html`<p class="small">${RUN_NOTE}${w.items ? ` ${itemsText(w.items)}` : ''}</p>
      ${inputs.map(i => textField({ name: i.name, label: i.name, value: i.default || '', maxlength: 200, code: true, hint: i.description || '' }))}`,
    async save(values) {
      const given: Record<string, string> = {};
      // A value left at its default is not sent, so the workflow's own default stays in charge.
      inputs.forEach(i => {
        const value = textOf(values, i.name);
        if (value && value !== (i.default || '')) given[i.name] = value;
      });
      await api.post(to('/api/workflows/{label}/{id}/run', w), { inputs: given });
      return onRun;
    },
  });
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      list: null, listError: null, gitops: null, syncing: false,
      query: '', search: newSearch(), label: ctx.query.get('label') || '', status: '', sort: null,
      picked: '', item: null, itemError: null, moved: null,
      openRuns: new Set(), allRuns: false, showBody: false,
    };
    let itemTimer = 0;
    const confirm = confirmer(() => draw());

    const draw = () => {
      ctx.show(s.picked ? 'details' : 'list');
      ctx.render(html`<main class="page has-picks">${listView(s, on)}</main>
        <aside class="pane picks" aria-label=${s.picked ? 'The picked workflow' : 'All workflows'}>${s.picked ? detailsView(s, on, confirm) : summaryView(s, on)}</aside>`);
    };

    const loadList = () => api.swr(['/api/workflows', gitopsApi('workflows')], ([list, gitops]) => {
      if (!ctx.alive()) return;
      s.listError = list.error || null;
      if (!list.error) s.list = list.data || [];
      s.gitops = gitops.data || null;
      if (s.label && s.list && !s.list.some(w => w.label === s.label)) s.label = '';
      draw();
    });

    async function loadItem(quiet = false) {
      clearTimeout(itemTimer);
      if (!s.picked) return;
      const { label, id } = ctx.params;
      if (!label || !id) return;
      const asked = s.picked;
      const item = await api.settle(api.get(to('/api/workflows/{label}/{id}', { label, id })));
      if (!ctx.alive() || s.picked !== asked) return;
      if (item.error) {
        if (quiet && s.item) return;
        s.itemError = item.error;
        if (item.error.status === 404) {
          const all = await api.settle(api.get('/api/workflows'));
          if (!ctx.alive() || s.picked !== asked) return;
          const found = (all.data || []).filter(w => w.id === id);
          s.moved = (found.length === 1 && found[0]) || null;
        }
      } else {
        s.item = item.data;
        s.itemError = null;
        ctx.title(item.data.name || item.data.id);
      }
      draw();
      itemTimer = ctx.later(s.item && s.item.running ? POLL_RUNNING_MS : POLL_IDLE_MS, () => loadItem(true));
    }

    function pickFromAddress() {
      const { label, id } = ctx.params;
      const next = label && id ? `${label}/${id}` : '';
      if (next === s.picked) return;
      s.picked = next;
      s.item = null;
      s.itemError = null;
      s.moved = null;
      s.openRuns = new Set();
      s.allRuns = false;
      s.showBody = false;
      confirm.close();
      if (!next) ctx.title('Workflows');
      draw();
      loadItem();
    }

    const refreshSoon = () => ctx.later(1500, () => { loadList(); loadItem(true) });

    // A write answers with the workflow as it is now; when the answer is not one, the workflow is read again.
    function adopt(saved: Workflow) {
      if (!ctx.alive()) return;
      if (saved && saved.id && s.picked === keyOf(saved)) {
        s.item = saved;
        draw();
      } else {
        loadItem(true);
      }
    }

    const semantic = debounce(async (q: string) => {
      await runSearch('workflows', s.search, q);
      if (ctx.alive()) draw();
    }, 300);

    const on: Handlers = {
      reload: () => loadList(),
      reloadItem: () => loadItem(),
      pick: w => ctx.go(keyOf(w) === s.picked ? '/ui/workflows' : itemPath('workflow', w.label, w.id) || '/ui/workflows'),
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
      toggleRun(key) {
        if (!s.openRuns.delete(key)) s.openRuns.add(key);
        draw();
      },
      showAllRuns: () => { s.allRuns = true; draw() },
      toggleBody: () => { s.showBody = !s.showBody; draw() },
      async sync() {
        s.syncing = true;
        draw();
        try {
          await syncGitops('workflows', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) { await loadList(); loadItem(true); draw() }
        }
      },
      async create() {
        const skills = await api.settle(api.get('/api/skills'));
        if (ctx.alive()) openForm(null, { skills: skills.data || [], label: s.label, onSaved: saved => { loadList(); ctx.go(itemPath('workflow', saved.label, saved.id) || '/ui/workflows') } });
      },
      async edit() {
        const w = s.item;
        const skills = await api.settle(api.get('/api/skills'));
        if (!ctx.alive() || !w) return;
        openForm(w, {
          skills: skills.data || [],
          label: w.label,
          onSaved(saved) {
            loadList();
            if (saved.label && saved.label !== w.label) { ctx.go(itemPath('workflow', saved.label, saved.id) || '/ui/workflows'); return }
            adopt(saved);
          },
        });
      },
      run() {
        const w = s.item;
        if (!w) return;
        const started = () => { toast(`${w.name || w.id} started`); refreshSoon() };
        if (Array.isArray(w.inputs) && w.inputs.length) { openRunForm(w, started); return }
        confirm.ask('run', {
          title: 'Run this workflow now?', note: RUN_NOTE, yes: 'Run now', no: 'Not now', danger: false, failed: 'The workflow was not started.',
          run: async () => { await api.post(to('/api/workflows/{label}/{id}/run', w), {}); started() },
        });
      },
      async toggle() {
        const w = s.item;
        if (!w) return;
        adopt(await api.patch(to('/api/workflows/{label}/{id}', w), { enabled: !w.enabled }));
        loadList();
      },
      remove() {
        const w = s.item;
        if (!w) return;
        confirm.ask('delete', {
          title: `Delete ${w.name || w.id}?`, note: DELETE_NOTE, yes: 'Delete workflow', failed: 'The workflow was not deleted.',
          run: async () => {
            await api.del(to('/api/workflows/{label}/{id}', w));
            toast(`${w.name || w.id} was deleted`);
            await loadList();
            ctx.go('/ui/workflows');
          },
        });
      },
    };

    ctx.onRoute(pickFromAddress);
    ctx.every(POLL_LIST_MS, loadList);
    draw();
    pickFromAddress();
    return loadList();
  },
};
