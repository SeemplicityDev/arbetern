import { escapeHtml, emptyHtml, fmtInt, plural, pct } from '../dom.js';
import { windowLabel } from '../state.js';
import { trendHtml, oneBar } from './chart.js';
import { outcomeLabel as plannerOutcomeLabel } from './inference.js';

const SOURCE_LABELS = { slack: 'Slack', chat: 'Console', workflow: 'Scheduled workflows', dashboard: 'Dashboard renders', profile: 'Profile summaries', project: 'Project sessions' };
const OUTCOME_LABELS = {
  completed: 'Answered', succeeded: 'Answered', empty: 'Ran out of content', max_rounds: 'Hit the round limit', max_steps: 'Hit the step limit',
  truncated: 'Truncated tool calls', no_choices: 'Model returned nothing', blocked_ack: 'Blocked acknowledgement',
  interrupted: 'Interrupted', failed: 'Failed outright', error: 'Failed outright',
};

const sourceClass = key => (Object.hasOwn(SOURCE_LABELS, key) ? key : 'other');
export const sourceTagHtml = key => `<span class="tag ${sourceClass(key)}">${escapeHtml(key)}</span>`;
export const labelChip = key => (key ? `<span class="label-chip">${escapeHtml(key)}</span>` : '<span class="muted">—</span>');
const outcomeLabel = k => OUTCOME_LABELS[k] || k;
const dec = v => (Number(v) || 0).toFixed(2).replace(/\.?0+$/, '');

export function ms(v) {
  v = Math.round(Number(v) || 0);
  if (v < 1000) return v + 'ms';
  if (v < 60000) return (v / 1000).toFixed(v < 10000 ? 1 : 0) + 's';
  const m = v / 60000;
  return (m < 10 ? m.toFixed(1) : Math.round(m)) + 'm';
}

export function userNamesFrom(sum) {
  const names = new Map();
  (sum.by_user || []).forEach(r => { if (r.name) names.set(r.key, r.name); });
  return names;
}

const EVENT_SUBJECT_LABELS = { workflow: 'scheduled', dashboard: 'dashboard', project: 'project' };

/** The workflow, dashboard or project a usage event belongs to, or null for a person's request. */
export function eventSubject(e) {
  if (!e.workflow_name && !e.workflow_id) return null;
  const label = EVENT_SUBJECT_LABELS[Object.hasOwn(EVENT_SUBJECT_LABELS, e.source) ? e.source : 'workflow'];
  return { name: e.workflow_name || '', id: e.workflow_id || '', label };
}

/** How rows split a total over the entry paths, as one bar and its key; '' when there is nothing to split. */
export function sourceSplitHtml(rows, countOf) {
  const shown = (rows || []).filter(r => countOf(r) > 0).sort((a, b) => countOf(b) - countOf(a));
  const total = shown.reduce((n, r) => n + countOf(r), 0);
  if (!total) return '';
  const seg = shown.map(r => `<i class="src-${sourceClass(r.key)}" data-css="width:${(countOf(r) / total * 100).toFixed(2)}%" title="${escapeHtml(r.key)}: ${fmtInt(countOf(r))}"></i>`).join('');
  const legend = shown.map(r => `<span><span class="dot src-${sourceClass(r.key)}"></span>${escapeHtml(SOURCE_LABELS[sourceClass(r.key)] || r.key)}</span>
      <span class="n">${fmtInt(countOf(r))}</span><span class="pct">${Math.round(countOf(r) / total * 100)}%</span>`).join('');
  return `<div class="seg">${seg}</div><div class="seg-legend">${legend}</div>`;
}

/** The p95 response time over the window. */
export const p95TrendHtml = (daily, cls) =>
  trendHtml(daily, oneBar(d => d.latency.p95_ms), d => (d.latency.count ? ms(d.latency.p95_ms) + ' p95' : 'no turns'), cls);

/** A table whose cells are trusted markup, or num() objects for right-aligned numbers. */
export function statTable(el, emptyText, headers, rows, cellsOf) {
  if (!rows || !rows.length) { el.innerHTML = emptyHtml(emptyText); return; }
  const head = headers.map(h => `<th${h.n ? ' class="n"' : ''}>${escapeHtml(h.label)}</th>`).join('');
  const body = rows.map(r => `<tr>${cellsOf(r).map(c =>
    typeof c === 'string' ? `<td>${c}</td>` : `<td class="n${c.cls ? ' ' + c.cls : ''}">${c.v}</td>`).join('')}</tr>`).join('');
  el.innerHTML = `<table class="data-table"><thead><tr>${head}</tr></thead><tbody>${body}</tbody></table>`;
}

export const num = (v, cls) => ({ v, cls: cls || '' });

function queueNote(sum) {
  const pending = (sum.queue || []).reduce((n, q) => n + (q.pending || 0), 0);
  const down = (sum.deps || []).filter(d => !d.healthy).length;
  let out = pending ? ` · ${plural(pending, 'task')} queued` : '';
  if (down) out += ` · ${plural(down, 'service')} skipped`;
  return out;
}

/** The response-time summary shown on the overview and at the top of the performance tab. */
export function perfGlanceHtml(sum) {
  const t = sum.turns || {};
  const l = t.latency || {};
  if (!l.count) return emptyHtml('No turns recorded in this window yet.');
  const answered = 100 - (l.fail_pct || 0);
  return `<div class="perf-glance">
      <div class="kpi-big">${ms(l.p50_ms)}<small>median response</small></div>
      <div class="perf-kpis">
        <div class="kpi">${ms(l.p95_ms)}<small>p95</small></div>
        <div class="kpi">${ms((t.first_response || {}).p50_ms)}<small>first round</small></div>
        <div class="kpi${answered < 90 ? ' warn' : ''}">${pct(answered)}<small>answered</small></div>
        <div class="kpi">${dec(t.avg_tool_calls)}<small>tool calls / turn</small></div>
        <div class="kpi">${pct(t.tool_pct)}<small>time in tools</small></div>
      </div>
      <div class="perf-spark">${p95TrendHtml(sum.daily, 'mini')}</div>
    </div>
    <div class="kpi-note">${plural(l.count, 'turn')} · ${pct(t.model_pct)} of that time waiting on the model${queueNote(sum)} · ${escapeHtml(windowLabel())}</div>`;
}

/** A distribution {count, bounds, buckets}: a bar per bucket, named by its upper bound. */
export function renderHistogram(el, v, boundText, noun) {
  const buckets = v.buckets || [];
  const bounds = v.bounds || [];
  if (!v.count || !buckets.length) { el.innerHTML = emptyHtml(`No ${noun} in this window`); return; }
  const max = Math.max(...buckets, 1);
  el.innerHTML = `<div class="hist">${buckets.map((n, i) => {
    const label = i < bounds.length ? boundText(bounds[i]) : '>' + boundText(bounds[bounds.length - 1]);
    const share = n / v.count * 100;
    return `<div class="hist-col"><div class="hist-track"><div class="hist-bar${n ? '' : ' empty-bucket'}" data-css="height:${Math.max(2, n / max * 100)}%"><span>${escapeHtml(label)}: ${plural(n, noun)} (${pct(share)})</span></div></div><i>${escapeHtml(label)}</i></div>`;
  }).join('')}</div>`;
}

const PERF_ALERT = { unanswered: 10, retries: 10, callFail: 5, toolFail: 20 };
const alertIf = (v, limit) => ((v || 0) > limit ? 'bad' : '');

export function perfTurnTable(el, rows, nameOf) {
  statTable(el, 'No turns in this window',
    [{ label: 'Name' }, { label: 'Turns', n: true }, { label: 'p50', n: true }, { label: 'p95', n: true },
      { label: 'Rounds', n: true }, { label: 'Tools', n: true }, { label: 'Unanswered', n: true }],
    (rows || []).slice(0, 12),
    r => [nameOf(r), num(fmtInt(r.latency.count)), num(ms(r.latency.p50_ms)), num(ms(r.latency.p95_ms)),
      num(dec(r.avg_rounds)), num(dec(r.avg_tool_calls)),
      num(pct(r.latency.fail_pct), alertIf(r.latency.fail_pct, PERF_ALERT.unanswered))]);
}

export function perfCallTable(el, rows) {
  statTable(el, 'No model calls in this window',
    [{ label: 'Model' }, { label: 'Calls', n: true }, { label: 'p50', n: true }, { label: 'p95', n: true },
      { label: 'Retried', n: true }, { label: 'Rate-limited', n: true }, { label: 'Failed', n: true }],
    (rows || []).slice(0, 12),
    r => [escapeHtml(r.key), num(fmtInt(r.latency.count)), num(ms(r.latency.p50_ms)), num(ms(r.latency.p95_ms)),
      num(pct(r.retry_pct), alertIf(r.retry_pct, PERF_ALERT.retries)), num(fmtInt(r.rate_limited)),
      num(pct(r.latency.fail_pct), alertIf(r.latency.fail_pct, PERF_ALERT.callFail))]);
}

const PLANNER_FAILURES = ['slow', 'invalid', 'down', 'busy'];

/** The inference model's calls: how each ended and what it read. */
export function perfPlannerTable(el, rows) {
  const share = (n, of) => (of ? n / of * 100 : 0);
  statTable(el, 'No call to the inference model in this window',
    [{ label: 'Call' }, { label: 'Calls', n: true }, { label: 'p50', n: true }, { label: 'p95', n: true }, { label: 'Slowest', n: true },
      { label: 'Answered', n: true }, ...PLANNER_FAILURES.map(o => ({ label: plannerOutcomeLabel(o), n: true })), { label: 'Not sent', n: true },
      { label: 'Read', n: true }, { label: 'From cache', n: true }, { label: 'Written', n: true }],
    rows || [],
    r => {
      const n = r.latency.count;
      const ended = r.outcomes || {};
      const answered = share(ended.used || 0, n);
      return [escapeHtml(r.key), num(fmtInt(n)), num(ms(r.latency.p50_ms)), num(ms(r.latency.p95_ms)), num(ms(r.latency.max_ms)),
        num(pct(answered), alertIf(100 - answered, PERF_ALERT.callFail)),
        ...PLANNER_FAILURES.map(o => num(fmtInt(ended[o] || 0))), num(fmtInt(r.unsent || 0)),
        num(fmtInt(Math.round((r.read || 0) / n))), num(pct(share(r.cached || 0, (r.read || 0) + (r.cached || 0)))),
        num(fmtInt(Math.round((r.wrote || 0) / n)))];
    });
}

export function perfToolTable(el, rows) {
  statTable(el, 'No tool calls in this window',
    [{ label: 'Tool' }, { label: 'Calls', n: true }, { label: 'p50', n: true }, { label: 'p95', n: true },
      { label: 'Slowest', n: true }, { label: 'Errors', n: true }],
    (rows || []).slice(0, 40),
    r => [`<code>${escapeHtml(r.key)}</code>`, num(fmtInt(r.latency.count)), num(ms(r.latency.p50_ms)),
      num(ms(r.latency.p95_ms)), num(ms(r.latency.max_ms)),
      num(pct(r.latency.fail_pct), alertIf(r.latency.fail_pct, PERF_ALERT.toolFail))]);
}

export function perfOutcomes(el, rows) {
  if (!rows || !rows.length) { el.innerHTML = emptyHtml('No turns in this window'); return; }
  const max = Math.max(...rows.map(r => r.count), 1);
  el.innerHTML = rows.map(r => {
    const ok = r.key === 'completed' || r.key === 'succeeded';
    return `<div class="lb-row${ok ? '' : ' idle'}">
        <span class="oc-dot${ok ? '' : ' bad'}"></span>
        <div><div class="lb-name">${escapeHtml(outcomeLabel(r.key))}</div><div class="lb-sub">${pct(r.pct)} of turns</div></div>
        <div class="lb-bar"><i data-css="--w:${(r.count / max * 100).toFixed(1)}%;--fill:${ok ? 'var(--green)' : 'var(--amber)'}"></i></div>
        <div class="lb-num">${fmtInt(r.count)}</div>
      </div>`;
  }).join('');
}

export function perfQueue(el, rows) {
  statTable(el, 'No deferred work registered.',
    [{ label: 'Topic' }, { label: 'Pending', n: true }, { label: 'Oldest', n: true }],
    rows,
    r => [`<code>${escapeHtml(r.topic)}</code>`, num(fmtInt(r.pending)), num(escapeHtml(r.oldest_age || '—'))]);
  if (rows && rows.length) {
    el.insertAdjacentHTML('beforeend',
      '<p class="kpi-note">Work handed off so a requester never waits on it. A backlog that keeps growing means the fleet is behind.</p>');
  }
}

export function perfDeps(el, deps) {
  if (!deps || !deps.length) {
    el.innerHTML = emptyHtml('No optional services configured.');
    return;
  }
  el.innerHTML = deps.map(d => `<div class="lb-row${d.healthy ? '' : ' idle'}">
      <span class="oc-dot${d.healthy ? '' : ' bad'}"></span>
      <div><div class="lb-name">${escapeHtml(d.service)}</div>
        <div class="lb-sub">${d.healthy ? 'healthy' : `${plural(d.failures || 0, 'failure')} — retrying in ${escapeHtml(d.retry_in || 'a moment')}`}</div></div>
      <div></div>
      <div class="lb-num">${d.healthy ? 'ok' : 'skipped'}</div>
    </div>`).join('')
    + '<p class="kpi-note">These run alongside a turn and their result is optional. One that starts failing is taken out of the path rather than charged to every request, and probed again on the interval shown.</p>';
}

export function perfSlowest(el, turns) {
  statTable(el, 'No turns recorded yet',
    [{ label: 'Time' }, { label: 'Label' }, { label: 'Source' }, { label: 'Outcome' },
      { label: 'Total', n: true }, { label: 'Model', n: true }, { label: 'Tools', n: true }, { label: 'Rounds', n: true }],
    turns,
    e => [escapeHtml(new Date(e.at).toLocaleString()), labelChip(e.label),
      sourceTagHtml(e.source), escapeHtml(outcomeLabel(e.outcome)),
      num(ms(e.duration_ms)), num(ms(e.model_ms)), num(ms(e.tool_ms)), num(fmtInt(e.rounds))]);
}

