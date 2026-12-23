import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, fmtDateTime, fmtClock, fmtInt, utcDay, sessionPath, statusPillHtml } from '../dom.js';
import { hasRole } from '../state.js';
import { renderPolicy, policyActions } from './admin-policy.js';
import { renderKeys, keysActions } from './admin-keys.js';
import { renderState, leaveState, stateActions } from './admin-state.js';
import { devicesHtml, loadDevices, deviceActions } from '../lib/devices.js';
import { nameOf, personHtml } from '../lib/people.js';

const audit = { day: '', entries: [], query: '', ctx: null };

function sections() {
  const out = [];
  if (hasRole('access_admin')) out.push(['policy', 'Access policy', '/ui/access'], ['keys', 'API keys', '/ui/access?tab=keys'], ['devices', 'Devices', '/ui/access?tab=devices'], ['audit', 'Audit log', '/ui/access?tab=audit']);
  if (hasRole('state_viewer')) out.push(['state', 'State', '/ui/backend']);
  return out;
}

/* Audit log */

function auditRowHtml(e) {
  const href = sessionPath(e.session);
  const verdict = e.allowed ? statusPillHtml(['ok', 'allowed', ''])
    : e.kind === 'deny' || e.kind === 'tool' ? statusPillHtml(['failed', 'denied', e.reason || '']) : '';
  const more = [e.reason, e.detail, e.args].filter(Boolean);
  const who = e.key ? `<span title="${escapeHtml(e.principal || '')}">${escapeHtml(e.key)} API key</span>` : personHtml(e.principal);
  return `<tr>
      <td class="mono small" title="${escapeHtml(fmtDateTime(e.at))}">${escapeHtml(fmtClock(e.at))}</td>
      <td class="small">${who}</td>
      <td>${escapeHtml(e.kind || '')}</td>
      <td class="mono small">${escapeHtml(e.tool || '')}</td>
      <td>${e.integration ? `<code>${escapeHtml(e.integration)}</code> ${escapeHtml(e.action || '')}` : ''}</td>
      <td>${verdict}</td>
      <td class="audit-more">${more.length ? `<details class="cell"><summary>${escapeHtml(String(more[0]).slice(0, 80))}</summary><pre>${escapeHtml(more.join('\n\n'))}</pre></details>` : ''}${e.dropped ? `<span class="muted small">${fmtInt(e.dropped)} entries dropped</span>` : ''}</td>
      <td class="n">${e.took_ms ? fmtInt(e.took_ms) + ' ms' : ''}</td>
      <td>${href ? `<a href="${href}">session</a>` : ''}</td>
    </tr>`;
}

function paintAudit() {
  const el = byId('audit-body');
  if (!el) return;
  const q = audit.query;
  const rows = audit.entries.filter(e => !q || `${JSON.stringify(e)}\n${nameOf(e.principal)}`.toLowerCase().includes(q));
  byId('audit-meta').textContent = `${fmtInt(rows.length)}${q ? ' of ' + fmtInt(audit.entries.length) : ''} entr${rows.length === 1 ? 'y' : 'ies'}`;
  if (!rows.length) { el.innerHTML = emptyHtml(q ? 'No entry matches this filter.' : `Nothing was recorded on ${audit.day}.`, true); return; }
  el.innerHTML = `<div class="table-wrap"><table class="data-table audit-table"><thead><tr><th>Time</th><th>Who</th><th>Kind</th><th>Tool</th><th>Integration</th><th>Verdict</th><th>Reason and detail</th><th class="n">Took</th><th></th></tr></thead><tbody>${rows.map(auditRowHtml).join('')}</tbody></table></div>
    ${audit.entries.length >= 500 ? '<div class="rows-note">Showing the first 500 entries of this day.</div>' : ''}`;
}

async function renderAudit(ctx, root) {
  audit.ctx = ctx;
  const q = ctx.query.get('day') || '';
  audit.day = /^\d{4}-\d{2}-\d{2}$/.test(q) ? q : utcDay();
  audit.query = '';
  audit.entries = [];
  root.innerHTML = `<section class="panel">
      <h2>Audit log <small id="audit-meta"></small>
        <span class="day-nav">
          <input class="search-input" type="search" placeholder="Filter" data-input="audit-filter" aria-label="Filter entries">
          <button type="button" class="btn-mini" data-action="audit-step" data-value="-1" title="Previous day">←</button>
          <input type="date" class="form-input day-input" value="${escapeHtml(audit.day)}" max="${utcDay()}" data-change="audit-day" aria-label="Day (UTC)">
          <button type="button" class="btn-mini" data-action="audit-step" data-value="1" title="Next day"${audit.day >= utcDay() ? ' disabled' : ''}>→</button>
        </span>
      </h2>
      <div id="audit-body">${emptyHtml('Loading…', true)}</div>
      <div class="rows-note">Every tool call and refusal, every change an API key made through the API, and every change to the policy or to a key, by UTC day.</div>
    </section>`;
  await api.swr('/api/access/audit?day=' + encodeURIComponent(audit.day), r => {
    if (!ctx.alive()) return;
    if (r.error) {
      byId('audit-body').innerHTML = errorHtml(r.error, r.error.status === 403 ? 'The server refused: the audit log is for access admins.' : 'The audit log could not be read.');
      return;
    }
    audit.entries = (r.data.entries || []).slice().reverse();
    paintAudit();
  });
}

function shiftDay(day, by) {
  const next = new Date(new Date(day + 'T00:00:00Z').getTime() + by * 86400000).toISOString().slice(0, 10);
  return next > utcDay() ? utcDay() : next;
}

const auditActions = {
  'audit-filter': el => { audit.query = el.value.trim().toLowerCase(); paintAudit(); },
  'audit-step': (el, e, ctx) => ctx.go('/ui/access?tab=audit&day=' + shiftDay(audit.day, Number(el.dataset.value))),
  'audit-day': (el, e, ctx) => { if (/^\d{4}-\d{2}-\d{2}$/.test(el.value)) ctx.go('/ui/access?tab=audit&day=' + el.value); },
};

export default {
  render(ctx) {
    const tabs = sections();
    const tab = ctx.query.get('tab');
    const want = ctx.params.section === 'state' ? 'state' : ['audit', 'keys', 'devices'].includes(tab) ? tab : 'policy';
    const allowed = tabs.some(([id]) => id === want);
    ctx.root.innerHTML = `<div class="page-head"><div>
        <h1 class="page-title">Admin</h1>
        <p class="page-desc">Who may do what through the assistant, what was decided, and what is stored.</p>
      </div>
      <div class="page-actions"><div class="pills">${tabs.map(([id, label, href]) => `<a class="pill${id === want ? ' active' : ''}" href="${href}">${label}</a>`).join('')}</div></div>
    </div>
    <div id="admin-body"></div>`;
    const body = byId('admin-body');
    if (!allowed) {
      const need = want === 'state' ? 'state_viewer' : 'access_admin';
      body.innerHTML = `<div class="empty tall error-note"><strong>This section takes the ${need} role, which you do not hold.</strong><span>Roles are granted in the access policy; yours are listed on your <a href="/ui/context">profile</a>.</span></div>`;
      return undefined;
    }
    if (want === 'state') return renderState(ctx, body);
    if (want === 'audit') return renderAudit(ctx, body);
    if (want === 'keys') return renderKeys(ctx, body);
    if (want === 'devices') {
      body.innerHTML = `<section class="panel"><h2>Devices <small>signed in with the desktop app</small></h2>${devicesHtml(true)}</section>`;
      return loadDevices(ctx, true);
    }
    return renderPolicy(ctx, body);
  },

  leave: leaveState,

  actions: { ...policyActions, ...keysActions, ...deviceActions, ...auditActions, ...stateActions },
};
