import type { WorkflowsItems, WorkflowsRunLog as RunLog, WorkflowsRunOutcome as RunOutcome, WorkflowsWorkflow as Workflow } from '../../api.gen.js';
import { own } from '../../data.js';
import { plural, hasTime } from '../../format.js';
import { cronText } from '../../lib/schedule.js';
import type { MarkKind } from '../../parts/marks.js';

const RUNS_IN_STRIP = 14;

export const keyOf = (w: Workflow) => `${w.label}/${w.id}`;
export const nameOf = (w: Workflow) => w.name || w.id;
export const isManaged = (w: Workflow) => w.source === 'gitops';
export const tasksOf = (w: Workflow) => (Array.isArray(w.tasks) ? w.tasks : []);
export const inputsOf = (w: Workflow) => (Array.isArray(w.inputs) ? w.inputs : []);
export const triggerOf = (w: Workflow) => (w.trigger && w.trigger.type) || (w.cron ? 'schedule' : 'manual');
export const isEvent = (type: string) => type === 'on_success' || type === 'on_failure';

/** How a workflow stands: the filter it falls under, the mark, the word and what to add to it. */
export function standing(w: Workflow): { is: string; mark: MarkKind | ''; word: string; more?: string } {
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

/** What starts a workflow, in words. */
export function startsText(w: Workflow) {
  const type = triggerOf(w);
  const ref = (w.trigger && w.trigger.ref) || 'another workflow';
  if (type === 'schedule') return w.cron ? cronText(w.cron) : 'No schedule';
  if (type === 'on_success') return `After ${ref} succeeds`;
  if (type === 'on_failure') return `After ${ref} fails`;
  return 'By hand';
}

const RUN_STARTS: Record<string, (ref: string) => string> = {
  schedule: () => 'On its schedule',
  manual: () => 'By hand',
  on_success: ref => `After ${ref} succeeded`,
  on_failure: ref => `After ${ref} failed`,
};

/** What started a run, in words; '' when that was not recorded. */
export function startedText(run: RunLog) {
  const [, resumed, type = '', ref = ''] = /^(resumed:?)?([^:]*):?(.*)$/.exec(run.triggered_by || '') ?? [];
  const said = own(RUN_STARTS, type)?.(ref) ?? type;
  if (!resumed) return said;
  return said ? `${said}, resumed after an interruption` : 'Resumed after an interruption';
}

/** The shape of a workflow: one prompt, tasks in order, or what sets it off. */
export function pattern(w: Workflow) {
  if (tasksOf(w).length) return 'Subflows';
  if (isEvent(triggerOf(w))) return 'Event-triggered';
  return triggerOf(w) === 'manual' ? 'Manual' : 'Monoflow';
}

/** The values a run was given, on one line. */
export const inputsText = (values: Record<string, string>) => Object.entries(values || {}).map(([k, v]) => `${k} ${v}`).join(', ');

/** Which item a run takes when it is given none. */
export function itemsText(items: WorkflowsItems) {
  const when = [items.once ? 'each item once' : '', items.within ? `created within ${items.within}` : '', items.match ? `text matching ${items.match}` : ''].filter(Boolean).join(', ');
  return `A run without a value for ${items.input} takes the oldest due item of ${items.source}${when ? ` (${when})` : ''}.`;
}

/** How the newest runs ended, newest first: the list answers with that alone, a single workflow with its run history. */
export const outcomesOf = (w: Workflow): RunOutcome[] => w.recent || (w.runs || []).slice(0, RUNS_IN_STRIP).map(r => (r.error ? 'failed' : 'done'));
