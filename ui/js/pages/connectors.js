import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, timeAgo, plural } from '../dom.js';
import { hasRole, mayRead, mayWrite, SENSITIVE_HINT } from '../state.js';
import { openForm, formField, formValue, checkRow, kvRowHtml, kvValues, changedFields, uiAlert, uiConfirm, uiError } from '../lib/dialog.js';

const view = { list: [], ctx: null };

const KEY_HINT = 'Header name';
const VALUE_HINT = 'Value or ${ENV_VAR}';

function host(u) {
  try { return new URL(u).host; } catch (e) { return u; }
}

function checkPill(c) {
  if (c.last_error) return ['failed', 'check failed'];
  if (c.last_check) return ['ok', plural((c.tools || []).length, 'tool')];
  return ['untested', 'not tested'];
}

function yourAccess(integration) {
  if (mayWrite(integration)) return 'You may read and write through it.';
  if (mayRead(integration)) return 'You may read through it.';
  return 'The access policy does not grant it to you.';
}

function toolsHtml(tools) {
  if (!tools.length) return '';
  const readOnly = tools.filter(t => t.read_only).length;
  const chips = tools.map(t => `<code class="tool-chip${t.read_only ? ' ro' : ' rw'}" title="${escapeHtml(t.description || '')}">${escapeHtml(t.name)}<b>${t.read_only ? 'read' : 'write'}</b></code>`).join('');
  return `<details data-key="tools"><summary>${plural(tools.length, 'tool')} · ${readOnly} read-only, ${tools.length - readOnly} counted as writes</summary><div class="tool-chips spaced">${chips}</div></details>`;
}

function connectorCard(c) {
  const [cls, label] = checkPill(c);
  const tools = c.tools || [];
  const headers = Object.keys(c.headers || {});
  const server = c.server_name ? ' · ' + c.server_name + (c.server_version ? ' ' + c.server_version : '') : '';
  const integration = 'mcp:' + c.id;
  const id = escapeHtml(c.id);
  return `<article class="card${c.enabled ? '' : ' off'}">
      <div class="card-head">
        <div><div class="card-name" title="${escapeHtml(c.name)}">${escapeHtml(c.name)}</div><div class="card-sub" title="${escapeHtml(c.url)}">${escapeHtml(host(c.url) + server)}</div></div>
        <div class="card-scope"><span class="status-pill ${c.enabled ? 'ok' : 'paused'}">${c.enabled ? 'enabled' : 'disabled'}</span>${c.sensitive ? `<span class="status-pill info" title="${escapeHtml(SENSITIVE_HINT)}">sensitive</span>` : ''}<span class="status-pill ${cls}" title="${escapeHtml(c.last_error || '')}">${escapeHtml(label)}</span></div>
      </div>
      ${c.description ? `<div class="card-desc">${escapeHtml(c.description)}</div>` : ''}
      ${c.last_error ? `<div class="card-note">${escapeHtml(c.last_error)}</div>` : ''}
      <div class="card-scope start"><span class="scope-label">Governed as</span><code class="tool-chip">${escapeHtml(integration)}</code><span class="scope-label">${escapeHtml(yourAccess(integration))}</span></div>
      ${toolsHtml(tools)}
      <div class="card-foot">
        <span>${headers.length ? plural(headers.length, 'header') + ' · ' : ''}${c.oauth ? 'OAuth client credentials · ' : ''}${c.last_check ? 'checked ' + escapeHtml(timeAgo(c.last_check)) : 'never checked'}</span>
        ${hasRole('connector_admin') ? `<div class="actions">
          <button class="btn-mini" type="button" data-action="connector-test" data-id="${id}">Test</button>
          <button class="btn-mini" type="button" data-action="connector-toggle" data-id="${id}">${c.enabled ? 'Disable' : 'Enable'}</button>
          <button class="btn-mini" type="button" data-action="connector-edit" data-id="${id}">Edit</button>
          <button class="btn-mini danger" type="button" data-action="connector-delete" data-id="${id}">Delete</button>
        </div>` : ''}
      </div>
    </article>`;
}

function paint() {
  const el = byId('connector-list');
  if (!el) return;
  const open = new Set([...el.querySelectorAll('details[open]')].map(d => d.closest('.card').dataset.id));
  el.innerHTML = view.list.length ? view.list.map(connectorCard).join('')
    : emptyHtml(hasRole('connector_admin') ? 'No connector yet. Add an MCP server to offer its tools to sessions.' : 'No connector yet.', true);
  el.querySelectorAll('.card').forEach((card, i) => {
    card.dataset.id = view.list[i].id;
    if (open.has(view.list[i].id)) card.querySelectorAll('details').forEach(d => { d.open = true; });
  });
}

function load(ctx) {
  return api.swr('/api/mcp', r => {
    if (!ctx.alive()) return;
    if (r.error) { byId('connector-list').innerHTML = errorHtml(r.error, 'The connectors could not be listed.'); return; }
    view.list = r.data || [];
    paint();
  });
}

const find = id => view.list.find(c => c.id === id);

async function test(id, btn) {
  if (btn) { btn.disabled = true; btn.textContent = 'Testing…'; }
  try {
    const c = await api.post(`/api/mcp/${encodeURIComponent(id)}/test`);
    if (c) view.list = view.list.map(x => (x.id === id ? c : x));
  } catch (err) {
    await uiError('The connector test failed', err);
  }
  if (view.ctx.alive()) paint();
}

function oauthInput(id, value, placeholder) {
  return `<input class="form-input" id="${id}" value="${escapeHtml(value || '')}" placeholder="${placeholder}" autocapitalize="off" spellcheck="false">`;
}

function oauthValue(c) {
  const tokenURL = formValue('f-token-url');
  if (!tokenURL) return c && c.oauth ? { token_url: '' } : undefined;
  return { token_url: tokenURL, client_id: formValue('f-client-id'), client_secret: formValue('f-client-secret'), scope: formValue('f-scope') };
}

function connectorForm(c) {
  const isNew = !c;
  const headers = Object.entries((c && c.headers) || {});
  const oauth = (c && c.oauth) || {};
  const read = () => ({
    name: formValue('f-name'),
    description: formValue('f-desc'),
    url: formValue('f-url'),
    headers: kvValues('f-headers'),
    oauth: oauthValue(c),
    enabled: byId('f-enabled').checked,
    sensitive: byId('f-sensitive').checked,
  });
  openForm({
    title: isNew ? 'Add connector' : 'Edit connector',
    subtitle: isNew ? 'A Model Context Protocol server reachable over HTTP' : c.name,
    saveLabel: isNew ? 'Add and test' : 'Save changes',
    html: formField('Name', `<input class="form-input" id="f-name" maxlength="80" value="${escapeHtml(c ? c.name : '')}" placeholder="Internal docs search">`)
      + formField('Description', `<input class="form-input" id="f-desc" maxlength="240" value="${escapeHtml(c ? c.description || '' : '')}" placeholder="What this server offers">`)
      + formField('Server URL', `<input class="form-input" id="f-url" value="${escapeHtml(c ? c.url : '')}" placeholder="https://mcp.example.com/mcp" autocapitalize="off" spellcheck="false">`,
        `Streamable HTTP endpoint, reached from where arbetern runs.${isNew ? '' : ' Pointing it at another server drops the stored header values, which must then be entered again.'}`)
      + formField('Headers', `<div class="kv-rows" id="f-headers">${headers.map(([k, v]) => kvRowHtml(k, v, KEY_HINT, VALUE_HINT)).join('')}</div><div><button type="button" class="btn-mini" data-action="connector-add-header">Add header</button></div>`,
        'Sent on every request, for example Authorization. Write a value as ${TOKEN_ENV_VAR} to read it from the environment instead of storing it. Saved values are masked.')
      + formField('OAuth client credentials',
        oauthInput('f-token-url', oauth.token_url, 'Token URL, e.g. https://auth.example.com/oauth/token')
        + oauthInput('f-client-id', oauth.client_id, 'Client ID or ${MCP_…}')
        + oauthInput('f-client-secret', oauth.client_secret, 'Client secret or ${MCP_…}')
        + oauthInput('f-scope', oauth.scope, 'Scope, if the server needs one'),
        'Optional, instead of an Authorization header. arbetern exchanges the client ID and secret at the token URL for an access token, sends it with every request and renews it before it expires. Leave the token URL empty to use headers only.')
      + checkRow('f-enabled', !c || c.enabled, 'Enabled')
      + checkRow('f-sensitive', !!(c && c.sensitive), 'Sensitive')
      + `<div class="form-hint">${escapeHtml(SENSITIVE_HINT)}</div>`
      + `<div class="form-hint">Who may use the connector is not set here: grant <code>mcp:${escapeHtml(c ? c.id : '<id>')}</code> in the access policy.</div>`,
    onSave: async () => {
      const body = read();
      const changes = isNew ? body : changedFields(before, body);
      if (!changes) return;
      // Another server starts without credentials, except for the ones sent along.
      if (changes.url) Object.assign(changes, { headers: body.headers, oauth: body.oauth });
      const saved = isNew ? await api.post('/api/mcp', body) : await api.patch('/api/mcp/' + encodeURIComponent(c.id), changes);
      await load(view.ctx);
      const cleared = (saved && saved.cleared_headers) || [];
      if (cleared.length) {
        await uiAlert(`The connector now points at another server, so the stored values of these headers were dropped: ${cleared.join(', ')}. Edit the connector and enter them again, or its calls go out without them.`, { title: 'Header values were cleared', tone: 'danger' });
      } else if (saved && saved.id && (isNew || !saved.last_check)) {
        test(saved.id, null);
      }
    },
  });
  const before = read();
}

export default {
  render(ctx) {
    view.ctx = ctx;
    const manage = hasRole('connector_admin');
    ctx.root.innerHTML = `<div class="page-head">
        <div>
          <h1 class="page-title">Connectors</h1>
          <p class="page-desc">MCP servers whose tools sessions can be offered. Each connector is one integration in the access policy, named <code>mcp:&lt;id&gt;</code>; a tool its server marks read-only is a read, any other is a write the asker confirms first.</p>
        </div>
        <div class="page-actions">${manage ? '<button class="btn-mini primary" type="button" data-action="connector-new">Add connector</button>' : ''}</div>
      </div>
      ${manage ? '' : '<p class="page-note">Connectors are managed by connector admins.</p>'}
      <div class="cards" id="connector-list"><div class="empty tall">Loading connectors…</div></div>`;
    return load(ctx);
  },

  actions: {
    'connector-new': () => connectorForm(null),
    'connector-edit': el => { const c = find(el.dataset.id); if (c) connectorForm(c); },
    'connector-add-header': () => byId('f-headers').insertAdjacentHTML('beforeend', kvRowHtml('', '', KEY_HINT, VALUE_HINT)),
    'connector-test': el => test(el.dataset.id, el),
    async 'connector-toggle'(el) {
      const c = find(el.dataset.id);
      if (!c) return;
      try { await api.patch('/api/mcp/' + encodeURIComponent(c.id), { enabled: !c.enabled }); } catch (err) { await uiError('The connector was not changed', err); }
      await load(view.ctx);
    },
    async 'connector-delete'(el) {
      const c = find(el.dataset.id);
      if (!c || !(await uiConfirm('Its tools disappear from sessions immediately.', { title: `Delete “${c.name}”?`, tone: 'danger', okLabel: 'Delete' }))) return;
      try { await api.del('/api/mcp/' + encodeURIComponent(c.id)); } catch (err) { await uiError('The connector was not deleted', err); }
      await load(view.ctx);
    },
  },
};
