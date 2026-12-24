import * as api from '../api.js';
import {
  byId, escapeHtml, emptyHtml, errorHtml, statusPillHtml, timeCellHtml, pausedStatus, metaItemHtml, fmtDateTime, fmtDuration,
  plural, debounce, keepOpen, chipsHtml,
} from '../dom.js';
import { mayManage, mayStart } from '../state.js';
import { openForm, formField, formValue, checkRow, changedFields, uiConfirm, uiError } from '../lib/dialog.js';
import {
  itemPath, itemApi, gitopsApi, loadGitops, gitopsLineHtml, gitopsProblemsHtml, gitopsWarningFor, gitopsBannerHtml, syncGitops,
  labelPillsHtml, groupedRowsHtml, searchRank, runSearch, searchNoteText, confirmDelete, detailHeadHtml, skillPickerHtml,
  pickedSkills, runAsText,
} from '../lib/automation.js';
import { personHtml } from '../lib/people.js';

const RUN_NOTE = 'It runs unattended as a session of its service principal and counts toward usage.';
const DELETE_NOTE = 'This stops its schedule and removes its stored data.';
const TRIGGERS = ['schedule', 'on_success', 'on_failure', 'manual'];
const SIZES = { light: 'light: tools only', code: 'code: a shell and a workspace' };

const view = { ctx: null, list: [], gitops: null, label: '', search: { q: '', order: null, semantic: false }, item: null, editTasks: [], timer: 0 };

const isEvent = type => type === 'on_success' || type === 'on_failure';

function status(w) {
  if (w.running) return ['running', 'running', ''];
  if (!w.enabled) return pausedStatus(w);
  if (w.last_error) return ['failed', 'failed', w.last_error];
  if (w.last_run) return ['ok', 'ok', ''];
  return ['paused', 'not run yet', ''];
}

function scheduleHtml(w) {
  const type = (w.trigger && w.trigger.type) || (w.cron ? 'schedule' : 'manual');
  if (type === 'schedule') return w.cron ? `<span class="tag">${escapeHtml(w.cron)}</span>` : '<span class="muted">manual</span>';
  if (isEvent(type)) return `<span class="muted">${type === 'on_success' ? 'after success of' : 'after failure of'}</span><span class="sub">${escapeHtml((w.trigger && w.trigger.ref) || '')}</span>`;
  return `<span class="muted">${escapeHtml(type)}</span>`;
}

function pattern(w) {
  const type = (w.trigger && w.trigger.type) || 'schedule';
  if (Array.isArray(w.tasks) && w.tasks.length) return 'subflows';
  if (isEvent(type)) return 'event-triggered';
  return type === 'manual' ? 'manual' : 'monoflow';
}

/* List */

function rowHtml(w) {
  const url = itemPath('workflow', w.label, w.id);
  if (!url) return '';
  const managed = w.source === 'gitops';
  const manage = mayManage('workflows');
  const warning = gitopsWarningFor(view.gitops, w.label, w.id);
  const skills = w.skills || [];
  return `<tr>
      <td><a href="${url}">${escapeHtml(w.name || w.id)}</a>${managed ? ' <span class="tag gitops" title="Managed from git; read-only here">gitops</span>' : ''}${warning ? ` <span class="tag warn" title="${escapeHtml(warning)}">sync warning</span>` : ''}
        <span class="sub" title="${escapeHtml(w.description || '')}">${escapeHtml(w.short_name || w.id)}${w.description ? ' · ' + escapeHtml(w.description) : ''}</span></td>
      <td><code class="mono small">${escapeHtml(runAsText(w))}</code>${skills.length ? `<span class="sub">${plural(skills.length, 'pinned skill')}</span>` : ''}</td>
      <td>${scheduleHtml(w)}</td>
      <td>${statusPillHtml(status(w))}</td>
      ${timeCellHtml(w.last_run)}
      <td><div class="actions">
        <a class="btn-mini" href="${url}">Open</a>
        ${mayStart('workflows', w) ? `<button class="btn-mini" type="button" data-action="wf-run" data-label="${escapeHtml(w.label)}" data-id="${escapeHtml(w.id)}"${w.running ? ' disabled' : ''} title="${w.enabled ? 'Run now, outside the schedule' : 'Paused: it runs only when started by hand'}">Run</button>` : ''}
        ${manage && !managed ? `<button class="btn-mini danger" type="button" data-action="wf-delete" data-label="${escapeHtml(w.label)}" data-id="${escapeHtml(w.id)}">Delete</button>` : ''}
      </div></td>
    </tr>`;
}

function paintList() {
  const el = byId('wf-list');
  if (!el) return;
  byId('wf-gitops').innerHTML = gitopsLineHtml('workflows', view.gitops);
  byId('wf-warnings').innerHTML = gitopsProblemsHtml(view.gitops);
  if (view.label && !view.list.some(w => w.label === view.label)) view.label = '';
  byId('wf-filter').innerHTML = labelPillsHtml(view.list, view.label);
  const rows = searchRank(view.search, view.list.filter(w => !view.label || w.label === view.label)
    .sort((a, b) => (a.label || '').localeCompare(b.label || '') || (a.name || '').localeCompare(b.name || '')));
  const note = byId('wf-search-note');
  note.hidden = !view.search.q;
  note.textContent = searchNoteText(view.search, rows.length);
  if (!rows.length) {
    const none = mayManage('workflows') ? 'No workflows yet. Create one here, or add a descriptor to the GitOps repository.' : 'No workflows yet.';
    el.innerHTML = emptyHtml(view.search.q ? 'No workflow matches this search.' : view.list.length ? 'No workflows under this label.' : none, true);
    return;
  }
  const head = '<table class="data-table"><thead><tr><th>Workflow</th><th>Runs as</th><th>Schedule</th><th>Status</th><th>Last run</th><th></th></tr></thead><tbody>';
  el.innerHTML = head + (view.search.q ? rows.map(rowHtml).join('') : groupedRowsHtml(rows, 6, rowHtml)) + '</tbody></table>';
}

function loadList(ctx) {
  return api.swr(['/api/workflows', gitopsApi('workflows')], ([list, gitops]) => {
    if (!ctx.alive()) return;
    if (list.error) { byId('wf-list').innerHTML = errorHtml(list.error, 'The workflows could not be listed.'); return; }
    view.list = list.data || [];
    view.gitops = gitops.data || null;
    paintList();
  });
}

function renderList(ctx) {
  view.label = ctx.query.get('label') || '';
  view.search = { q: '', order: null, semantic: false };
  ctx.root.innerHTML = `<div class="page-head">
      <div>
        <h1 class="page-title">Workflows</h1>
        <p class="page-desc">Scheduled and event-driven runs, grouped by label. Each runs unattended as a session of its service principal. Open one for its run history and editor.</p>
      </div>
      <div class="page-actions">
        <div class="pills" id="wf-filter"></div>
        <input class="search-input" id="wf-search" type="search" placeholder="Search workflows by meaning…" autocomplete="off" aria-label="Search workflows" data-input="wf-search">
        ${mayManage('workflows') ? '<button class="btn-mini primary" type="button" data-action="wf-new">New workflow</button>' : ''}
      </div>
    </div>
    <div class="gitops-line" id="wf-gitops"></div>
    <div id="wf-warnings"></div>
    <p class="search-note" id="wf-search-note" hidden></p>
    <div class="list-panel list-scroll" id="wf-list"><div class="empty tall">Loading workflows…</div></div>`;
  ctx.every(30000, () => loadList(ctx));
  return loadList(ctx);
}

const search = debounce(async (q, ctx) => {
  await runSearch('workflows', view.search, q);
  if (ctx.alive()) paintList();
}, 300);

/* Detail */

function taskFlagsHtml(t) {
  return [
    'run' in t ? `<span class="tag" title="The session runs this script itself, with no model; its exit status decides the task. Timeout: ${escapeHtml(t.timeout || '30m')}.">script</span>` : '',
    !t.run && t.timeout ? `<span class="tag" title="It is stopped, and fails, when it runs longer than this.">timeout ${escapeHtml(t.timeout)}</span>` : '',
    t.when ? `<span class="tag" title="It runs only in a run given true for the input ${escapeHtml(t.when)}.">when ${escapeHtml(t.when)}</span>` : '',
    t.read_only ? '<span class="tag" title="Tools that change anything are refused while it runs.">read-only</span>' : '',
    t.result_schema ? '<span class="tag" title="It ends by submitting a result that must pass its JSON Schema.">result checked</span>' : '',
    t.continue_on_error ? '<span class="tag" title="When it fails, the next task still runs and is told why.">continues on error</span>' : '',
  ].join('');
}

function taskRowHtml(t, i, isLast) {
  return `<div class="task-row">
      <div class="task-index"><div class="num">${i + 1}</div>${isLast ? '' : '<div class="bar"></div>'}</div>
      <div class="task-body"><div class="task-name">${escapeHtml(t.name)} ${taskFlagsHtml(t)}</div>${t.run ? `<pre class="prompt">${escapeHtml(t.run)}</pre>` : `<div class="task-prompt">${escapeHtml(t.prompt)}</div>`}</div>
    </div>`;
}

function inputsText(values) {
  return Object.entries(values || {}).map(([k, v]) => `${k} ${v}`).join(' · ');
}

function itemsText(items) {
  const when = [items.once ? 'each item once' : '', items.within ? `created within ${items.within}` : '', items.match ? `text matching ${items.match}` : ''].filter(Boolean).join(', ');
  return `A run without a value for ${items.input} takes the oldest due item of ${items.source}${when ? ` (${when})` : ''}.`;
}

function inputsPanelHtml(w) {
  const inputs = Array.isArray(w.inputs) ? w.inputs : [];
  if (!inputs.length && !w.items) return '';
  const rows = inputs.map(i => `<tr><td><code>${escapeHtml(i.name)}</code></td><td>${i.default ? `<code>${escapeHtml(i.default)}</code>` : '—'}</td><td>${escapeHtml(i.description || '')}</td></tr>`).join('');
  const items = w.items
    ? `<div class="rows-note">${escapeHtml(itemsText(w.items))}</div><pre class="prompt">${escapeHtml(w.items.query || '')}</pre>`
    : '';
  return `<section class="panel"><h2>Inputs <small>${plural(inputs.length, 'input')}</small></h2>
      ${rows ? `<div class="table-wrap"><table class="data-table"><thead><tr><th>Name</th><th>Default</th><th>Meaning</th></tr></thead><tbody>${rows}</tbody></table></div>` : ''}
      ${items}</section>`;
}

function runHtml(r, open) {
  const ok = !r.error;
  const tasks = Array.isArray(r.tasks) && r.tasks.length
    ? r.tasks.map((t, i) => `<div class="run-task-line${t.error ? ' err' : ''}"><span class="dot"></span>${i + 1}. ${escapeHtml(t.name)} — ${t.error ? 'error' : 'ok'} (${fmtDuration(t.duration_ms)})${t.error ? ' · ' + escapeHtml(t.error) : ''}</div>`).join('')
    : '';
  return `<details class="run" data-key="${escapeHtml(r.started_at || '')}"${open ? ' open' : ''}>
      <summary>
        <span class="run-time">${escapeHtml(fmtDateTime(r.started_at))}</span>
        <span class="run-duration">${escapeHtml(fmtDuration(r.duration_ms))}</span>
        ${r.triggered_by ? `<span class="tag">${escapeHtml(r.triggered_by)}</span>` : ''}
        ${r.inputs ? `<span class="tag" title="inputs">${escapeHtml(inputsText(r.inputs))}</span>` : ''}
        <span class="status-pill ${ok ? 'ok' : 'failed'}">${ok ? 'ok' : 'error'}</span>
      </summary>
      <div class="run-body">
        ${tasks}
        ${r.error ? `<div class="run-error">${escapeHtml(r.error)}</div>` : ''}
        ${r.result ? `<div class="run-result">${escapeHtml(r.result)}</div>` : ''}
        ${!r.error && !r.result && !tasks ? '<div class="empty">No output recorded.</div>' : ''}
      </div>
    </details>`;
}

function paintDetail() {
  const w = view.item;
  const root = view.ctx.root;
  const managed = w.source === 'gitops';
  const manage = mayManage('workflows');
  const hasTasks = Array.isArray(w.tasks) && w.tasks.length > 0;
  const trig = w.trigger || {};
  const trigType = trig.type || 'schedule';
  const runs = w.runs || [];
  const skills = w.skills || [];
  view.ctx.title(w.name || w.id);

  const tags = `${statusPillHtml(status(w))}
    <span class="tag">${pattern(w)}</span>
    ${trigType === 'schedule' && w.cron ? `<span class="tag" title="cron, UTC">${escapeHtml(w.cron)} UTC</span>` : ''}
    ${isEvent(trigType) ? `<span class="tag">${trigType.replace('_', ' ')} · ${escapeHtml(trig.ref || '')}</span>` : ''}
    ${w.model ? `<span class="tag" title="model override">${escapeHtml(w.model)}</span>` : ''}
    ${managed ? '<span class="tag gitops" title="Managed from git; read-only here">gitops</span>' : ''}
    <span class="tag" title="workflow id">${escapeHtml(w.id)}</span>`;
  const actions = `
    ${mayStart('workflows', w) ? `<button class="btn-mini primary" type="button" data-action="wfd-run"${w.running ? ' disabled' : ''} title="${w.enabled ? 'Trigger this workflow now, outside its schedule.' : 'Paused: it does not run by itself, and this starts one run.'}">${w.running ? 'Running…' : 'Run now'}</button>` : ''}
    ${manage ? `<button class="btn-mini" type="button" data-action="wfd-toggle" title="${w.enabled ? 'Stop ticking and stop reacting to triggers until resumed.' : 'Start ticking and reacting to triggers again.'}">${w.enabled ? 'Pause' : 'Resume'}</button>` : ''}
    ${manage && !managed ? '<button class="btn-mini" type="button" data-action="wfd-edit">Edit</button><button class="btn-mini danger" type="button" data-action="wfd-delete">Delete</button>' : ''}`;

  let banners = '';
  if (!w.enabled && w.disabled_reason) banners += `<div class="detail-banner danger"><strong>Auto-disabled.</strong> ${escapeHtml(w.disabled_reason)}</div>`;
  if (managed) banners += gitopsBannerHtml('workflows', view.gitops, w);

  const meta = [
    ['Label', w.label || '—'],
    ['Runs as', runAsText(w) + (w.run_as ? '' : ' (its label)')],
    ['Pattern', pattern(w)],
    ['Model', w.model || 'chosen per run'],
    ['Pod size', SIZES[w.size || 'light']],
    ['Cron (UTC)', trigType === 'schedule' ? (w.cron || '—') : '—'],
    ['Trigger', trigType + (trig.ref ? ' · ' + trig.ref : '')],
    ['Enabled', w.enabled ? 'yes' : 'no'],
    ['Created by', '—', w.created_by && personHtml(w.created_by)],
    ['Created', fmtDateTime(w.created_at)],
    ['Last run', w.last_run ? fmtDateTime(w.last_run) : '—'],
  ];
  const body = hasTasks
    ? `<section class="panel"><h2>Tasks <small>${plural(w.tasks.length, 'step')}</small></h2><div class="task-pipeline">${w.tasks.map((t, i) => taskRowHtml(t, i, i === w.tasks.length - 1)).join('')}</div></section>`
    : `<section class="panel"><h2>Prompt</h2><pre class="prompt">${escapeHtml(w.prompt || '')}</pre></section>`;

  keepOpen(root, () => {
    const first = !root.querySelector('details.run');
    root.innerHTML = detailHeadHtml({ parent: 'workflows', parentTitle: 'Workflows', label: w.label, name: w.name || w.id, description: w.description, tags, actions })
      + banners
      + `<div class="meta-grid">${meta.map(([k, v, html]) => metaItemHtml(k, v, html)).join('')}</div>
      <div class="detail-stack">
        <section class="panel"><h2>Pinned skills <small>${skills.length ? plural(skills.length, 'skill') : 'none'}</small></h2>
          ${skills.length ? `<div class="tool-chips">${chipsHtml(skills)}</div><div class="rows-note">Every run is given these on top of what the planner picks.</div>` : '<div class="empty">No skill is pinned: each run gets what the planner picks for it.</div>'}</section>
        ${inputsPanelHtml(w)}
        ${body}
        <section class="panel"><h2>Run history <small>${plural(runs.length, 'run')}</small></h2>${runs.length ? runs.map((r, i) => runHtml(r, i === 0 && first)).join('') : '<div class="empty">No runs yet.</div>'}</section>
      </div>
      <div class="detail-foot">Refreshed ${escapeHtml(new Date().toLocaleTimeString())} · updates every ${w.running ? '3' : '30'} seconds</div>`;
  });
}

async function movedHtml(id) {
  const list = await api.settle(api.get('/api/workflows'));
  const found = (list.data || []).filter(w => w.id === id);
  const url = found.length === 1 ? itemPath('workflow', found[0].label, id) : '';
  return url ? `<div class="empty tall error-note"><strong>This workflow is under the label ${escapeHtml(found[0].label)} now.</strong><span><a href="${url}">Open it there</a></span></div>` : '';
}

async function loadDetail(ctx, quiet) {
  const { label, id } = ctx.params;
  if (!ctx.alive()) return;
  clearTimeout(view.timer);
  const [item, gitops] = await Promise.all([api.settle(api.get(itemApi('workflow', label, id))), loadGitops('workflows')]);
  if (!ctx.alive()) return;
  if (item.error) {
    if (!(quiet && view.item)) {
      const moved = item.error.status === 404 ? await movedHtml(id) : '';
      if (!ctx.alive()) return;
      ctx.root.innerHTML = `<div class="page-head"><div><div class="crumbs"><a href="/ui/workflows">Workflows</a></div><h1 class="page-title">Workflow</h1></div></div>`
        + (moved || errorHtml(item.error, item.error.status === 404 ? 'There is no such workflow.' : 'The workflow could not be read.'));
      return;
    }
  } else {
    view.item = item.data;
    view.gitops = gitops;
    paintDetail();
  }
  view.timer = ctx.later(view.item.running ? 3000 : 30000, () => loadDetail(ctx, true));
}

// The field that holds a task's text: a script has run, also while it is still empty in the form.
const textKey = t => ('run' in t ? 'run' : 'prompt');

function tasksHtml() {
  if (!view.editTasks.length) return '<div class="empty">No tasks yet. Add one below.</div>';
  return view.editTasks.map((t, i) => `<div class="task-edit" data-idx="${i}">
      <div class="task-head"><div class="num">${i + 1}</div><input class="form-input wfd-task-name" placeholder="Task name" value="${escapeHtml(t.name || '')}">${taskFlagsHtml(t)}<button type="button" class="btn-mini danger" data-action="wfd-remove-task" data-idx="${i}">Remove</button></div>
      <textarea class="form-textarea wfd-task-text" placeholder="${textKey(t) === 'run' ? 'Script' : 'Task prompt'}">${escapeHtml(t[textKey(t)] || '')}</textarea>
    </div>`).join('');
}

function syncTasks() {
  document.querySelectorAll('#wfd-tasks .task-edit').forEach(row => {
    const t = view.editTasks[+row.dataset.idx];
    if (!t) return;
    t.name = row.querySelector('.wfd-task-name').value;
    t[textKey(t)] = row.querySelector('.wfd-task-text').value;
  });
}

async function workflowForm(w) {
  const isNew = !w;
  const ctx = view.ctx;
  const skills = await api.settle(api.get('/api/skills'));
  if (!ctx.alive()) return;
  const e = w || { label: view.label, enabled: true };
  const trig = e.trigger || {};
  view.editTasks = Array.isArray(e.tasks) ? e.tasks.map(t => ({ ...t })) : [];
  const mode = view.editTasks.length ? 'tasks' : 'prompt';
  const read = () => {
    const body = {
      name: formValue('wfd-name'),
      label: formValue('wfd-label'),
      description: byId('wfd-desc').value,
      enabled: byId('wfd-enabled').checked,
      trigger: { type: formValue('wfd-trigger'), ref: formValue('wfd-ref') },
      run_as: formValue('wfd-run-as'),
      model: formValue('wfd-model'),
      size: formValue('wfd-size'),
      skills: pickedSkills('wfd-skills'),
    };
    const cron = formValue('wfd-cron');
    if (cron) body.cron = cron;
    const active = document.querySelector('.wfd-mode.active');
    if (active && active.dataset.value === 'tasks') {
      syncTasks();
      body.tasks = view.editTasks.map(t => ({ ...t, name: (t.name || '').trim(), [textKey(t)]: (t[textKey(t)] || '').trim() })).filter(t => t.name || t[textKey(t)]);
      body.prompt = '';
    } else {
      body.prompt = byId('wfd-prompt').value;
      body.tasks = [];
    }
    return body;
  };
  openForm({
    title: isNew ? 'New workflow' : 'Edit workflow',
    subtitle: isNew ? 'Runs unattended when its trigger fires; creating it starts no run' : e.name || e.id,
    saveLabel: isNew ? 'Create workflow' : 'Save changes',
    html: formField('Name', `<input class="form-input" id="wfd-name" maxlength="120" value="${escapeHtml(e.name || '')}">`)
      + formField('Label', `<input class="form-input" id="wfd-label" maxlength="63" value="${escapeHtml(e.label || '')}" autocapitalize="off" spellcheck="false">`, isNew
        ? 'The team that owns it, in lowercase letters, digits and hyphens.'
        : 'Lowercase letters, digits and hyphens. A new label moves the workflow to a new address with its run history and schedule; with Runs as empty, it then runs as the new label.')
      + formField('Description', `<input class="form-input" id="wfd-desc" value="${escapeHtml(e.description || '')}">`)
      + '<div class="form-grid2">'
      + formField('Trigger', `<select class="form-input" id="wfd-trigger">${TRIGGERS.map(t => `<option value="${t}"${(trig.type || 'schedule') === t ? ' selected' : ''}>${t}</option>`).join('')}</select>`)
      + formField('Trigger ref', `<input class="form-input" id="wfd-ref" value="${escapeHtml(trig.ref || '')}" placeholder="label/workflow-id">`, 'For on_success and on_failure: the upstream workflow.')
      + '</div>'
      + formField('Cron (UTC)', `<input class="form-input" id="wfd-cron" value="${escapeHtml(e.cron || '')}" placeholder="0 5 * * *, */15 * * * *, @every 1h">`, 'Scheduled workflows only.')
      + formField('Runs as', `<input class="form-input" id="wfd-run-as" value="${escapeHtml(e.run_as || '')}" placeholder="${escapeHtml(e.label || '')}" autocapitalize="off" spellcheck="false">`, 'The service principal its runs act as; it must exist under <code>services</code> in the access policy. Empty runs it as its label.')
      + '<div class="form-grid2">'
      + formField('Model', `<input class="form-input" id="wfd-model" maxlength="100" value="${escapeHtml(e.model || '')}" placeholder="chosen per run" autocapitalize="off" spellcheck="false">`, 'A model family such as sonnet or opus, which runs on its newest release, or a model id.')
      + formField('Pod size', `<select class="form-input" id="wfd-size">${Object.entries(SIZES).map(([v, text]) => `<option value="${v}"${(e.size || 'light') === v ? ' selected' : ''}>${text}</option>`).join('')}</select>`, 'Work in a repository checkout and script tasks need code.')
      + '</div>'
      + formField('Pinned skills', skillPickerHtml('wfd-skills', skills.data, e.skills || []), 'Given to every run on top of what the planner picks.')
      + checkRow('wfd-enabled', e.enabled, 'Enabled')
      + formField('Body', `<div class="mode-switch"><button type="button" class="wfd-mode${mode === 'prompt' ? ' active' : ''}" data-action="wfd-mode" data-value="prompt">Monoflow prompt</button><button type="button" class="wfd-mode${mode === 'tasks' ? ' active' : ''}" data-action="wfd-mode" data-value="tasks">Subflow tasks</button></div>`)
      + `<div id="wfd-prompt-row"${mode === 'tasks' ? ' hidden' : ''}>${formField('Prompt', `<textarea class="form-textarea" id="wfd-prompt">${escapeHtml(e.prompt || '')}</textarea>`)}</div>`
      + `<div id="wfd-tasks-row"${mode === 'prompt' ? ' hidden' : ''}>${formField('Tasks', `<div class="tasks-editor" id="wfd-tasks">${tasksHtml()}</div><div><button type="button" class="btn-mini" data-action="wfd-add-task" data-value="prompt">Add task</button> <button type="button" class="btn-mini" data-action="wfd-add-task" data-value="run">Add script</button></div>`, 'Tasks run in order; each output is fed into the next prompt.')}</div>`,
    onSave: async () => {
      const body = read();
      if (!body.name) throw new Error('Name is required.');
      if (!body.label) throw new Error('Label is required.');
      if (document.querySelector('.wfd-mode.active').dataset.value === 'tasks') {
        if (!body.tasks.length) throw new Error('At least one task is required in subflow mode.');
        body.tasks.forEach((t, i) => { if (!t.name || !t[textKey(t)]) throw new Error(`Task ${i + 1} needs both a name and a ${textKey(t) === 'run' ? 'script' : 'prompt'}.`); });
      } else if (!body.prompt.trim()) {
        throw new Error('Prompt is required in monoflow mode.');
      }
      const changes = isNew ? body : changedFields(before, body);
      if (!changes) return;
      const saved = isNew ? await api.post('/api/workflows', body) : await api.patch(itemApi('workflow', w.label, w.id), changes);
      if (!ctx.alive()) return;
      if (isNew || saved.label !== w.label) {
        ctx.go(itemPath('workflow', saved.label, saved.id) || '/ui/workflows');
        return;
      }
      view.item = saved;
      paintDetail();
    },
  });
  const before = read();
}

function queued(btn) {
  if (btn) { btn.disabled = true; btn.textContent = 'Queued…'; }
}

// A workflow with inputs asks for their values; one left at its default is not sent.
async function confirmRun(w, btn, after) {
  const inputs = Array.isArray(w.inputs) ? w.inputs : [];
  const url = itemApi('workflow', w.label, w.id) + '/run';
  if (!inputs.length) {
    if (!(await uiConfirm(RUN_NOTE, { title: 'Run this workflow now?', okLabel: 'Run now' }))) return;
    queued(btn);
    try {
      await api.post(url, {});
    } catch (err) {
      await uiError('The workflow did not start', err);
    }
    after();
    return;
  }
  openForm({
    title: 'Run this workflow now?',
    subtitle: w.name || w.id,
    saveLabel: 'Run now',
    html: `<div class="form-hint">${escapeHtml(RUN_NOTE)}${w.items ? ' ' + escapeHtml(itemsText(w.items)) : ''}</div>`
      + inputs.map(i => formField(escapeHtml(i.name), `<input class="form-input" id="wfr-${escapeHtml(i.name)}" maxlength="200" value="${escapeHtml(i.default || '')}" autocapitalize="off" spellcheck="false">`, escapeHtml(i.description || ''))).join(''),
    onSave: async () => {
      const values = {};
      inputs.forEach(i => {
        const v = formValue('wfr-' + i.name);
        if (v && v !== (i.default || '')) values[i.name] = v;
      });
      await api.post(url, { inputs: values });
      queued(btn);
      after();
    },
  });
}

export default {
  render(ctx) {
    view.ctx = ctx;
    view.item = null;
    if (ctx.params.id) return loadDetail(ctx);
    return renderList(ctx);
  },

  actions: {
    'label-filter': el => { view.label = el.dataset.value; paintList(); },
    'wf-search': (el, e, ctx) => search(el.value, ctx),
    'gitops-sync': (el, e, ctx) => syncGitops('workflows', el, ctx.alive, () => (view.item ? loadDetail(ctx, true) : loadList(ctx))),
    'wf-new': () => workflowForm(null),
    async 'wf-run'(el, e, ctx) {
      const w = view.list.find(x => x.label === el.dataset.label && x.id === el.dataset.id);
      if (w) await confirmRun(w, el, () => ctx.later(1500, () => loadList(ctx)));
    },
    async 'wf-delete'(el, e, ctx) {
      if (await confirmDelete('workflow', el.dataset.label, el.dataset.id, DELETE_NOTE)) await loadList(ctx);
    },
    async 'wfd-run'(el, e, ctx) {
      const w = view.item;
      if (w) await confirmRun(w, el, () => ctx.later(1500, () => loadDetail(ctx, true)));
    },
    async 'wfd-toggle'(el, e, ctx) {
      const w = view.item;
      if (!w) return;
      el.disabled = true;
      try {
        view.item = await api.patch(itemApi('workflow', w.label, w.id), { enabled: !w.enabled });
      } catch (err) {
        await uiError('The workflow was not changed', err);
      }
      if (ctx.alive()) paintDetail();
    },
    'wfd-edit': () => view.item && workflowForm(view.item),
    async 'wfd-delete'(el, e, ctx) {
      const w = view.item;
      if (w && await confirmDelete('workflow', w.label, w.id, DELETE_NOTE)) ctx.go('/ui/workflows');
    },
    'wfd-mode': el => {
      const mode = el.dataset.value;
      document.querySelectorAll('.wfd-mode').forEach(b => b.classList.toggle('active', b.dataset.value === mode));
      byId('wfd-prompt-row').hidden = mode !== 'prompt';
      byId('wfd-tasks-row').hidden = mode !== 'tasks';
    },
    'wfd-add-task': el => {
      syncTasks();
      view.editTasks.push({ name: '', [el.dataset.value]: '' });
      byId('wfd-tasks').innerHTML = tasksHtml();
    },
    'wfd-remove-task': el => {
      syncTasks();
      view.editTasks.splice(+el.dataset.idx, 1);
      byId('wfd-tasks').innerHTML = tasksHtml();
    },
  },
};
