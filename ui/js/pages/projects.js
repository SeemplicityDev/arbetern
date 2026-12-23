import * as api from '../api.js';
import {
  byId, escapeHtml, emptyHtml, errorHtml, statusPillHtml, timeCellHtml, pausedStatus, metaItemHtml, fmtDateTime, fmtInt, pct,
  plural, timeAgo, safeExternalUrl, safeId, sessionPath, fillDays,
} from '../dom.js';
import { state, mayManage } from '../state.js';
import { openForm, formField, formValue, uiConfirm, uiError } from '../lib/dialog.js';
import { renderMarkdownDoc } from '../lib/markdown.js';
import {
  detailHeadHtml, gitopsApi, loadGitops, gitopsLineHtml, gitopsProblemsHtml, gitopsWarningFor, gitopsBannerHtml, syncGitops, PROJECT_RUN_AS,
} from '../lib/automation.js';
import { personHtml } from '../lib/people.js';

const DELETE_NOTE = 'This stops the project and removes its tasks, memory and statistics. Sessions still running can no longer report back; pull requests it opened stay on GitHub.';

const view = { ctx: null, list: null, gitops: null, query: '', item: null, timer: 0 };
let skillsData = null;
let mcpData = null;

const canManage = () => mayManage('projects');
const isManaged = p => p.source === 'gitops';
const MANAGED_TAG = '<span class="tag gitops" title="Managed from git; read-only here">gitops</span>';

function projStatus(p) {
  const active = (p.stats && p.stats.active_sessions) || 0;
  if (!p.enabled) return pausedStatus(p);
  if (active > 0) return ['running', 'working', `${plural(active, 'session')} in progress`];
  if (p.last_error) return ['failed', 'failing', p.last_error];
  if (p.last_tick) return ['ok', 'active', ''];
  return ['paused', 'waiting', 'No tick has run yet'];
}

const projRate = (rate, decided) => (decided ? pct((rate || 0) * 100) : '—');

function fmtHours(h) {
  if (!h) return '—';
  if (h < 1) return Math.max(1, Math.round(h * 60)) + 'm';
  if (h < 48) return (h < 10 ? h.toFixed(1) : Math.round(h)) + 'h';
  return (h / 24).toFixed(1) + 'd';
}

/* List */

function summaryHtml(list) {
  if (!list.length) return '';
  const total = k => list.reduce((n, p) => n + ((p.stats && p.stats[k]) || 0), 0);
  return [
    `<span class="chip"><b>${fmtInt(list.length)}</b> ${list.length === 1 ? 'project' : 'projects'}</span>`,
    `<span class="chip">sessions running <b>${fmtInt(total('active_sessions'))}</b></span>`,
    `<span class="chip">open pull requests <b>${fmtInt(total('prs_open'))}</b></span>`,
    `<span class="chip">ready <b>${fmtInt(total('prs_done'))}</b></span>`,
    `<span class="chip">merged <b>${fmtInt(total('prs_merged'))}</b></span>`,
    `<span class="chip">resolved <b>${fmtInt(total('resolved'))}</b></span>`,
    `<span class="chip">in backlog <b>${fmtInt(total('backlog'))}</b></span>`,
  ].join('');
}

function rowHtml(p) {
  const pid = safeId(p.id);
  if (!pid) return '';
  const s = p.stats || {};
  const r = p.repo || {};
  const url = '/ui/project/' + pid;
  const scope = r.owner ? (r.name ? `${r.owner}/${r.name}` : `${r.owner}/{${(r.include || []).join(', ')}}`) : '';
  const sub = [scope, p.description || ''].filter(Boolean).join(' · ');
  const warning = gitopsWarningFor(view.gitops, 'projects', p.id);
  return `<tr>
      <td><a href="${url}">${escapeHtml(p.name || p.id)}</a>${isManaged(p) ? ' ' + MANAGED_TAG : ''}${warning ? ` <span class="tag warn" title="${escapeHtml(warning)}">sync warning</span>` : ''}
        <span class="sub" title="${escapeHtml(sub)}">${escapeHtml(sub)}</span></td>
      <td>${statusPillHtml(projStatus(p))}</td>
      <td><code class="mono small">${escapeHtml(p.run_as || PROJECT_RUN_AS)}</code></td>
      <td class="n">${fmtInt(s.prs_open)}</td>
      <td class="n">${fmtInt(s.prs_merged)}</td>
      <td class="n">${projRate(s.merge_rate, (s.prs_merged || 0) + (s.prs_closed || 0))}</td>
      <td class="n">${fmtInt(s.resolved)}</td>
      ${timeCellHtml(p.last_tick)}
      <td><div class="actions"><a class="btn-mini" href="${url}">Open</a></div></td>
    </tr>`;
}

function paintList() {
  const el = byId('proj-list');
  if (!el || !view.list) return;
  byId('proj-gitops').innerHTML = gitopsLineHtml('projects', view.gitops);
  byId('proj-problems').innerHTML = gitopsProblemsHtml(view.gitops);
  byId('proj-summary').innerHTML = summaryHtml(view.list);
  const words = view.query.split(/\s+/).filter(Boolean);
  const rows = view.list.filter(p => {
    if (!words.length) return true;
    const r = p.repo || {};
    const hay = [p.name, p.id, p.description, `${r.owner}/${r.name || ''}`, (r.include || []).join(' '), (p.signal || {}).type, (p.signal || {}).query].join('\n').toLowerCase();
    return words.every(w => hay.includes(w));
  }).sort((a, b) => (a.name || '').localeCompare(b.name || ''));
  const note = byId('proj-note');
  note.hidden = !words.length;
  if (words.length) note.textContent = `${plural(rows.length, 'match', 'matches')} for “${view.query}”`;
  if (!rows.length) {
    const none = canManage() ? 'No projects yet. Create one to keep fixing what Datadog, Dependabot or a Jira query finds in your repositories.' : 'No projects yet.';
    el.innerHTML = emptyHtml(words.length ? 'No project matches this filter.' : none, true);
    return;
  }
  el.innerHTML = `<table class="data-table"><thead><tr>
      <th>Project</th><th>Status</th><th>Runs as</th><th class="n">Open PRs</th><th class="n">Merged</th><th class="n">Merge rate</th><th class="n">Resolved</th><th>Last tick</th><th></th>
    </tr></thead><tbody>${rows.map(rowHtml).join('')}</tbody></table>`;
}

function loadList(ctx) {
  return api.swr(['/api/projects', gitopsApi('projects')], ([r, gitops]) => {
    if (!ctx.alive() || !byId('proj-list')) return;
    if (r.error) {
      byId('proj-summary').innerHTML = '';
      byId('proj-list').innerHTML = errorHtml(r.error, r.error.status === 503 ? 'Projects are not enabled in this deployment.' : 'Projects are unavailable right now.');
      return;
    }
    view.list = r.data || [];
    view.gitops = gitops.data || null;
    paintList();
  });
}

function renderList(ctx) {
  view.query = '';
  view.list = null;
  ctx.root.innerHTML = `<div class="page-head">
      <div>
        <h1 class="page-title">Projects</h1>
        <p class="page-desc">Standing goals arbetern pursues on one repository, or across an organisation's repositories: it follows the errors, metric series, dependency alerts or Jira issues a signal finds, runs a session to fix each one, and tracks the pull requests that come back.</p>
      </div>
      <div class="page-actions">
        <input class="search-input" id="proj-search" type="search" placeholder="Filter by name, repository or query…" autocomplete="off" aria-label="Filter projects" data-input="proj-search"${state.settings.projects ? '' : ' hidden'}>
        ${canManage() && state.settings.projects ? '<button class="btn-mini primary" type="button" data-action="proj-new">New project</button>' : ''}
      </div>
    </div>
    <div class="gitops-line" id="proj-gitops"></div>
    <div id="proj-problems"></div>
    <div class="chip-row" id="proj-summary"></div>
    <p class="search-note" id="proj-note" hidden></p>
    <div class="list-panel list-scroll" id="proj-list"><div class="empty tall">Loading projects…</div></div>`;
  ctx.every(30000, () => loadList(ctx));
  return loadList(ctx);
}

/* Project */
// The server's task statuses; pjdTaskStatus refines merged and no_fix from the outcome.
const PJD_TASK_STATUS = {
  dispatching: { cls: 'running', label: 'dispatching', inFlight: true },
  running: { cls: 'running', label: 'running', inFlight: true },
  pr_open: { cls: 'open', label: 'PR open' },
  merged: { cls: 'ok', label: 'merged', finished: true },
  closed: { cls: 'failed', label: 'closed', finished: true },
  no_fix: { cls: 'paused', label: 'no fix', finished: true },
  failed: { cls: 'failed', label: 'failed', finished: true },
};
const pjdTaskState = t => (Object.hasOwn(PJD_TASK_STATUS, t.status || '') ? PJD_TASK_STATUS[t.status] : null);
const pjdFinished = t => !!(pjdTaskState(t) || {}).finished;
const PJD_OUTCOMES = { fixed: 'fixed', not_reproducible: 'not reproducible', cannot_fix: 'cannot fix', already_fixed: 'already fixed', answered: 'answered' };
const PJD_PHASES = {
  checking: ['open', 'PR open', 'Waiting for checks, review comments or the quiet period'],
  fixing: ['running', 'fixing', 'A follow-up round is working on the pull request'],
  waiting: ['paused', 'needs a person', 'A question or blocker needs a person'],
  blocked: ['paused', 'blocked', 'Checks a round could not fix still fail; arbetern resumes once they pass'],
  done: ['ok', 'ready', 'Checks pass and every review comment has an answer'],
  exhausted: ['failed', 'out of rounds', 'The follow-up rounds are used up'],
};
const PJD_REASONS = { share: 'share over threshold', threshold: 'sum over threshold', fill: 'spare capacity' };
const PJD_CI = { pending: 'running', passed: 'passing', failed: 'failing', none: 'none' };
const PJD_NOTE_SOURCES = ['admin', 'session', 'review'];
const PJD_LIMITS = [
  ['max_open_prs', 'Open pull requests', 1, 20, 3, 'Counts running sessions too'],
  ['max_active_sessions', 'Sessions at once', 1, 5, 1],
  ['max_sessions_per_day', 'Sessions per day', 1, 48, 6, 'Per UTC day, rounds included; once reached, only follow-up rounds start'],
  ['max_attempts', 'Attempts per error', 1, 5, 2],
  ['cooldown_hours', 'Cooldown, hours', 1, 720, 72, 'After a closed PR or no fix'],
  ['session_timeout_minutes', 'Session timeout, minutes', 30, 600, 240],
  ['recurrence_grace_hours', 'Recurrence grace, hours', 0, 168, 24, 'Deploy lag after a merge'],
  ['recurrence_window_hours', 'Recurrence window, hours', 24, 720, 168, 'Quiet this long counts as resolved'],
  ['task_retention_days', 'Keep finished tasks, days', 1, 365, 14, 'Then the task is deleted; the statistics keep counting it'],
];
const PJF_SEVERITIES = ['critical', 'high', 'medium', 'low'];

// Per signal type: its words, how its groups render, and its part of the editor.
const PJ_SIGNALS = {
  datadog: {
    option: 'Datadog log errors', noun: 'Error group', count: 'Count', finds: 'the query finds an error group', reads: 'scans Datadog', needsDatadog: true, query: 'Datadog query',
    cell: pjdErrorCell, detail: pjdErrorDetailHtml, source: pjdSitesMetaHtml, meta: pjdLogsMetaHtml, fields: pjfLogFields, shape: pjfLogsShape, read: pjfReadLogs,
  },
  datadog_metrics: {
    option: 'Datadog metric series over a threshold', noun: 'Series', count: 'Sum', finds: 'the query finds a series over its threshold', reads: 'scans Datadog', needsDatadog: true, query: 'Datadog query',
    cell: pjdSeriesCell, detail: pjdSeriesDetailHtml, source: pjdSitesMetaHtml, meta: pjdMetricsMetaHtml, fields: pjfMetricFields, shape: pjfMetricsShape, read: pjfReadMetrics,
  },
  dependabot: {
    option: 'Open Dependabot alerts', noun: 'Vulnerable dependency', count: 'Alerts', finds: 'Dependabot reports an open alert', reads: 'reads the open Dependabot alerts', needsDatadog: false,
    cell: pjdDependencyCell, detail: pjdDependencyDetailHtml, source: () => metaItemHtml('Signal', 'Dependabot alerts'), meta: pjdAlertsMetaHtml, fields: pjfAlertFields, shape: pjfAlertsShape, read: pjfReadAlerts,
  },
  jira: {
    option: 'Jira issues a query finds', noun: 'Jira issue', count: 'Priority', finds: 'the query finds an issue', reads: 'runs the Jira query', needsDatadog: false, query: 'JQL query',
    cell: pjdIssueCell, detail: pjdIssueDetailHtml, source: () => metaItemHtml('Signal', 'Jira issues'), meta: pjdJiraMetaHtml, fields: pjfJiraFields, shape: pjfJiraShape, read: pjfReadJira,
    amount: g => escapeHtml((g.issue || {}).priority || '—'),
  },
};
// As on the server: an unknown or missing type is Datadog logs, and a group's kind follows its own shape.
function pjSignalKey(type) { return Object.hasOwn(PJ_SIGNALS, type || '') ? type : 'datadog'; }
function pjSignal(type) { return PJ_SIGNALS[pjSignalKey(type)]; }
function pjdGroupKind(g) { return g.dependency ? 'dependabot' : g.issue ? 'jira' : Array.isArray(g.tags) && g.tags.length > 0 ? 'datadog_metrics' : 'datadog'; }
function pjdAmount(g) {
  const kind = PJ_SIGNALS[pjdGroupKind(g)];
  return kind.amount ? kind.amount(g) : fmtInt(g.count);
}

// The value a limit has in effect: an unset or out-of-range one falls back to its default, as on the server.
function pjdLimit(l, key) {
  const [, , min, max, def] = PJD_LIMITS.find(([k]) => k === key) || [];
  const v = (l || {})[key];
  const out = !v || v < min || v > max ? def : v;
  return key === 'recurrence_grace_hours' && out >= pjdLimit(l, 'recurrence_window_hours') ? 0 : out;
}

// The limits that keep new work from starting as of the last tick, the checks of Ledger.hasCapacity.
function pjdHeldBy(p, s, tasks, now = new Date()) {
  const held = [];
  const open = (s.prs_open || 0) + tasks.filter(t => t.status === 'dispatching' || t.status === 'running').length;
  const maxOpen = pjdLimit(p.limits, 'max_open_prs');
  if (open >= maxOpen) held.push(`${fmtInt(open)} of ${plural(maxOpen, 'pull request')} open or starting`);
  const maxAtOnce = pjdLimit(p.limits, 'max_active_sessions');
  if ((s.active_sessions || 0) >= maxAtOnce) held.push(`${fmtInt(s.active_sessions)} of ${plural(maxAtOnce, 'session')} running`);
  const today = now.toISOString().slice(0, 10);
  const sessions = ((s.daily || []).find(d => d.date === today) || {}).sessions || 0;
  const perDay = pjdLimit(p.limits, 'max_sessions_per_day');
  if (sessions >= perDay) {
    const reset = new Date(`${today}T00:00:00Z`);
    reset.setUTCDate(reset.getUTCDate() + 1);
    held.push(`today's ${plural(sessions, 'session')}, follow-up rounds included, reached the daily cap of ${fmtInt(perDay)}; new work resumes at ${reset.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })}`);
  }
  return held.join(' · ');
}
const pjdExpanded = new Set();

function pjdTaskStatus(t) {
  const o = t.outcome || {};
  if (t.status === 'merged') {
    if (t.recurrence === 'resolved') return ['ok', 'resolved', 'Merged, and the error stayed quiet through the recurrence window'];
    if (t.recurrence === 'recurred') return ['failed', 'recurred', 'Merged, but the error came back after the grace period'];
    return ['ok', 'merged', 'Merged; watching whether the error comes back'];
  }
  if (t.status === 'no_fix') return ['paused', PJD_OUTCOMES[o.status] || 'no fix', o.summary || ''];
  const rv = t.review;
  if (t.status === 'pr_open' && rv && rv.phase === 'done' && (rv.auto_merge || {}).on) return ['ok', 'auto-merge', 'Auto-merge is on: GitHub merges it once its branch rules are met'];
  if (t.status === 'pr_open' && rv && PJD_PHASES[rv.phase]) {
    const [cls, label, title] = PJD_PHASES[rv.phase];
    return [cls, label, ((rv.phase === 'waiting' || rv.phase === 'blocked') && rv.waiting) || title];
  }
  const s = pjdTaskState(t) || { cls: 'paused', label: t.status || 'unknown' };
  return [s.cls, s.label, t.error || o.summary || ''];
}

function pjdChips(facts) {
  const shown = facts.filter(f => f[1]);
  return shown.length ? `<div class="chip-row">${shown.map(([k, v]) => `<span class="chip">${escapeHtml(k)} <b class="key">${escapeHtml(v)}</b></span>`).join('')}</div>` : '';
}

const pjdTagValue = t => t.slice(t.indexOf(':') + 1);

function pjdGroupCell(g, key) { return PJ_SIGNALS[pjdGroupKind(g)].cell(g, key); }

function pjdDependencyCell(g, key) {
  const d = g.dependency;
  return `<button type="button" class="proj-toggle" data-action="pjd-row" data-key="${escapeHtml(key)}" aria-expanded="${pjdExpanded.has(key)}">${escapeHtml(d.package || 'package')}</button> <span class="tag">${escapeHtml(d.ecosystem || '')}</span> <span class="tag">${escapeHtml(d.repo || '')}</span>
        <span class="sub">${escapeHtml(d.severity || '')}</span>`;
}

function pjdIssueCell(g, key) {
  const is = g.issue;
  return `<button type="button" class="proj-toggle" data-action="pjd-row" data-key="${escapeHtml(key)}" aria-expanded="${pjdExpanded.has(key)}">${escapeHtml(is.key || 'issue')}</button>${is.type ? ` <span class="tag">${escapeHtml(is.type)}</span>` : ''}
        <span class="sub" title="${escapeHtml(is.summary || '')}">${escapeHtml(is.summary || '')}</span>`;
}

function pjdSeriesCell(g, key) {
  return `<button type="button" class="proj-toggle" data-action="pjd-row" data-key="${escapeHtml(key)}" aria-expanded="${pjdExpanded.has(key)}" title="${escapeHtml(g.tags.join(', '))}">${escapeHtml(g.tags.map(pjdTagValue).join(' · '))}</button> <span class="tag">${escapeHtml((g.site || '').toUpperCase())}</span>
        <span class="sub" title="${escapeHtml(g.cause || '')}">${escapeHtml(g.cause || PJD_REASONS[g.reason] || '')}</span>`;
}

function pjdErrorCell(g, key) {
  return `<button type="button" class="proj-toggle" data-action="pjd-row" data-key="${escapeHtml(key)}" aria-expanded="${pjdExpanded.has(key)}">${escapeHtml(g.kind || 'error')}</button>${g.service ? ` <span class="tag">${escapeHtml(g.service)}</span>` : ''}
        <span class="sub" title="${escapeHtml(g.pattern || '')}">${escapeHtml(g.pattern || g.fingerprint || '')}</span>`;
}

function pjdSeriesDetailHtml(g) {
  const tags = g.tags.map(t => (t.includes(':') ? [t.slice(0, t.indexOf(':')), pjdTagValue(t)] : ['tag', t]));
  const causes = (g.causes || []).map(c => `<li><b>${fmtInt(c.count)}</b> × <code>${escapeHtml(c.value)}</code></li>`).join('');
  const samples = (g.samples || []).map(s => `<div class="proj-label">Sample${s.at ? ' · ' + escapeHtml(fmtDateTime(s.at)) : ''}</div>
      <pre class="run-result">${escapeHtml([s.message, s.fields].filter(Boolean).join('\n\n'))}</pre>`).join('');
  return pjdChips([
    ['site', (g.site || '').toUpperCase()], ...tags,
    ['sum', fmtInt(Math.round(g.value || 0))], ['kept', g.kept ? fmtInt(Math.round(g.kept)) : ''], ['share', g.share ? pct(g.share * 100) : ''],
    ['picked for', PJD_REASONS[g.reason]], ['first seen', g.first_seen && fmtDateTime(g.first_seen)], ['last seen', g.last_seen && fmtDateTime(g.last_seen)],
  ]) + (causes ? `<div class="proj-label">Most frequent causes, in log lines</div><ul class="proj-causes">${causes}</ul>` : '')
    + (g.evidence_query ? `<div class="proj-label">Evidence query</div><div class="run-result">${escapeHtml(g.evidence_query)}</div>` : '') + samples;
}

function pjdDependencyDetailHtml(g, owner) {
  const d = g.dependency;
  const base = owner && d.repo ? `https://github.com/${encodeURIComponent(owner)}/${encodeURIComponent(d.repo)}/security/dependabot` : '';
  const alertLink = n => {
    const url = base && safeExternalUrl(`${base}/${encodeURIComponent(n)}`);
    return url ? `<a href="${escapeHtml(url)}" target="_blank" rel="noopener">#${fmtInt(n)}</a>` : '#' + fmtInt(n);
  };
  const all = base && safeExternalUrl(`${base}?q=${encodeURIComponent('is:open package:' + (d.package || ''))}`);
  const advisories = (d.advisories || []).map(a => `<li><code>${escapeHtml(a.id)}</code>${a.cve ? ` <code>${escapeHtml(a.cve)}</code>` : ''} <span class="tag">${escapeHtml(a.severity || '')}</span> ${escapeHtml(a.summary || '')}
      <span class="muted">· vulnerable ${escapeHtml(a.vulnerable || '—')} · ${a.patched ? 'patched in ' + escapeHtml(a.patched) : 'no patched release yet'}</span></li>`).join('');
  const manifests = (d.manifests || []).map(m => {
    const more = (m.count || 0) - (m.alerts || []).length;
    return `<li><code>${escapeHtml(m.path || '')}</code> <span class="muted">${escapeHtml([m.relationship, m.scope].filter(Boolean).join(' · '))}</span>
      · ${(m.alerts || []).map(alertLink).join(' ')}${more > 0 ? ` <span class="muted">+${fmtInt(more)}</span>` : ''}</li>`;
  }).join('');
  return pjdChips([
    ['repository', d.repo], ['package', d.package], ['ecosystem', d.ecosystem], ['severity', d.severity], ['open alerts', fmtInt(g.count)],
    ['first opened', g.first_seen && fmtDateTime(g.first_seen)], ['last seen', g.last_seen && fmtDateTime(g.last_seen)],
  ]) + (advisories ? `<div class="proj-label">Advisories · ${fmtInt((d.advisories || []).length)}</div><ul class="proj-causes">${advisories}</ul>` : '')
    + (manifests ? `<div class="proj-label">Manifests · ${fmtInt((d.manifests || []).length)}${all ? ` · <a href="${escapeHtml(all)}" target="_blank" rel="noopener">all open alerts</a>` : ''}</div><ul class="proj-causes">${manifests}</ul>` : '');
}

function pjdIssueDetailHtml(g) {
  const is = g.issue;
  const url = safeExternalUrl(is.url);
  const comments = (is.comments || []).map(c => `<div class="proj-label">${escapeHtml([c.author || 'Comment', c.created && fmtDateTime(c.created)].filter(Boolean).join(' · '))}</div>
      <pre class="run-result">${escapeHtml(c.body || '')}</pre>`).join('');
  return pjdChips([
    ['issue', is.key], ['type', is.type], ['status', is.status], ['priority', is.priority], ['labels', (is.labels || []).join(', ')],
    ['reporter', is.reporter], ['assignee', is.assignee], ['created', is.created && fmtDateTime(is.created)], ['updated', is.updated && fmtDateTime(is.updated)],
    ['last seen', g.last_seen && fmtDateTime(g.last_seen)],
  ]) + (url ? `<div class="proj-label"><a href="${escapeHtml(url)}" target="_blank" rel="noopener">Open in Jira</a></div>` : '')
    + (is.summary ? `<div class="proj-label">Summary</div><div class="run-result">${escapeHtml(is.summary)}</div>` : '')
    + (is.description ? `<div class="proj-label">Description, as read for the session</div><pre class="run-result">${escapeHtml(is.description)}</pre>` : '')
    + comments;
}

function pjdGroupDetailHtml(g, owner) { return PJ_SIGNALS[pjdGroupKind(g)].detail(g, owner); }

function pjdErrorDetailHtml(g) {
  const samples = (g.samples || []).map(s => `<div class="proj-label">Sample${s.at ? ' · ' + escapeHtml(fmtDateTime(s.at)) : ''}</div>
      <pre class="run-result">${escapeHtml([s.message, s.stack].filter(Boolean).join('\n\n'))}</pre>`).join('');
  return pjdChips([
    ['fingerprint', g.fingerprint], ['site', (g.site || '').toUpperCase()], ['service', g.service], ['kind', g.kind], ['frame', g.frame],
    ['first seen', g.first_seen && fmtDateTime(g.first_seen)], ['last seen', g.last_seen && fmtDateTime(g.last_seen)],
  ]) + (g.pattern ? `<div class="proj-label">Message pattern</div><div class="run-result">${escapeHtml(g.pattern)}</div>` : '') + samples;
}

function pjdTicketLink(t) {
  const url = safeExternalUrl(t.ticket_url);
  return url ? `<a href="${escapeHtml(url)}" target="_blank" rel="noopener">${escapeHtml(t.ticket)}</a>` : escapeHtml(t.ticket);
}

function pjdConventionsText(c) {
  if (!c) return '';
  const parts = [];
  if (c.ticket) parts.push(`tickets in ${c.ticket.project} (${c.ticket.issue_type || 'Task'})`);
  if (c.branch) parts.push(`branch ${c.branch}`);
  if (c.title) parts.push(`title ${c.title}`);
  if (c.title_pattern) parts.push(`titles match ${c.title_pattern}`);
  if (c.description === 'session') parts.push('description written by the session');
  if (c.labels && c.labels.length) parts.push(`labels ${c.labels.join(', ')}`);
  return parts.join(' · ');
}

function pjdRepoLabel(r) {
  if (!r.owner) return '';
  if (r.name) return r.owner + '/' + r.name;
  return r.owner + '/{' + (r.include || []).join(', ') + '}';
}

function pjdTaskDetailHtml(t, owner) {
  const o = t.outcome;
  const pr = t.pr || {};
  let html = pjdChips([
    ['task', t.id], ['repository', t.repo], ['base', t.repo ? t.base_branch : ''], ['branch', t.branch || (o && o.branch)], ['ticket', t.ticket], ['session', t.session_id], ['exit', t.exit_reason], ['turns', t.turns ? fmtInt(t.turns) : ''],
    ['dispatched', t.dispatched_at && fmtDateTime(t.dispatched_at)], ['finished', t.finished_at && fmtDateTime(t.finished_at)],
    ['lines', t.pr && (pr.additions || pr.deletions) ? `+${fmtInt(pr.additions)} −${fmtInt(pr.deletions)}` : ''],
    ['learnings', t.learnings ? fmtInt(t.learnings) : ''],
  ]);
  if (t.error) html += `<div class="run-error">${escapeHtml(t.error)}</div>`;
  if (o && o.summary) {
    const head = [PJD_OUTCOMES[o.status] || o.status, o.reported_at && fmtDateTime(o.reported_at)].filter(Boolean).map(escapeHtml).join(' · ');
    html += `<div class="proj-label">Session report${head ? ' · ' + head : ''}</div>${o.title ? `<div class="proj-title">${escapeHtml(o.title)}</div>` : ''}<div class="run-result">${escapeHtml(o.summary)}</div>`;
  }
  if (o && o.testing) html += `<div class="proj-label">Testing</div><div class="run-result">${escapeHtml(o.testing)}</div>`;
  if (o && o.question) html += `<div class="proj-label">Decision asked</div><div class="run-result">${escapeHtml(o.question)}</div>`;
  if (t.review) html += pjdReviewHtml(t.review);
  const g = t.group || {};
  return html + `<div class="proj-label">${PJ_SIGNALS[pjdGroupKind(g)].noun}</div>${pjdGroupDetailHtml(g, owner)}`;
}

function pjdReviewHtml(rv) {
  let html = `<div class="proj-label">Follow-through</div>` + pjdChips([
    ['phase', (PJD_PHASES[rv.phase] || [])[1] || rv.phase], ['checks', PJD_CI[rv.ci] || rv.ci], ['failing', (rv.failed_checks || []).join(', ')],
    ['unanswered', rv.pending ? fmtInt(rv.pending) : ''], ['conflict', rv.conflict ? 'yes' : ''], ['head', rv.head ? rv.head.slice(0, 7) : ''],
    ['marked ready', rv.ready_at && fmtDateTime(rv.ready_at)], ['done', rv.done_at && fmtDateTime(rv.done_at)], ['auto-merge', pjdMergeLabel(rv.auto_merge || {})],
    ['base merged in', (rv.blocker || {}).aligned_at && fmtDateTime(rv.blocker.aligned_at)],
  ]);
  if (rv.waiting) html += `<div class="proj-label">${rv.blocker ? 'Blocked by failing checks' : 'Waiting on a person'}</div><div class="run-result">${escapeHtml(rv.waiting)}</div>`;
  if ((rv.auto_merge || {}).note) html += `<div class="proj-label">Auto-merge</div><div class="run-result">${escapeHtml(rv.auto_merge.note)}</div>`;
  const rounds = rv.rounds || [];
  if (rounds.length) html += `<div class="proj-label">Follow-up rounds</div>${rounds.map(pjdRoundHtml).join('')}`;
  return html;
}

function pjdMergeLabel(am) {
  if (am.merged_at) return 'merged by arbetern ' + timeAgo(am.merged_at);
  if (am.held) return am.held_by ? 'turned off by ' + am.held_by : 'turned off outside arbetern';
  if (am.withdrawing) return 'turning off';
  if (am.on) return am.enabled_at ? 'on since ' + fmtDateTime(am.enabled_at) : 'on';
  return am.armed_at ? 'delay started ' + timeAgo(am.armed_at) : '';
}

function pjdRoundHtml(rd) {
  const o = rd.outcome;
  const when = rd.finished_at ? timeAgo(rd.finished_at) : rd.dispatched_at ? 'started ' + timeAgo(rd.dispatched_at) : '';
  const facts = [(rd.trigger || []).join(' + '), rd.replies ? plural(rd.replies, 'answer') : '', rd.turns ? plural(rd.turns, 'turn') : '', when].filter(Boolean).map(escapeHtml).join(' · ');
  return `<div class="proj-round"><span class="tag">round ${fmtInt(rd.n)}</span> <b>${escapeHtml(o ? PJD_OUTCOMES[o.status] || o.status : rd.status)}</b>
      ${facts ? `<span class="muted">${facts}</span>` : ''}
      ${o && o.summary ? `<div class="run-result">${escapeHtml(o.summary)}</div>` : ''}${rd.error ? `<div class="run-error">${escapeHtml(rd.error)}</div>` : ''}</div>`;
}

const PJD_SESSION_STATUS = { running: 'running', dispatching: 'starting', failed: 'failed' };

// A task's sessions, first run then follow-up rounds, each linking to its live transcript.
function pjdSessionsHtml(t) {
  const list = (t.sessions || []).filter(s => sessionPath(s.session_id));
  if (!list.length) return '<span class="muted">—</span>';
  return `<span class="proj-sessions">${list.map(s => {
    const label = s.round ? 'round ' + fmtInt(s.round) : 'first run';
    const why = [PJD_SESSION_STATUS[s.status] || s.status || '', s.exit_reason || '', s.finished_at ? 'ended ' + timeAgo(s.finished_at) : s.started_at ? 'started ' + timeAgo(s.started_at) : ''].filter(Boolean).join(' · ');
    return `<a class="session-link${s.finished_at ? '' : ' live'}" href="${sessionPath(s.session_id)}" title="${escapeHtml(why)}">${escapeHtml(label)}</a>`;
  }).join('')}</span>`;
}

function pjdTaskRowsHtml(p, t, manage) {
  const key = 't:' + (t.id || '');
  const g = t.group || {};
  const maxAttempts = pjdLimit(p.limits, 'max_attempts');
  let prCell = '<span class="muted">—</span>';
  if (t.pr) {
    const n = Number(t.pr.number) || 0;
    const url = safeExternalUrl(t.pr.url);
    const text = n ? (t.repo || '') + '#' + n : 'PR';
    prCell = `${url ? `<a href="${escapeHtml(url)}" target="_blank" rel="noopener" title="${escapeHtml(t.pr.title || '')}">${text}</a>` : text} <span class="tag">${escapeHtml(t.pr.state || '')}</span>`;
  }
  if (t.ticket) prCell += ' ' + pjdTicketLink(t);
  return `<tr>
      <td>${statusPillHtml(pjdTaskStatus(t))}</td>
      <td>${pjdGroupCell(g, key)}</td>
      <td class="n">${pjdAmount(g)}</td>
      <td class="n">${fmtInt(t.attempt)}${maxAttempts ? ' / ' + fmtInt(maxAttempts) : ''}</td>
      <td>${pjdSessionsHtml(t)}</td>
      <td>${prCell}</td>
      ${timeCellHtml(t.updated_at)}
    </tr>
    <tr class="proj-more"${pjdExpanded.has(key) ? '' : ' hidden'}><td colspan="7">${pjdTaskDetailHtml(t, (p.repo || {}).owner)}</td></tr>`;
}

function pjdFinishedHtml(p, finished, manage) {
  if (!finished.length) return '';
  const counts = {};
  finished.forEach(t => { const label = pjdTaskStatus(t)[1]; counts[label] = (counts[label] || 0) + 1; });
  const summary = Object.entries(counts).map(([label, n]) => `${fmtInt(n)} ${label}`).join(' · ');
  const open = pjdExpanded.has('finished');
  return `<tbody><tr class="proj-fold"><td colspan="7"><button type="button" class="proj-fold-btn" data-action="pjd-finished" aria-expanded="${open}">${escapeHtml(plural(finished.length, 'finished task'))}</button> <span class="muted">${escapeHtml(summary)}</span></td></tr></tbody>
    <tbody class="proj-finished"${open ? '' : ' hidden'}>${finished.map(t => pjdTaskRowsHtml(p, t, manage)).join('')}</tbody>`;
}

function pjdToggleFinished(btn) {
  const body = document.querySelector('#view tbody.proj-finished');
  if (!body) return;
  body.hidden = !body.hidden;
  btn.setAttribute('aria-expanded', String(!body.hidden));
  if (body.hidden) pjdExpanded.delete('finished'); else pjdExpanded.add('finished');
}

function pjdBacklogRowsHtml(c, owner) {
  const g = (c && c.group) || {};
  const key = 'g:' + (g.fingerprint || '');
  return `<tr>
      <td>${pjdGroupCell(g, key)}</td>
      <td class="n">${pjdAmount(g)}</td>
      ${timeCellHtml(g.first_seen)}
      ${timeCellHtml(g.last_seen)}
    </tr>
    <tr class="proj-more"${pjdExpanded.has(key) ? '' : ' hidden'}><td colspan="4">${pjdGroupDetailHtml(g, owner)}</td></tr>`;
}

function pjdStatsHtml(s) {
  const decided = (s.prs_merged || 0) + (s.prs_closed || 0);
  const settled = (s.resolved || 0) + (s.recurred || 0);
  const sessions = [
    s.active_sessions ? `${fmtInt(s.active_sessions)} running` : '',
    s.failed_sessions ? `${fmtInt(s.failed_sessions)} failed` : '',
    s.no_fix ? `${fmtInt(s.no_fix)} no fix` : '',
  ].filter(Boolean).join(' · ');
  const open = [s.prs_open ? `${fmtInt(s.prs_open)} open now` : '', s.prs_done ? `${fmtInt(s.prs_done)} ready` : ''].filter(Boolean).join(' · ');
  const tiles = [
    ['Sessions', fmtInt(s.sessions), [sessions, s.rounds ? `${fmtInt(s.rounds)} follow-up` : ''].filter(Boolean).join(' · ')],
    ['PRs opened', fmtInt(s.prs_opened), open],
    ['Merged', fmtInt(s.prs_merged), s.lines_changed ? `${fmtInt(s.lines_changed)} lines changed` : ''],
    ['Closed unmerged', fmtInt(s.prs_closed), ''],
    ['Merge rate', projRate(s.merge_rate, decided), decided ? `of ${plural(decided, 'decided PR')}` : 'no PR decided yet'],
    ['Median time to merge', fmtHours(s.median_merge_hours), s.median_session_minutes ? `median session ${fmtHours(s.median_session_minutes / 60)}` : ''],
    ['Resolved', fmtInt(s.resolved), 'stayed quiet after the merge'],
    ['Recurred', fmtInt(s.recurred), 'came back after the merge'],
    ['Resolution rate', projRate(s.resolution_rate, settled), settled ? `of ${fmtInt(settled)} settled` : 'no fix settled yet'],
    ['Backlog', fmtInt(s.backlog), s.error_groups ? `${fmtInt(s.error_groups)} tracked` : ''],
  ];
  return `<div class="stats proj-stats">${tiles.map(([k, v, note]) => `<div class="stat"><div class="k">${escapeHtml(k)}</div><div class="v">${escapeHtml(v)}</div>${note ? `<div class="proj-stat-note">${escapeHtml(note)}</div>` : ''}</div>`).join('')}</div>`;
}

function pjdChartHtml(s) {
  const days = fillDays((s.daily || []).map(d => ({ ...d, key: d.date })), 30, key => ({ key, opened: 0, merged: 0 }));
  const max = Math.max(1, ...days.map(d => Math.max(d.opened || 0, d.merged || 0)));
  const height = v => (v ? Math.max(4, v / max * 100).toFixed(1) : 0);
  const total = k => days.reduce((n, d) => n + (d[k] || 0), 0);
  if (!total('opened') && !total('merged')) {
    return `<section class="panel proj-chart-panel"><h2>Pull requests by day <small>last 30 days</small></h2>${emptyHtml('No pull request was opened or merged in the last 30 days.')}</section>`;
  }
  const cols = days.map(d => `<div class="proj-day"><i class="proj-o" data-css="height:${height(d.opened)}%"></i><i class="proj-m" data-css="height:${height(d.merged)}%"></i><span>${escapeHtml(d.key)} · ${fmtInt(d.opened)} opened · ${fmtInt(d.merged)} merged</span></div>`).join('');
  return `<section class="panel proj-chart-panel">
      <h2>Pull requests by day <small>last 30 days · ${fmtInt(total('opened'))} opened · ${fmtInt(total('merged'))} merged</small>
        <span class="proj-legend"><span><i class="proj-o"></i>Opened</span><span><i class="proj-m"></i>Merged</span></span></h2>
      <div class="proj-bars">${cols}</div>
      <div class="axis"><span>${escapeHtml(days[0].key)}</span><span>${escapeHtml(days[days.length - 1].key)}</span></div>
    </section>`;
}

function pjdSitesMetaHtml(sig) {
  const sites = pjSites(sig);
  return metaItemHtml('Datadog site', sites.length ? sites.map(x => x.toUpperCase()).join(' + ') : '—');
}

function pjdAlertsMetaHtml(sig, wide) {
  return metaItemHtml('Severities', (sig.severities || []).length ? sig.severities.join(', ') : 'all')
    + metaItemHtml('Ecosystems', (sig.ecosystems || []).length ? sig.ecosystems.join(', ') : 'all')
    + (sig.pattern ? wide('Pattern', `<code>${escapeHtml(sig.pattern)}</code>`) : metaItemHtml('Pattern', 'none'));
}

function pjdJiraMetaHtml(sig, wide) {
  return metaItemHtml('On merge', sig.done_on_merge ? 'moves the issue to Done' : 'leaves the issue as it is')
    + wide('JQL', `<code>${escapeHtml(sig.query || '—')}</code>`);
}

function pjdLogsMetaHtml(sig, wide) {
  return metaItemHtml('First scan', 'last ' + (sig.lookback || '24h'))
    + wide('Datadog query', `<code>${escapeHtml(sig.query || '—')}</code>`)
    + (sig.pattern ? wide('Pattern', `<code>${escapeHtml(sig.pattern)}</code>`) : metaItemHtml('Pattern', 'none'))
    + (sig.group_pattern ? wide('Group pattern', `<code>${escapeHtml(sig.group_pattern)}</code>`) : '');
}

function pjdMetricsMetaHtml(sig, wide) {
  const ev = sig.evidence;
  const attrs = ev ? Object.entries(ev.attributes || {}).map(([k, v]) => `${k} → ${v}`).join(', ') : '';
  return metaItemHtml('Window', 'last ' + (sig.window || '48h'))
    + metaItemHtml('Thresholds', [sig.threshold ? 'sum over ' + fmtInt(sig.threshold) : '', sig.share_threshold ? 'share over ' + pct(sig.share_threshold * 100) : ''].filter(Boolean).join(' or ') || '—')
    + metaItemHtml('Spare capacity', sig.fill ? 'largest series under threshold' : 'unused')
    + wide('Metric query', `<code>${escapeHtml(sig.query || '—')}</code>`)
    + (sig.kept_query ? wide('Kept query', `<code>${escapeHtml(sig.kept_query)}</code>`) : '')
    + (sig.pattern ? wide('Pattern', `<code>${escapeHtml(sig.pattern)}</code>`) : '')
    + (ev ? wide('Evidence', `<code>${escapeHtml(ev.query || '')}</code><div class="sub">${escapeHtml([attrs, ev.group_by ? 'cause from ' + ev.group_by : '', (ev.fields || []).length ? 'samples keep ' + ev.fields.join(', ') : ''].filter(Boolean).join(' · '))}</div>`) : '');
}

function listNames(data, ids) {
  if (!data || !data.list) return ids || [];
  return (ids || []).map(id => {
    const x = data.list.find(e => e.id === id);
    if (!x) return id + ' (deleted)';
    return x.enabled === false ? x.name + ' (disabled)' : x.name;
  });
}

function pjdMetaHtml(p) {
  const r = p.repo || {}, sig = p.signal || {}, se = p.session || {}, l = p.limits || {}, rv = p.review || {};
  const repoUrl = r.owner ? safeExternalUrl(`https://github.com/${encodeURIComponent(r.owner)}${r.name ? '/' + encodeURIComponent(r.name) : ''}`) : '';
  const wide = (label, html) => `<div class="meta-item proj-wide"><div class="label">${escapeHtml(label)}</div><div class="value">${html}</div></div>`;
  const kind = pjSignal(sig.type);
  const merge = rv.auto_merge ? `auto-merge after ${fmtInt(rv.auto_merge_delay_minutes || 30)}m (${rv.merge_method || 'squash'})${rv.code_owner_stand_in ? `, ${rv.code_owner_stand_in} stands in for code owners` : ''}` : '';
  const follow = rv.follow_up ? [rv.draft ? 'drafts' : '', `${fmtInt(rv.max_rounds)} rounds`, `quiet ${fmtInt(rv.settle_minutes)}m`, rv.description_check ? `description check ${rv.description_check}` : '', merge].filter(Boolean).join(' · ') : 'off';
  const skills = listNames(skillsData, p.skills);
  const connectors = listNames(mcpData, p.connectors);
  return `<div class="meta-grid proj-meta">
      <div class="meta-item"><div class="label">${r.name ? 'Repository' : 'Repositories'}</div><div class="value">${repoUrl ? `<a href="${escapeHtml(repoUrl)}" target="_blank" rel="noopener">${escapeHtml(pjdRepoLabel(r))}</a>` : '—'}</div></div>
      ${metaItemHtml('Base branch', r.name ? (r.base_branch || '—') : 'each repository’s default')}
      ${kind.source(sig)}
      ${metaItemHtml('Interval', p.interval ? 'every ' + p.interval : '—')}
      ${metaItemHtml('Runs as', p.run_as || PROJECT_RUN_AS)}
      ${metaItemHtml('Model', se.model || 'deployment default')}
      ${metaItemHtml('Max turns', fmtInt(se.max_turns || 200))}
      ${metaItemHtml('Follow-through', follow)}
      ${metaItemHtml('Slack channel', (p.notify || {}).slack_channel || 'none')}
      ${metaItemHtml('Created by', '—', p.created_by && personHtml(p.created_by))}
      ${metaItemHtml('Created', fmtDateTime(p.created_at))}
      ${metaItemHtml('Last tick', p.last_tick ? fmtDateTime(p.last_tick) : '—')}
      ${wide('Skills', skills.length ? `<div class="chip-row">${skills.map(n => `<span class="chip">${escapeHtml(n)}</span>`).join('')}</div>` : '<span class="muted">none</span>')}
      ${wide('Connectors', connectors.length ? `<div class="chip-row">${connectors.map(n => `<span class="chip">${escapeHtml(n)}</span>`).join('')}</div>` : '<span class="muted">none</span>')}
      ${pjdConventionsText(p.conventions) ? wide('Conventions', `<code>${escapeHtml(pjdConventionsText(p.conventions))}</code>`) : ''}
      ${kind.meta(sig, wide)}
      ${wide('Limits', `<div class="chip-row">${PJD_LIMITS.map(([k, label]) => `<span class="chip">${escapeHtml(label)} <b>${fmtInt(pjdLimit(l, k))}</b></span>`).join('')}</div>`)}
    </div>`;
}

function pjdNoteHtml(n, manage) {
  const src = PJD_NOTE_SOURCES.includes(n.source) ? n.source : 'session';
  const meta = [n.by && personHtml(n.by), n.task ? escapeHtml('task ' + n.task) : '', n.at ? escapeHtml(timeAgo(n.at)) : ''].filter(Boolean).join(' · ');
  return `<div class="proj-note">
      <span class="tag proj-src-${src}">${escapeHtml(n.source || src)}</span>
      <div><div class="proj-note-text">${escapeHtml(n.text)}</div>${meta ? `<div class="proj-note-meta" title="${escapeHtml(n.at ? fmtDateTime(n.at) : '')}">${meta}</div>` : ''}</div>
      ${manage && n.id ? `<button class="btn-mini danger" type="button" data-action="pjd-delete-note" data-note="${escapeHtml(n.id)}">Delete</button>` : ''}
    </div>`;
}

function pjdMemoryHtml(p, manage) {
  const notes = p.memory || [];
  const add = manage ? '<button class="btn-mini h2-btn" type="button" data-action="pjd-add-note">Add note</button>' : '';
  const body = notes.length
    ? `<div class="proj-notes">${notes.map(n => pjdNoteHtml(n, manage)).join('')}</div>`
    : emptyHtml(p.state_error ? 'Project memory could not be loaded.' : 'No notes yet. Admin notes, lessons sessions record and feedback from closed pull requests collect here and go into every work order.');
  return `<section class="panel"><h2>Project memory <small>${notes.length ? plural(notes.length, 'note') : ''}</small>${add}</h2>${body}</section>`;
}

function renderProjectDetail(root, p) {
  const key = p.id;
  if (root.dataset.rendered !== key) pjdExpanded.clear();
  root.dataset.rendered = key;
  const s = p.stats || {};
  const r = p.repo || {};
  const tasks = p.tasks || [];
  const backlog = p.backlog || [];
  const inFlight = tasks.filter(t => (pjdTaskState(t) || {}).inFlight).length;
  const manage = canManage();
  view.ctx.title(p.name || p.id);

  const tags = `${statusPillHtml(projStatus(p))}
    ${r.owner ? `<span class="tag" title="${r.name ? 'repository and base branch' : 'owner and the repositories sessions may change'}">${escapeHtml(pjdRepoLabel(r))}${r.name && r.base_branch ? '@' + escapeHtml(r.base_branch) : ''}</span>` : ''}
    ${p.interval ? `<span class="tag" title="tick interval">every ${escapeHtml(p.interval)}</span>` : ''}
    ${isManaged(p) ? MANAGED_TAG : ''}
    <span class="tag" title="project id">${escapeHtml(p.id)}</span>`;
  const actions = (manage ? `
    <button class="btn-mini primary" type="button" data-action="pjd-run"${p.enabled ? '' : ' disabled'} title="${p.enabled ? 'Scan, sync pull requests and dispatch now, outside the interval.' : 'Resume the project before running it.'}">Run now</button>
    <button class="btn-mini" type="button" data-action="pjd-toggle" title="${p.enabled ? 'Stop ticking; running sessions finish on their own.' : 'Start ticking again.'}">${p.enabled ? 'Pause' : 'Resume'}</button>` : '')
    + (manage && !isManaged(p) ? '<button class="btn-mini" type="button" data-action="pjd-edit">Edit</button><button class="btn-mini danger" type="button" data-action="pjd-delete">Delete</button>' : '');

  let banners = '';
  if (!p.enabled && p.disabled_reason) {
    const reason = p.disabled_reason.replace(/^auto-disabled\s+/i, '');
    banners += `<div class="detail-banner danger"><strong>Auto-disabled${reason === p.disabled_reason ? '.' : ''}</strong> ${escapeHtml(reason)}<br>Resume the project once the cause is fixed.</div>`;
  }
  if (p.state_error) banners += `<div class="detail-banner danger"><strong>Project state could not be loaded.</strong> Tasks, backlog and memory are missing from this view: ${escapeHtml(p.state_error)}</div>`;
  if (p.last_error && !(p.disabled_reason && p.disabled_reason.includes(p.last_error))) {
    banners += `<div class="detail-banner danger"><strong>Last tick failed</strong>${p.last_tick ? ' (' + escapeHtml(fmtDateTime(p.last_tick)) + ')' : ''}: ${escapeHtml(p.last_error)}</div>`;
  }

  if (isManaged(p)) banners += gitopsBannerHtml('projects', view.gitops, p);

  const kind = pjSignal((p.signal || {}).type);
  const finished = tasks.filter(pjdFinished);
  const tasksBody = tasks.length
    ? `<div class="list-scroll" data-scroll="tasks"><table class="data-table"><thead><tr>
        <th>Status</th><th>${kind.noun}</th><th class="n">${kind.count}</th><th class="n">Attempt</th><th>Sessions</th><th>Pull request</th><th>Updated</th>
      </tr></thead><tbody>${tasks.filter(t => !pjdFinished(t)).map(t => pjdTaskRowsHtml(p, t, manage)).join('')}</tbody>${pjdFinishedHtml(p, finished, manage)}</table></div>`
    : emptyHtml(p.state_error ? 'Tasks could not be loaded.' : (s.sessions || 0) + (s.failed_sessions || 0) > 0
      ? `No open or recent tasks. Finished tasks leave this list ${plural(pjdLimit(p.limits, 'task_retention_days'), 'day')} after they end; the statistics above still count them.`
      : `No sessions dispatched yet. When ${kind.finds} and the limits allow, its task shows up here.`);
  const backlogBody = backlog.length
    ? `<div class="list-scroll" data-scroll="backlog"><table class="data-table"><thead><tr>
        <th>${kind.noun}</th><th class="n">${kind.count}</th><th>First seen</th><th>Last seen</th>
      </tr></thead><tbody>${backlog.map(c => pjdBacklogRowsHtml(c, r.owner)).join('')}</tbody></table></div>`
    : emptyHtml(p.state_error ? 'The backlog could not be loaded.' : 'Nothing is waiting for a session.');
  const held = backlog.length ? pjdHeldBy(p, s, tasks) : '';
  const waiting = backlog.length
    ? `${s.backlog > backlog.length ? `top ${fmtInt(backlog.length)} of ${fmtInt(s.backlog)}` : fmtInt(backlog.length)} waiting for capacity${held ? ' · ' + escapeHtml(held) : ''}`
    : '';
  const goal = `<section class="panel"><h2>Goal</h2><div class="report proj-doc">${renderMarkdownDoc(p.goal || '')}</div>
      ${p.instructions ? `<h2 class="proj-subhead">Instructions</h2><div class="report proj-doc">${renderMarkdownDoc(p.instructions)}</div>` : ''}</section>`;

  // Polling repaints the whole page; keep scroll positions and keyboard focus where the reader left them.
  const scrolls = [...root.querySelectorAll('[data-scroll]')].map(el => [el.dataset.scroll, el.scrollTop, el.scrollLeft]);
  const focused = root.contains(document.activeElement) ? document.activeElement : null;
  const focusSel = focused && ['data-key', 'data-note', 'data-action']
    .filter(a => focused.hasAttribute(a)).map(a => `[${a}="${CSS.escape(focused.getAttribute(a))}"]`)[0];
  root.innerHTML = detailHeadHtml({ parent: 'projects', parentTitle: 'Projects', name: p.name || p.id, description: p.description, tags, actions })
    + banners
    + pjdStatsHtml(s)
    + pjdChartHtml(s)
    + pjdMetaHtml(p)
    + `<div class="detail-stack">
      <section class="panel"><h2>Tasks <small>${tasks.length ? plural(tasks.length, 'task') : ''}${inFlight ? ` · ${fmtInt(inFlight)} in flight` : ''}</small></h2>${tasksBody}</section>
      <section class="panel"><h2>Backlog <small>${waiting}</small></h2>${backlogBody}</section>
      ${pjdMemoryHtml(p, manage)}
      ${goal}
    </div>
    <div class="detail-foot">Refreshed ${escapeHtml(new Date().toLocaleTimeString())} · updates every ${s.active_sessions > 0 ? '10' : '30'} seconds</div>`;
  scrolls.forEach(([k, top, left]) => {
    const el = root.querySelector(`[data-scroll="${k}"]`);
    if (el) { el.scrollTop = top; el.scrollLeft = left; }
  });
  const refocus = focusSel && root.querySelector(focusSel);
  if (refocus) refocus.focus({ preventScroll: true });
}

function pjdToggleRow(btn) {
  const more = btn.closest('tr').nextElementSibling;
  if (!more || !more.classList.contains('proj-more')) return;
  more.hidden = !more.hidden;
  btn.setAttribute('aria-expanded', String(!more.hidden));
  if (more.hidden) pjdExpanded.delete(btn.dataset.key); else pjdExpanded.add(btn.dataset.key);
}


function pjdAddNote() {
  const p = view.item;
  if (!p) return;
  openForm({
    title: 'Add a note',
    subtitle: p.name || p.id,
    saveLabel: 'Add note',
    html: formField('Note', '<textarea class="form-textarea proj-textarea" id="pjn-text" maxlength="500" placeholder="The HTTP client already retries timeouts; do not wrap it in another retry loop."></textarea>',
      'Up to 500 characters. Admin notes go into every work order, ahead of what sessions have learned.'),
    onSave: async () => {
      const text = formValue('pjn-text');
      if (!text) throw new Error('Write the note first.');
      await api.post(`/api/projects/${encodeURIComponent(p.id)}/memory`, { text });
      await loadDetail(view.ctx, true);
    },
  });
}

async function pjdDeleteNote(noteId, btn) {
  const p = view.item;
  if (!p || !noteId) return;
  if (!(await uiConfirm('Work orders stop including it.', { title: 'Delete this note?', tone: 'danger', okLabel: 'Delete' }))) return;
  btn.disabled = true;
  try {
    await api.del(`/api/projects/${encodeURIComponent(p.id)}/memory/${encodeURIComponent(noteId)}`);
  } catch (err) {
    await uiError('The note was not deleted', err);
  }
  await loadDetail(view.ctx, true);
}

/* Project editor, shared by New project and Edit */
async function projectForm(p) {
  const isNew = !p;
  // A fresh list, so a skill created since the page loaded is not taken for a deleted one.
  const ctx = view.ctx;
  const [sk, mc] = await Promise.all([api.settle(api.get('/api/skills', { revalidate: true })), api.settle(api.get('/api/mcp', { revalidate: true }))]);
  if (!ctx.alive()) return;
  skillsData = sk.error ? null : { list: sk.data || [] };
  mcpData = mc.error ? null : { list: mc.data || [] };
  const r = (p && p.repo) || {}, sig = (p && p.signal) || {}, se = (p && p.session) || {}, l = (p && p.limits) || {}, rv = (p && p.review) || {}, nt = (p && p.notify) || {};
  const input = pjfInput, check = pjfCheck, code = PJF_CODE;
  const current = pjSignalKey(sig.type);
  const stored = (p && p.skills) || [];
  const chosen = new Set(stored);
  const loaded = !!(skillsData && skillsData.list);
  const list = loaded ? skillsData.list : [];
  // Disabled skills the project already names stay selectable, so an unrelated edit cannot drop them; without the list, its skills are kept by id.
  const skills = loaded ? list.filter(s => s.kind === 'builtin' || s.enabled !== false || chosen.has(s.id)) : stored.map(id => ({ id, name: id }));
  const missing = loaded ? stored.filter(id => !list.some(s => s.id === id)) : [];
  const skillChips = (skills.length
    ? `<div class="chip-select" id="pjf-skills">${skills.map(s => `<button type="button" class="chip${chosen.has(s.id) ? ' on' : ''}" data-action="chip-toggle" data-id="${escapeHtml(s.id)}">${escapeHtml(s.name)}${s.enabled === false ? ' <span class="muted">(disabled)</span>' : ''}</button>`).join('')}</div>`
    : '<div class="muted">No stored skills yet. Add them on the Skills and instructions page.</div>')
    + (loaded ? '' : '<div class="form-hint">The skills list could not be loaded, so the project keeps the skills it has.</div>')
    + (missing.length ? `<div class="form-hint">${missing.length === 1 ? 'One skill this project names no longer exists and is' : missing.length + ' skills this project names no longer exist and are'} dropped when you save.</div>` : '');
  const storedC = (p && p.connectors) || [];
  const chosenC = new Set(storedC);
  const loadedC = !!(mcpData && mcpData.list);
  const listC = loadedC ? mcpData.list : [];
  const conns = loadedC ? listC.filter(c => chosenC.has(c.id) || c.enabled !== false) : storedC.map(id => ({ id, name: id }));
  const missingC = loadedC ? storedC.filter(id => !listC.some(c => c.id === id)) : [];
  const connectorChips = (conns.length
    ? `<div class="chip-select" id="pjf-connectors">${conns.map(c => `<button type="button" class="chip${chosenC.has(c.id) ? ' on' : ''}" data-action="chip-toggle" data-id="${escapeHtml(c.id)}">${escapeHtml(c.name)}${c.enabled === false ? ' <span class="muted">(disabled)</span>' : ''}</button>`).join('')}</div>`
    : '<div class="muted">No connector exists yet. Add one on the Connectors page.</div>')
    + (loadedC ? '' : '<div class="form-hint">The connector list could not be loaded, so the project keeps the connectors it has.</div>')
    + (missingC.length ? `<div class="form-hint">${missingC.length === 1 ? 'One connector this project names no longer exists and is' : missingC.length + ' connectors this project names no longer exist and are'} dropped when you save.</div>` : '');
  const limits = PJD_LIMITS.map(([k, label, min, max, def, hint]) => formField(escapeHtml(label),
    `<input class="form-input" id="pjf-l-${k}" type="number" min="${min}" max="${max}" step="1" inputmode="numeric" value="${l[k] ? escapeHtml(l[k]) : ''}" placeholder="${def}">`,
    `${min}–${max}, default ${def}${hint ? '. ' + escapeHtml(hint) : ''}`)).join('');
  openForm({
    title: isNew ? 'New project' : 'Edit project',
    subtitle: isNew ? 'Sessions keep fixing what Datadog, Dependabot or a Jira query finds, in one repository or across an organisation' : (p.name || p.id),
    saveLabel: isNew ? 'Create project' : 'Save changes',
    html: formField('Name', input('pjf-name', p && p.name, ' maxlength="80" placeholder="Fix production errors"'))
      + formField('Description', input('pjf-desc', p && p.description, ' maxlength="240" placeholder="One line on what this project covers"'))
      + formField('Goal', `<textarea class="form-textarea proj-textarea" id="pjf-goal" maxlength="4000" placeholder="Fix the root cause of each production error with the smallest change that makes it stop.">${escapeHtml((p && p.goal) || '')}</textarea>`, 'Every work order starts with it.')
      + formField('Instructions', `<textarea class="form-textarea proj-textarea" id="pjf-instructions" maxlength="8000" placeholder="Optional. Conventions the sessions should follow in this repository.">${escapeHtml((p && p.instructions) || '')}</textarea>`)
      + formField('Skills', skillChips, 'Pinned to every session of this project, which loads the first four. A stored skill’s instructions also go into every work order.')
      + formField('Connectors', connectorChips, 'Sessions may call the tools of these connectors as far as the service principal below is granted them in the access policy.')
      + formField('Runs as', input('pjf-run-as', p && p.run_as, ` placeholder="${PROJECT_RUN_AS}"` + code), `The service principal the sessions act as; it must exist under <code>services</code> in the access policy. Empty uses <code>${PROJECT_RUN_AS}</code>.`)
      + '<div class="form-section">Repository</div>'
      + `<div class="form-grid3">${formField('Owner', input('pjf-owner', r.owner, ' placeholder="owner"' + code))}${formField('Name', input('pjf-repo', r.name, ' placeholder="repo"' + code), 'Empty with repository patterns: the organization’s repositories.')}${formField('Base branch', input('pjf-base', r.base_branch, ' placeholder="main"' + code), isNew ? 'Empty uses the default branch.' : '')}</div>`
      + formField('Repository patterns', input('pjf-include', (r.include || []).join(', '), ' maxlength="1000" placeholder="api-*, *-service"' + code), 'Leave Name and Base branch empty and list name patterns, comma-separated: each session picks the matching repository the problem lives in and works on its default branch.')
      + '<div class="form-section">Signal</div>'
      + formField('Signal', `<select class="form-input" id="pjf-type" data-change="pjf-signal">${Object.entries(PJ_SIGNALS).map(([type, k]) => `<option value="${type}"${type === current ? ' selected' : ''}>${k.option}</option>`).join('')}</select>`)
      + Object.entries(PJ_SIGNALS).map(([type, k]) => `<div data-signal="${type}"${type === current ? '' : ' hidden'}>${k.fields(sig, type === current)}</div>`).join('')
      + '<div class="form-section">Sessions</div>'
      + `<div class="form-grid3">${formField('Model', input('pjf-model', se.model, ' maxlength="100" placeholder="deployment default"' + code), 'A model family such as sonnet or opus, which runs on its newest release, or a model id.')}${formField('Max turns', input('pjf-turns', se.max_turns || '', ' type="number" min="10" max="500" step="1" inputmode="numeric" placeholder="200"'), '10–500 per session.')}${formField('Check every', input('pjf-interval', p && p.interval, ' placeholder="15m"' + code), '5m to 24h.')}</div>`
      + '<div class="form-section">Pull requests</div>'
      + check('pjf-follow', rv.follow_up, 'Follow each pull request: answer failing checks and review comments until it is ready')
      + check('pjf-draft', rv.draft, 'Open pull requests as drafts and mark them ready once nothing is left')
      + `<div class="form-grid2">${formField('Follow-up rounds', input('pjf-rounds', rv.max_rounds || '', ' type="number" min="1" max="10" step="1" inputmode="numeric" placeholder="5"'), 'Sessions per pull request, 1–10.')}${formField('Quiet minutes', input('pjf-settle', rv.settle_minutes || '', ' type="number" min="5" max="240" step="1" inputmode="numeric" placeholder="15"'), 'Nothing new for this long before a pull request counts as ready.')}</div>`
      + formField('Description check', input('pjf-dcheck', rv.description_check, ' maxlength="200" placeholder="CI / review"' + code), 'Optional. A check that reads the description, such as an automated review, named as the pull request lists it. When a follow-up round changes only the description, arbetern re-runs that check’s workflow.')
      + check('pjf-automerge', rv.auto_merge, 'Turn on auto-merge once a ready pull request stays unchanged for the delay')
      + `<div class="form-grid2">${formField('Auto-merge delay, minutes', input('pjf-merge-delay', rv.auto_merge_delay_minutes || '', ' type="number" min="5" max="1440" step="1" inputmode="numeric" placeholder="30"'), '5–1440. New changes, a new check result or a comment start it over, and arbetern checks once more before turning auto-merge on.')}${formField('Merge method', `<select class="form-input" id="pjf-merge-method">${['squash', 'rebase', 'merge'].map(m => `<option value="${m}"${(rv.merge_method || 'squash') === m ? ' selected' : ''}>${m}</option>`).join('')}</select>`, 'One the repository allows.')}</div>`
      + formField('Code-owner stand-in', input('pjf-standin', rv.code_owner_stand_in, ' maxlength="50" placeholder="ci-reviewer[bot]"' + code), 'Optional. A GitHub App whose approval of the current changes stands in for a code owner’s review: arbetern merges past that rule once every other rule holds. Needs arbetern’s GitHub App on the bypass list of the rulesets that ask for code owners.')
      + formField('Slack channel', input('pjf-slack', nt.slack_channel, ' maxlength="13" placeholder="C0123456789"' + code), 'Optional channel id. It hears about new pull requests, questions, blocked and ready ones, auto-merge, merges, and an automatic pause.')
      + `<details class="form-more"><summary>Limits</summary><div class="form-grid2">${limits}</div></details>`
      + `<label class="check-row"><input type="checkbox" id="pjf-enabled"${!p || p.enabled ? ' checked' : ''}> Enabled</label>`,
    onSave: async () => {
      const body = pjfBody(isNew);
      if (isNew) {
        const res = await api.post('/api/projects', body);
        const pid = safeId(res && res.id);
        if (pid) ctx.go('/ui/project/' + pid);
        return;
      }
      const changes = pjfChanges(p, body);
      if (!Object.keys(changes).length) return;
      await api.patch('/api/projects/' + encodeURIComponent(p.id), changes);
      await loadDetail(ctx, true);
    },
  });
}

function pjfSignalType(type) {
  document.querySelectorAll('#form-body [data-signal]').forEach(el => { el.hidden = el.dataset.signal !== type; });
}

const PJF_CODE = ' autocapitalize="off" spellcheck="false"';
function pjfInput(id, value, attrs) { return `<input class="form-input" id="${id}" value="${escapeHtml(value == null ? '' : value)}"${attrs || ''}>`; }
function pjfCheck(id, on, label) { return `<label class="check-row"><input type="checkbox" id="${id}"${on ? ' checked' : ''}> ${label}</label>`; }

function pjfLogFields(sig, current) {
  const sites = current && pjSites(sig).length ? pjSites(sig) : ['us'];
  return `<div class="form-grid2">${formField('Sites', `<div class="chip-row">${pjfCheck('pjf-lsite-us', sites.includes('us'), 'US')}${pjfCheck('pjf-lsite-eu', sites.includes('eu'), 'EU')}</div>`, 'Every site is searched each scan; the same group on both is one group.')}${formField('First scan', pjfInput('pjf-lookback', sig.lookback, ' placeholder="24h"' + PJF_CODE), 'How far back the first scan looks, 1h to 168h.')}</div>`
    + formField('Query', pjfInput('pjf-query', current ? sig.query : '', ' maxlength="1000" placeholder="service:example status:error"' + PJF_CODE), 'Log search query. Matching errors are grouped by service, error kind, message and top stack frame.')
    + formField('Pattern', pjfInput('pjf-pattern', current ? sig.pattern : '', ' maxlength="500" placeholder="(?i)timeout|KeyError"' + PJF_CODE), 'Optional regular expression. A group is kept when it matches the error kind, the message or a sample.')
    + formField('Group pattern', pjfInput('pjf-gpattern', current ? sig.group_pattern : '', ' maxlength="500" placeholder="(\\w+Warning): ([^.]{1,80})"' + PJF_CODE), 'Optional regular expression over the message. Events it matches are grouped by the text of its capture groups, whatever the service.');
}

function pjfMetricFields(sig, current) {
  const sites = current ? sig.sites || [] : ['us'];
  const ev = sig.evidence || {};
  const attrLines = Object.entries(ev.attributes || {}).map(([k, v]) => `${k} = ${v}`).join('\n');
  return `<div class="form-grid2">${formField('Sites', `<div class="chip-row">${pjfCheck('pjf-site-us', sites.includes('us'), 'US')}${pjfCheck('pjf-site-eu', sites.includes('eu'), 'EU')}</div>`)}${formField('Window', pjfInput('pjf-window', sig.window, ' placeholder="48h"' + PJF_CODE), 'Each series is summed over this window, 1h to 168h.')}</div>`
    + formField('Metric query', pjfInput('pjf-mquery', current ? sig.query : '', ' maxlength="1000" placeholder="sum:jobs.failed{env:prod} by {service,customer}.rollup(sum, 3600)"' + PJF_CODE), 'What went wrong, grouped into series with by {…}. Every point of a series is added up.')
    + formField('Kept query', pjfInput('pjf-kept', sig.kept_query, ' maxlength="1000" placeholder="sum:jobs.succeeded{env:prod} by {service,customer}.rollup(sum, 3600)"' + PJF_CODE), 'Optional. What the same series handled correctly; it gives each series a share.')
    + `<div class="form-grid2">${formField('Sum threshold', pjfInput('pjf-threshold', sig.threshold || '', ' type="number" min="0" step="any" placeholder="0"'), 'A series breaches when its sum is above this. 0 turns it off.')}${formField('Share threshold, %', pjfInput('pjf-share', sig.share_threshold ? +(sig.share_threshold * 100).toFixed(4) : '', ' type="number" min="0" max="99.99" step="any" placeholder="0"'), 'A series breaches when its share is above this. Needs a kept query.')}</div>`
    + formField('Pattern', pjfInput('pjf-mpattern', current ? sig.pattern : '', ' maxlength="500" placeholder="customer:(?:acme|globex)"' + PJF_CODE), 'Optional regular expression over a series’ tags.')
    + pjfCheck('pjf-fill', sig.fill, 'Use spare capacity on the largest series under every threshold')
    + formField('Evidence query', pjfInput('pjf-ev-query', ev.query, ' maxlength="1000" placeholder="env:prod status:error"' + PJF_CODE), 'Optional. Logs that explain a series, fetched when its session starts.')
    + formField('Evidence attributes', `<textarea class="form-textarea proj-attrs" id="pjf-ev-attrs" rows="3"${PJF_CODE} placeholder="service = @service\ncustomer = @usr.org">${escapeHtml(attrLines)}</textarea>`, 'One metric tag = log attribute per line. Narrows the evidence query to each series.')
    + `<div class="form-grid2">${formField('Cause facet', pjfInput('pjf-ev-group', ev.group_by, ' placeholder="@error.kind"' + PJF_CODE), 'Optional. Its most frequent value is the dominant cause.')}${formField('Sample fields', pjfInput('pjf-ev-fields', (ev.fields || []).join(', '), ' placeholder="@error.message, @error.stack"' + PJF_CODE), 'Optional. Attributes kept in samples; empty keeps them all.')}</div>`;
}

function pjfAlertFields(sig, current) {
  const severities = current ? sig.severities || [] : [];
  return formField('Severities', `<div class="chip-row">${PJF_SEVERITIES.map(s => pjfCheck('pjf-sev-' + s, severities.includes(s), s)).join('')}</div>`, 'None ticked takes every severity. Each repository’s open alerts are read every hour and grouped by package.')
    + formField('Ecosystems', pjfInput('pjf-ecosystems', current ? (sig.ecosystems || []).join(', ') : '', ' maxlength="200" placeholder="pip, npm"' + PJF_CODE), 'Optional, comma-separated. Empty takes every ecosystem.')
    + formField('Pattern', pjfInput('pjf-apattern', current ? sig.pattern : '', ' maxlength="500" placeholder="^(requests|jinja2)$|^services/"' + PJF_CODE), 'Optional regular expression. An alert is kept when it matches its package name or its manifest path.');
}

function pjfJiraFields(sig, current) {
  return formField('JQL', `<textarea class="form-textarea proj-attrs" id="pjf-jql" rows="3" maxlength="1000"${PJF_CODE} placeholder="project = ABC AND labels = autofix AND statusCategory != Done ORDER BY priority DESC">${escapeHtml(current ? sig.query || '' : '')}</textarea>`, 'Every issue it finds is one task, read every hour in the query’s order. The issue is the pull request’s ticket, so conventions can name branches and titles with {ticket}.')
    + pjfCheck('pjf-jdone', current && sig.done_on_merge, 'Move the issue to Done once its pull request merges');
}

function pjfRepoShape(r) {
  const include = [...new Set((r.include || []).map(x => String(x).trim().toLowerCase()).filter(Boolean))];
  const out = { owner: r.owner || '', name: r.name || '', base_branch: r.base_branch || '' };
  if (include.length) out.include = include;
  return out;
}

function pjSites(sig) {
  return sig.sites && sig.sites.length ? sig.sites : [sig.site].filter(Boolean);
}

// Matches the server's normalized form, so an unchanged signal compares equal and is not sent.
function pjfSignalShape(sig) { return pjSignal(sig.type).shape(sig); }

function pjfAlertsShape(sig) {
  const severities = PJF_SEVERITIES.filter(s => (sig.severities || []).includes(s));
  const ecosystems = [...new Set((sig.ecosystems || []).map(x => String(x).trim().toLowerCase()).filter(Boolean))].sort();
  return { type: 'dependabot', severities, ecosystems, pattern: sig.pattern || '' };
}

function pjfJiraShape(sig) {
  return { type: 'jira', query: sig.query || '', done_on_merge: !!sig.done_on_merge };
}

function pjfLogsShape(sig) {
  return { type: 'datadog', sites: pjSites(sig), query: sig.query || '', pattern: sig.pattern || '', group_pattern: sig.group_pattern || '', lookback: sig.lookback || '' };
}

function pjfMetricsShape(sig) {
  const out = {
    type: 'datadog_metrics', sites: sig.sites || [], query: sig.query || '', kept_query: sig.kept_query || '', window: sig.window || '',
    threshold: sig.threshold || 0, share_threshold: sig.share_threshold || 0, fill: !!sig.fill, pattern: sig.pattern || '',
  };
  const ev = sig.evidence;
  if (ev && (ev.query || Object.keys(ev.attributes || {}).length)) {
    out.evidence = { query: ev.query || '', attributes: Object.fromEntries(Object.entries(ev.attributes || {}).sort()), group_by: ev.group_by || '', fields: ev.fields || [] };
  }
  return out;
}

function pjfAttributes(textValue) {
  const out = {};
  for (const line of textValue.split('\n')) {
    if (!line.trim()) continue;
    const at = line.indexOf('=');
    if (at < 1) throw new Error(`Evidence attributes: “${line.trim()}” is not tag = @attribute.`);
    out[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return out;
}

function pjfReadAlerts() {
  return {
    type: 'dependabot', severities: PJF_SEVERITIES.filter(s => document.getElementById('pjf-sev-' + s).checked),
    ecosystems: formValue('pjf-ecosystems').split(','), pattern: formValue('pjf-apattern'),
  };
}

function pjfReadJira() {
  return { type: 'jira', query: formValue('pjf-jql'), done_on_merge: document.getElementById('pjf-jdone').checked };
}

function pjfReadMetrics() {
  return {
    type: 'datadog_metrics', sites: ['us', 'eu'].filter(x => document.getElementById('pjf-site-' + x).checked),
    query: formValue('pjf-mquery'), kept_query: formValue('pjf-kept'), window: formValue('pjf-window'),
    threshold: parseFloat(formValue('pjf-threshold')) || 0, share_threshold: (parseFloat(formValue('pjf-share')) || 0) / 100,
    fill: document.getElementById('pjf-fill').checked, pattern: formValue('pjf-mpattern'),
    evidence: {
      query: formValue('pjf-ev-query'), attributes: pjfAttributes(document.getElementById('pjf-ev-attrs').value), group_by: formValue('pjf-ev-group'),
      fields: formValue('pjf-ev-fields').split(',').map(x => x.trim()).filter(Boolean),
    },
  };
}

function pjfReadLogs() {
  return {
    type: 'datadog', sites: ['us', 'eu'].filter(x => document.getElementById('pjf-lsite-' + x).checked),
    query: formValue('pjf-query'), pattern: formValue('pjf-pattern'), group_pattern: formValue('pjf-gpattern'), lookback: formValue('pjf-lookback'),
  };
}

function pjfBody(isNew) {
  const kind = pjSignal(formValue('pjf-type'));
  const signal = kind.shape(kind.read());
  const body = {
    name: formValue('pjf-name'),
    description: formValue('pjf-desc'),
    goal: formValue('pjf-goal'),
    instructions: formValue('pjf-instructions'),
    skills: pjfChips('pjf-skills', isNew ? [] : ((view.item && view.item.skills) || [])),
    connectors: pjfChips('pjf-connectors', isNew ? [] : ((view.item && view.item.connectors) || [])),
    run_as: formValue('pjf-run-as'),
    repo: pjfRepoShape({ owner: formValue('pjf-owner'), name: formValue('pjf-repo'), base_branch: formValue('pjf-base'), include: formValue('pjf-include').split(',') }),
    signal,
    session: { model: formValue('pjf-model'), max_turns: parseInt(formValue('pjf-turns'), 10) || 0 },
    review: pjfReviewShape({
      follow_up: document.getElementById('pjf-follow').checked, draft: document.getElementById('pjf-draft').checked,
      max_rounds: parseInt(formValue('pjf-rounds'), 10) || 0, settle_minutes: parseInt(formValue('pjf-settle'), 10) || 0,
      description_check: formValue('pjf-dcheck'),
      auto_merge: document.getElementById('pjf-automerge').checked,
      auto_merge_delay_minutes: parseInt(formValue('pjf-merge-delay'), 10) || 0, merge_method: formValue('pjf-merge-method'),
      code_owner_stand_in: formValue('pjf-standin'),
    }),
    notify: { slack_channel: formValue('pjf-slack') },
    limits: Object.fromEntries(PJD_LIMITS.map(([k]) => [k, parseInt(formValue('pjf-l-' + k), 10) || 0])),
    interval: formValue('pjf-interval'),
    enabled: document.getElementById('pjf-enabled').checked,
  };
  if (!body.name) throw new Error('Name is required.');
  if (!body.goal) throw new Error('Goal is required.');
  if (!body.repo.owner || !(body.repo.name || (body.repo.include || []).length)) throw new Error('Repository owner and a name or repository patterns are required.');
  if (body.repo.name && (body.repo.include || []).length) throw new Error('Give a repository name or repository patterns, not both.');
  if (!isNew && body.repo.name && !body.repo.base_branch) throw new Error('Base branch is required.');
  if (kind.query && !signal.query) throw new Error(`A ${kind.query} is required.`);
  if (kind.needsDatadog && !signal.sites.length) throw new Error('Pick at least one Datadog site.');
  if (body.review.auto_merge && !body.review.follow_up) throw new Error('Auto-merge needs follow-through: tick “Follow each pull request”.');
  return body;
}

// The server keeps the auto-merge fields only while auto-merge is on, and the description check only with follow-through.
function pjfReviewShape(rv) {
  const out = { follow_up: !!rv.follow_up, draft: !!rv.draft, max_rounds: rv.max_rounds || 0, settle_minutes: rv.settle_minutes || 0 };
  if (rv.follow_up && rv.description_check) out.description_check = rv.description_check;
  if (rv.auto_merge) Object.assign(out, { auto_merge: true, auto_merge_delay_minutes: rv.auto_merge_delay_minutes || 0, merge_method: rv.merge_method || 'squash' });
  if (rv.auto_merge && rv.code_owner_stand_in) out.code_owner_stand_in = rv.code_owner_stand_in;
  return out;
}

// The stored order is what the work order uses, so an unrelated edit keeps it and new picks go last.
function pjfChips(id, stored) {
  const chosen = new Set([...document.querySelectorAll('#' + id + ' .chip.on')].map(b => b.dataset.id));
  const kept = stored.filter(id => chosen.has(id));
  return [...kept, ...[...chosen].filter(id => !kept.includes(id))];
}

function pjfChanges(p, body) {
  const r = p.repo || {}, se = p.session || {}, l = p.limits || {}, rv = p.review || {}, nt = p.notify || {};
  const before = {
    name: p.name || '', description: p.description || '', goal: p.goal || '', instructions: p.instructions || '',
    skills: p.skills || [],
    connectors: p.connectors || [],
    run_as: p.run_as || '',
    repo: pjfRepoShape(r),
    signal: pjfSignalShape(p.signal || {}),
    session: { model: se.model || '', max_turns: se.max_turns || 0 },
    review: pjfReviewShape(rv),
    notify: { slack_channel: nt.slack_channel || '' },
    limits: Object.fromEntries(PJD_LIMITS.map(([k]) => [k, l[k] || 0])),
    interval: p.interval || '',
    enabled: !!p.enabled,
  };
  const out = {};
  for (const k of Object.keys(body)) if (k !== 'limits' && JSON.stringify(body[k]) !== JSON.stringify(before[k])) out[k] = body[k];
  // Only the limits edited here go out, so a page opened before someone else's change does not undo it.
  const limits = Object.fromEntries(Object.entries(body.limits || {}).filter(([k, v]) => v !== before.limits[k]));
  if (Object.keys(limits).length) out.limits = limits;
  return out;
}


/* Loading and actions */

async function loadDetail(ctx, quiet) {
  clearTimeout(view.timer);
  const [r, gitops] = await Promise.all([api.settle(api.get('/api/projects/' + encodeURIComponent(ctx.params.id))), loadGitops('projects')]);
  if (!ctx.alive()) return;
  if (r.error) {
    if (!(quiet && view.item)) {
      ctx.root.innerHTML = `<div class="page-head"><div><div class="crumbs"><a href="/ui/projects">Projects</a></div><h1 class="page-title">Project</h1></div></div>`
        + errorHtml(r.error, r.error.status === 404 ? 'There is no such project.' : r.error.status === 503 ? 'Projects are not enabled in this deployment.' : 'The project could not be read.');
      return;
    }
  } else {
    view.item = r.data;
    view.gitops = gitops;
    renderProjectDetail(ctx.root, view.item);
  }
  view.timer = ctx.later(view.item.stats && view.item.stats.active_sessions > 0 ? 10000 : 30000, () => loadDetail(ctx, true));
}

async function loadNames(ctx) {
  const [sk, mc] = await Promise.all([api.settle(api.get('/api/skills')), api.settle(api.get('/api/mcp'))]);
  if (!ctx.alive()) return;
  skillsData = sk.error ? null : { list: sk.data || [] };
  mcpData = mc.error ? null : { list: mc.data || [] };
  if (view.item) renderProjectDetail(ctx.root, view.item);
}

export default {
  render(ctx) {
    view.ctx = ctx;
    view.item = null;
    if (!ctx.params.id) return renderList(ctx);
    loadNames(ctx);
    return loadDetail(ctx);
  },

  actions: {
    'proj-search': el => { view.query = el.value.trim().toLowerCase(); paintList(); },
    'proj-new': () => projectForm(null),
    'gitops-sync': (el, e, ctx) => syncGitops('projects', el, ctx.alive, () => (view.item ? loadDetail(ctx, true) : loadList(ctx))),
    'pjd-row': el => pjdToggleRow(el),
    'pjd-finished': el => pjdToggleFinished(el),
    'pjd-add-note': () => pjdAddNote(),
    'pjd-delete-note': el => pjdDeleteNote(el.dataset.note, el),
    'pjd-edit': () => { if (view.item) projectForm(view.item); },
    'pjf-signal': el => pjfSignalType(el.value),
    async 'pjd-run'(el, e, ctx) {
      const p = view.item;
      if (!p) return;
      const note = `It ${pjSignal((p.signal || {}).type).reads}, syncs the project’s pull requests and starts sessions if the limits allow. Each session runs in its own pod as ${p.run_as || PROJECT_RUN_AS}, and its model usage is metered on the Usage page.`;
      if (!(await uiConfirm(note, { title: 'Run this project now?', okLabel: 'Run now' }))) return;
      el.disabled = true;
      el.textContent = 'Queued…';
      try {
        await api.post(`/api/projects/${encodeURIComponent(p.id)}/run`, {});
      } catch (err) {
        await uiError('The run did not start', err);
      }
      clearTimeout(view.timer);
      view.timer = ctx.later(3000, () => loadDetail(ctx, true));
    },
    async 'pjd-toggle'(el, e, ctx) {
      const p = view.item;
      if (!p) return;
      el.disabled = true;
      try {
        await api.patch('/api/projects/' + encodeURIComponent(p.id), { enabled: !p.enabled });
      } catch (err) {
        await uiError('The project was not changed', err);
      }
      await loadDetail(ctx, true);
    },
    async 'pjd-delete'(el, e, ctx) {
      const p = view.item;
      if (!p || !(await uiConfirm(DELETE_NOTE, { title: 'Delete this project?', tone: 'danger', okLabel: 'Delete' }))) return;
      try {
        await api.del('/api/projects/' + encodeURIComponent(p.id));
      } catch (err) {
        await uiError('The project was not deleted', err);
        return;
      }
      ctx.go('/ui/projects');
    },
  },
};
