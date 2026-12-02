import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml } from '../dom.js';
import { mayRead, mayWrite, policyIdOf, SENSITIVE_HINT } from '../state.js';
import { logoSvg } from '../lib/logos.js';

const view = { list: [], open: null, tab: 'permissions' };

function statusHtml(ig) {
  return `<span class="integration-status ${ig.configured ? 'connected' : 'disconnected'}">${ig.configured ? '● Connected' : '○ Not configured'}</span>`;
}

function accessLabel(cardId) {
  const id = policyIdOf(cardId);
  if (!id) return ['none', 'not an access-policy integration'];
  if (mayWrite(id)) return ['rw', 'you: read and write'];
  if (mayRead(id)) return ['ro', 'you: read'];
  return ['none', 'you: no access'];
}

function permissionsHtml(ig) {
  const perms = ig.permissions || [];
  if (!perms.length) return '<div class="integration-tools-empty">This integration lists no permissions.</div>';
  return `<table class="permissions-table"><thead><tr><th>Scope / Permission</th><th>Description</th><th>Status</th><th></th></tr></thead><tbody>${perms.map(p => {
    let status;
    if (p.extra) status = '<span class="perm-status warning"><span class="perm-status-icon">⚠</span> Extra</span>';
    else if (p.granted === true) status = '<span class="perm-status granted"><span class="perm-status-icon">✓</span> Granted</span>';
    else if (p.granted === false) status = '<span class="perm-status denied"><span class="perm-status-icon">✗</span> Missing</span>';
    else status = '<span class="perm-status unknown">—</span>';
    const badge = p.extra ? 'extra' : p.required ? 'required' : 'optional';
    return `<tr>
        <td class="scope-name">${escapeHtml(p.scope)}</td>
        <td class="scope-desc">${p.description ? escapeHtml(p.description) : '<span class="muted"><em>Not used by arbetern</em></span>'}</td>
        <td>${status}</td>
        <td><span class="perm-badge ${badge}">${badge[0].toUpperCase() + badge.slice(1)}</span></td>
      </tr>`;
  }).join('')}</tbody></table>`;
}

function toolsHtml(tools) {
  const list = (tools || []).map(t => (typeof t === 'string' ? { name: t } : t));
  if (!list.length) return '<div class="integration-tools-empty">No tools are exposed by this integration.</div>';
  const withDesc = list.some(t => t.description);
  return `<table class="permissions-table tools-table"><thead><tr><th>Tool</th>${withDesc ? '<th>Description</th>' : ''}</tr></thead><tbody>${list.map(t =>
    `<tr><td class="scope-name">${escapeHtml(t.name)}</td>${withDesc ? `<td class="scope-desc">${escapeHtml(t.description || '')}</td>` : ''}</tr>`).join('')}</tbody></table>`;
}

function detailHtml(ig) {
  const [cls, label] = accessLabel(ig.id);
  const models = Object.entries(ig.active_models || {});
  const tab = (id, text, n) => `<button type="button" class="integration-tab${view.tab === id ? ' active' : ''}" data-action="integration-tab" data-value="${id}">${text} <span class="tab-count">${n}</span></button>`;
  return `<div class="integration-detail-panel">
      <div class="integration-detail-header">
        <div class="integration-logo">${logoSvg(ig.id)}</div>
        <div>
          <div class="integration-name">${escapeHtml(ig.name)}${policyIdOf(ig.id) ? ` <code class="tool-chip" title="Its id in the access policy">${escapeHtml(policyIdOf(ig.id))}</code>` : ''}</div>
          <div class="integration-detail-status">${statusHtml(ig)}${ig.auth_mode ? `<span class="integration-auth-mode">${escapeHtml(ig.auth_mode)}</span>` : ''}<span class="access-badge ${cls}">${label}</span></div>
        </div>
        <button type="button" class="integration-detail-close" data-action="integration-toggle" data-id="${escapeHtml(ig.id)}" title="Close">&times;</button>
      </div>
      ${models.length ? `<div class="integration-active-models">${models.map(([k, v]) => `<div class="integration-active-model"><span class="model-label">${escapeHtml(k)}</span><span class="model-value">${escapeHtml(v)}</span></div>`).join('')}</div>` : ''}
      <div class="integration-tabs">${tab('permissions', 'Permissions', (ig.permissions || []).length)}${tab('tools', 'Tools', (ig.tools || []).length)}</div>
      <div class="integration-tab-panel">${view.tab === 'tools' ? toolsHtml(ig.tools) : permissionsHtml(ig)}</div>
    </div>`;
}

function paint() {
  const grid = byId('integrations-grid');
  if (!grid) return;
  const list = view.list;
  const connected = list.filter(i => i.configured).length;
  byId('integration-count').textContent = list.length ? `${connected} of ${list.length} connected` : '';
  if (!list.length) { grid.innerHTML = emptyHtml('No integrations found.', true); byId('integration-detail').innerHTML = ''; return; }
  grid.innerHTML = list.map(ig => {
    const [cls, label] = accessLabel(ig.id);
    return `<button type="button" class="integration-card${view.open === ig.id ? ' expanded' : ''}" data-action="integration-toggle" data-id="${escapeHtml(ig.id)}">
        <div class="integration-logo">${logoSvg(ig.id)}</div>
        <div class="integration-name">${escapeHtml(ig.name)}</div>
        ${statusHtml(ig)}
        <span class="access-badge ${cls}">${label}</span>
        ${ig.sensitive ? `<span class="status-pill info" title="${escapeHtml(SENSITIVE_HINT)}">sensitive</span>` : ''}
      </button>`;
  }).join('');
  const ig = list.find(i => i.id === view.open);
  byId('integration-detail').innerHTML = ig ? detailHtml(ig) : '';
}

export default {
  async render(ctx) {
    ctx.root.innerHTML = `<div class="page-head">
        <div>
          <h1 class="page-title">Integrations</h1>
          <p class="page-desc">What arbetern is connected to and with which permissions, and what the access policy lets you do through each. Open one to see its scopes and tools.</p>
        </div>
        <div class="page-actions"><span class="header-badge" id="integration-count"></span></div>
      </div>
      <div class="integrations-grid" id="integrations-grid">${emptyHtml('Loading integrations…', true)}</div>
      <div id="integration-detail"></div>`;
    const r = await api.settle(api.cached('/api/integrations', 30000));
    if (!ctx.alive()) return;
    if (r.error) { byId('integrations-grid').innerHTML = errorHtml(r.error, 'The integrations could not be listed.'); return; }
    view.list = r.data || [];
    paint();
  },

  actions: {
    'integration-toggle': el => {
      const id = el.dataset.id;
      view.open = view.open === id ? null : id;
      view.tab = 'permissions';
      paint();
      if (view.open) byId('integration-detail').scrollIntoView({ block: 'nearest', behavior: 'smooth' });
    },
    'integration-tab': el => { view.tab = el.dataset.value; paint(); },
  },
};
