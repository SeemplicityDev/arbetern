import type { WorkflowsRunLog as RunLog, WorkflowsTaskResult as TaskResult, WorkflowsWorkflow as Workflow } from '../../api.gen.js';
import { html, nothing, repeat } from '../../view.js';
import { fmtDateTime, fmtDuration, plural } from '../../format.js';
import { mark, statusBlock } from '../../parts/marks.js';
import { sectionHead, fold } from '../../parts/layout.js';
import { none } from '../../parts/states.js';
import { inputsText, outcomesOf, startedText } from './model.js';

const RUNS_LISTED = 8;

/** What the runs read of the page: the open ones, by the moment they started, and whether all of them are listed. */
export interface RunsState {
  open: Set<string>;
  allRuns: boolean;
}

/** What a person can do in the runs. */
export interface RunsHandlers {
  toggleRun: (startedAt: string) => void;
  showAllRuns: () => void;
}

/** How the newest runs ended, one bar for each, the newest at the right. */
export function runStrip(w: Workflow) {
  const runs = outcomesOf(w).slice().reverse();
  if (!runs.length && !w.running) return nothing;
  const failed = runs.filter(r => r === 'failed').length;
  const said = runs.length ? `Last ${plural(runs.length, 'run')}: ${runs.length - failed} done, ${failed} failed${w.running ? ', one working now' : ''}` : 'Its first run is working now';
  return html`<div class="runs" role="img" aria-label=${said} title=${said}>${runs.map(r => html`<i class=${r === 'failed' ? 'failed' : nothing}></i>`)}${w.running ? html`<i class="working"></i>` : nothing}</div>`;
}

const output = (text: string) => html`<pre class="output mono as-written" tabindex="0">${text}</pre>`;

function taskRow(t: TaskResult, run: RunLog) {
  // The task that ended the run failed with the run's own error, which stands above the tasks.
  const error = t.error && !(run.error || '').includes(t.error) ? t.error : '';
  return html`<li>
    ${mark(t.error ? 'failed' : 'done', 16)}
    <span class="type-row">${t.name}</span>
    <span class="small dim num">${fmtDuration(t.duration_ms)}</span>
    ${error ? html`<p class="small wrap">${error}</p>` : nothing}
    ${t.result ? output(t.result) : nothing}
  </li>`;
}

function runDetail(run: RunLog) {
  const tasks = run.tasks || [];
  const inputs = inputsText(run.inputs || {});
  // The result of a run is that of its last task.
  const result = tasks.some(t => t.result) ? '' : run.result;
  return html`<div class="run-detail">
    ${inputs ? html`<p class="small wrap"><span class="dim">Given</span> ${inputs}</p>` : nothing}
    ${run.error ? output(run.error) : nothing}
    ${tasks.length ? html`<ol class="run-tasks">${tasks.map(t => taskRow(t, run))}</ol>` : nothing}
    ${result ? output(result) : nothing}
    ${run.error || result || tasks.length ? nothing : html`<p class="small dim">No output was recorded.</p>`}
  </div>`;
}

function runRow(run: RunLog, s: RunsState, on: RunsHandlers) {
  const open = s.open.has(run.started_at);
  const by = startedText(run);
  return html`<tr class=${open ? 'open' : nothing}>
      <th scope="row">${fold({ open, text: fmtDateTime(run.started_at, true), onToggle: () => on.toggleRun(run.started_at) })}${by ? html`<div class="run-by dim">${by}</div>` : nothing}</th>
      <td>${statusBlock(run.error ? 'failed' : 'done', run.error ? 'Failed' : 'Done', open ? '' : run.error || run.result)}</td>
      <td class="num">${fmtDuration(run.duration_ms)}</td>
    </tr>
    ${open ? html`<tr class="more"><td colspan="3">${runDetail(run)}</td></tr>` : nothing}`;
}

/** The runs a workflow keeps, newest first. Each opens to what it was given and what came of it. */
export function runsView(w: Workflow, s: RunsState, on: RunsHandlers) {
  const runs = w.runs || [];
  const shown = s.allRuns ? runs : runs.slice(0, RUNS_LISTED);
  return html`<section aria-labelledby="runs-title">
    ${sectionHead('Runs', runs.length ? 'Times in UTC' : null, { id: 'runs-title', end: runStrip(w) })}
    ${runs.length ? html`<table class="table run-table" aria-label="Runs">
      <colgroup><col class="c-started"><col><col class="c-took"></colgroup>
      <thead><tr><th scope="col"><span class="column-name">Started</span></th><th scope="col"><span class="column-name">Outcome</span></th><th scope="col" class="num"><span class="column-name">Took</span></th></tr></thead>
      <tbody>${repeat(shown, r => r.started_at, r => runRow(r, s, on))}</tbody>
    </table>` : none('No runs yet.')}
    ${shown.length < runs.length ? html`<p><button type="button" class="link" @click=${on.showAllRuns}>Show all ${runs.length} runs</button></p>` : nothing}
  </section>`;
}
