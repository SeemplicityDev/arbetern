import * as api from '../../api.js';
import { to } from '../../api.js';
import type { SkillsSkill, WorkflowsTask, WorkflowsTrigger, WorkflowsWorkflow as Workflow } from '../../api.gen.js';
import { checkedOf, valueOf } from '../../dom.js';
import { html, nothing } from '../../view.js';
import { openSheet } from '../../lib/sheet.js';
import { tag } from '../../parts/layout.js';
import { textField, textArea, selectField, checkField, changedFields, textOf, tickOf } from '../../parts/fields.js';
import { inputsOf, itemsText, nameOf } from './model.js';

/** What a person is told before they start a run. */
export const RUN_NOTE = 'It runs unattended as a session of its service principal and counts toward usage.';

const TRIGGERS = [['schedule', 'On a schedule'], ['on_success', 'After another workflow succeeds'], ['on_failure', 'After another workflow fails'], ['manual', 'Only by hand']];
const SIZES = [['light', 'Light: tools only'], ['code', 'Code: a shell and a workspace']];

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

/** The form that makes a workflow or changes one. */
export function openWorkflowForm(w: Workflow | null, { skills, label, onSaved }: { skills: SkillsSkill[]; label: string; onSaved: (saved: Workflow) => void }) {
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
        <p class="field-hint small dim">Pinned to every run, which loads the first four its service may use.</p>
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

/** Asks for the values of a run before it starts. */
export function openRunForm(w: Workflow, onRun: () => void) {
  const inputs = inputsOf(w);
  openSheet({
    title: 'Run this workflow now?',
    note: nameOf(w),
    saveLabel: 'Run now',
    view: () => html`<p class="form-row small">${RUN_NOTE}${w.items ? ` ${itemsText(w.items)}` : ''}</p>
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
