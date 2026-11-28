import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, fmtDateTime, fmtClock, fmtInt, timeAgo, hasTime, utcDay, sessionPath, statusPillHtml } from '../dom.js';
import { hasRole } from '../state.js';
import { renderState, stateActions } from './admin-state.js';

const POLICY_FIELDS = ['use', 'integrations', 'confirm', 'roles', 'services', 'derived'];
const SERVER_FIELDS = ['version', 'updated_at', 'updated_by'];

const policy = { loaded: null, ctx: null };
const audit = { day: '', entries: [], query: '', ctx: null };

function sections() {
  const out = [];
  if (hasRole('access_admin')) out.push(['policy', 'Access policy', '/ui/access'], ['audit', 'Audit log', '/ui/access?tab=audit']);
  if (hasRole('state_viewer')) out.push(['state', 'State', '/ui/backend']);
  return out;
}

/* Access policy */

function editable(doc) {
  const out = {};
  for (const key of POLICY_FIELDS) if (doc[key] !== undefined) out[key] = doc[key];
  for (const key of Object.keys(doc)) if (!POLICY_FIELDS.includes(key) && !SERVER_FIELDS.includes(key)) out[key] = doc[key];
  return JSON.stringify(out, null, 2);
}

function policyMeta(doc) {
  const when = hasTime(doc.updated_at) ? `saved ${timeAgo(doc.updated_at)}${doc.updated_by ? ' by ' + doc.updated_by : ''}` : 'never saved from the console';
  return `Version ${fmtInt(doc.version)} · ${when}`;
}

function setPolicyNote(kind, html) {
  const el = byId('policy-note');
  el.className = 'policy-note' + (kind ? ' ' + kind : '');
  el.innerHTML = html || '';
}

function showPolicy(doc) {
  policy.loaded = doc;
  byId('policy-text').value = editable(doc);
  byId('policy-meta').textContent = policyMeta(doc);
  byId('policy-save').disabled = false;
}

/** Parses the editor; returns {doc} or {error} with a message a person can act on. */
function readPolicy() {
  const text = byId('policy-text').value;
  let doc;
  try {
    doc = JSON.parse(text);
  } catch (err) {
    const m = /position (\d+)/.exec(err.message);
    const line = m ? text.slice(0, Number(m[1])).split('\n').length : 0;
    return { error: `This is not valid JSON${line ? ` (around line ${line})` : ''}: ${err.message}` };
  }
  if (!doc || typeof doc !== 'object' || Array.isArray(doc)) return { error: 'The policy must be a JSON object.' };
  const unknown = Object.keys(doc).filter(k => !POLICY_FIELDS.includes(k));
  if (unknown.length) return { error: `Unknown field${unknown.length > 1 ? 's' : ''}: ${unknown.join(', ')}. The policy has ${POLICY_FIELDS.join(', ')}.` };
  return { doc };
}

async function loadPolicy(ctx) {
  const r = await api.settle(api.get('/api/access/policy'));
  if (!ctx.alive()) return false;
  if (r.error) {
    byId('admin-body').innerHTML = errorHtml(r.error, r.error.status === 403 ? 'The server refused: the access policy is for access admins.' : 'The access policy could not be read.');
    return false;
  }
  showPolicy(r.data);
  return true;
}

function renderPolicy(ctx, root) {
  policy.ctx = ctx;
  root.innerHTML = `<div class="policy-grid">
      <section class="panel">
        <h2>Access policy <small id="policy-meta"></small></h2>
        <textarea class="form-textarea policy-text" id="policy-text" spellcheck="false" autocapitalize="off" autocomplete="off" aria-label="Access policy as JSON"></textarea>
        <div class="policy-note" id="policy-note"></div>
        <div class="policy-draft" id="policy-draft" hidden></div>
        <div class="actions policy-actions">
          <button type="button" class="btn-mini" data-action="policy-reload">Reload from server</button>
          <button type="button" class="btn-mini" data-action="policy-format">Check and format</button>
          <button type="button" class="btn-mini primary" id="policy-save" data-action="policy-save" disabled>Save policy</button>
        </div>
      </section>
      <aside class="panel policy-help">
        <h2>How it reads</h2>
        <p>Anything the policy does not list is denied. A save replaces the whole document and takes effect at once on every replica.</p>
        <dl class="facts">
          <dt>use</dt><dd>Who may use the assistant at all.</dd>
          <dt>integrations</dt><dd>Per integration id, the subjects that may <code>read</code> and <code>write</code>. A connector is <code>mcp:&lt;id&gt;</code>.</dd>
          <dt>confirm</dt><dd>Tools whose writes ask the person to confirm first.</dd>
          <dt>roles</dt><dd>Console roles: <code>project_admin</code>, <code>connector_admin</code>, <code>state_viewer</code>, <code>automation_admin</code>. <code>access_admin</code> comes from the deployment's settings only.</dd>
          <dt>services</dt><dd>Service principals for unattended work: what each may <code>read</code> and <code>write</code>, who may <code>trigger</code> it, and its <code>owner</code>.</dd>
          <dt>derived</dt><dd>Per integration: <code>off</code>, <code>shadow</code> or <code>enforce</code>.</dd>
        </dl>
        <h3>Subjects</h3>
        <div class="tool-chips"><code class="tool-chip">*</code><code class="tool-chip">group:S0123456789</code><code class="tool-chip">user:U0123456789</code><code class="tool-chip">email:a@example.com</code><code class="tool-chip">domain:example.com</code></div>
      </aside>
    </div>`;
  return loadPolicy(ctx);
}

const policyActions = {
  'policy-format': () => {
    const r = readPolicy();
    if (r.error) { setPolicyNote('error', escapeHtml(r.error)); return; }
    byId('policy-text').value = JSON.stringify(r.doc, null, 2);
    setPolicyNote('ok', 'Valid JSON. The server checks subjects, integration ids and roles when you save.');
  },

  async 'policy-reload'() {
    const ctx = policy.ctx;
    const draft = byId('policy-text').value;
    const changed = policy.loaded && draft !== editable(policy.loaded);
    if (!(await loadPolicy(ctx))) return;
    const box = byId('policy-draft');
    if (changed && draft !== byId('policy-text').value) {
      box.hidden = false;
      box.innerHTML = `<details open><summary>Your unsaved edit, kept so you can apply it again</summary><pre class="content">${escapeHtml(draft)}</pre></details>`;
    } else {
      box.hidden = true;
      box.innerHTML = '';
    }
    setPolicyNote('ok', `Loaded the stored policy (version ${fmtInt(policy.loaded.version)}).`);
  },

  async 'policy-save'(el) {
    const ctx = policy.ctx;
    const r = readPolicy();
    if (r.error) { setPolicyNote('error', escapeHtml(r.error)); return; }
    el.disabled = true;
    setPolicyNote('', 'Saving…');
    try {
      const saved = await api.put('/api/access/policy', { ...r.doc, version: policy.loaded.version });
      if (!ctx.alive()) return;
      showPolicy(saved);
      byId('policy-draft').hidden = true;
      setPolicyNote('ok', `Saved as version ${fmtInt(saved.version)}.`);
    } catch (err) {
      if (!ctx.alive()) return;
      el.disabled = false;
      if (err.status === 409) {
        setPolicyNote('conflict', `<strong>Not saved: someone else changed the policy after you loaded version ${fmtInt(policy.loaded.version)}.</strong>
          <span>${escapeHtml(err.message)}</span>
          <span>Reloading shows the stored policy and keeps your text below it so you can apply your edit again.</span>
          <button type="button" class="btn-mini primary" data-action="policy-reload">Reload the stored policy</button>`);
      } else if (err.status === 400) {
        setPolicyNote('error', `<strong>The server refused this policy.</strong><span>${escapeHtml(err.message)}</span>`);
      } else if (err.status === 403) {
        setPolicyNote('error', `<strong>Not saved: you may not change the policy.</strong><span>${escapeHtml(err.message)}</span>`);
      } else {
        setPolicyNote('error', `<strong>Not saved.</strong><span>${escapeHtml(err.message)}</span>`);
      }
    }
  },
};

/* Audit log */

function auditRowHtml(e) {
  const href = sessionPath(e.session);
  const verdict = e.allowed ? statusPillHtml(['ok', 'allowed', ''])
    : e.kind === 'deny' || e.kind === 'tool' ? statusPillHtml(['failed', 'denied', e.reason || '']) : '';
  const more = [e.reason, e.detail, e.args].filter(Boolean);
  return `<tr>
      <td class="mono small" title="${escapeHtml(fmtDateTime(e.at))}">${escapeHtml(fmtClock(e.at))}</td>
      <td class="mono small">${escapeHtml(e.principal || '')}</td>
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
  const rows = audit.entries.filter(e => !q || JSON.stringify(e).toLowerCase().includes(q));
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
      <div class="rows-note">Every access decision and policy change, by UTC day.</div>
    </section>`;
  const r = await api.settle(api.get('/api/access/audit?day=' + encodeURIComponent(audit.day)));
  if (!ctx.alive()) return;
  if (r.error) {
    byId('audit-body').innerHTML = errorHtml(r.error, r.error.status === 403 ? 'The server refused: the audit log is for access admins.' : 'The audit log could not be read.');
    return;
  }
  audit.entries = (r.data.entries || []).slice().reverse();
  paintAudit();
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
    const want = ctx.params.section === 'state' ? 'state' : ctx.query.get('tab') === 'audit' ? 'audit' : 'policy';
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
    return renderPolicy(ctx, body);
  },

  actions: { ...policyActions, ...auditActions, ...stateActions },
};
