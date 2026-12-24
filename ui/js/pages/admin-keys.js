import * as api from '../api.js';
import { byId, $$, escapeHtml, emptyHtml, errorHtml, timeAgo, fmtDateTime, hasTime, plural } from '../dom.js';
import { KEY_AREA_LABELS, policyCards } from '../state.js';
import { logoHtml } from '../lib/logos.js';
import { openForm, formField, formValue, checkRow, changedFields, uiConfirm, uiError } from '../lib/dialog.js';
import { personHtml } from '../lib/people.js';

const LEVEL_LEGEND = 'R read · W write, which includes read';

// token holds a new key only while the panel that shows it once is open.
const view = { ctx: null, keys: [], areas: [], services: [], offered: [], names: new Map(), token: '' };

const areaName = id => (KEY_AREA_LABELS[id] || [id])[0];
const intName = id => view.names.get(id) || id;
const find = id => view.keys.find(k => k.id === id);
const keyUrl = id => '/api/access/keys/' + encodeURIComponent(id);

/** A grant's integrations by level: write, which includes read, wins over read. */
function levelsOf(grant) {
  const out = {};
  for (const id of (grant && grant.read) || []) out[id] = 'read';
  for (const id of (grant && grant.write) || []) out[id] = 'write';
  return out;
}

function levelChip(text, level) {
  return `<code class="tool-chip ${level === 'write' ? 'rw' : 'ro'}">${escapeHtml(text)}<b>${level}</b></code>`;
}

function scopeHtml(label, chips) {
  return chips ? `<div class="card-scope start"><span class="scope-label">${label}</span>${chips}</div>` : '';
}

function keyCard(k) {
  const p = k.permissions || {};
  const held = p.api || {};
  const areas = view.areas.filter(a => held[a.id]).map(a => levelChip(areaName(a.id), held[a.id])).join('');
  const start = (p.start || []).map(s => `<code class="tool-chip">${escapeHtml(s)}</code>`).join('');
  const reach = Object.entries(levelsOf(p.integrations)).sort(([a], [b]) => intName(a).localeCompare(intName(b)))
    .map(([id, level]) => levelChip(intName(id), level)).join('');
  const channels = (p.channels || []).map(c => `<code class="tool-chip">${escapeHtml(c)}</code>`).join('');
  const used = hasTime(k.last_used_at) ? 'last used ' + timeAgo(k.last_used_at) : 'never used';
  const id = escapeHtml(k.id);
  return `<article class="card${k.enabled ? '' : ' off'}">
      <div class="card-head">
        <div><div class="card-name" title="${escapeHtml(k.name)}">${escapeHtml(k.name)}</div><div class="card-sub mono" title="How its key starts">arbk_${id}…</div></div>
        <div class="card-scope"><span class="status-pill ${k.enabled ? 'ok' : 'paused'}">${k.enabled ? 'enabled' : 'disabled'}</span></div>
      </div>
      ${k.description ? `<div class="card-desc">${escapeHtml(k.description)}</div>` : ''}
      ${areas || start || reach ? '' : '<div class="card-desc muted">No permissions yet: it can only ask who it is.</div>'}
      ${scopeHtml('API', areas)}${scopeHtml('Starts', start)}${scopeHtml('Its sessions reach', reach)}${scopeHtml('Slack channels', channels)}
      <div class="card-foot">
        <span title="${escapeHtml(fmtDateTime(k.created_at))}">created ${escapeHtml(timeAgo(k.created_at))}${k.created_by ? ' by ' + personHtml(k.created_by) : ''}</span>
        <span title="${escapeHtml(hasTime(k.last_used_at) ? fmtDateTime(k.last_used_at) + ', recorded every ten minutes at most' : '')}">${escapeHtml(used)}</span>
        <div class="actions">
          <button class="btn-mini" type="button" data-action="key-toggle" data-id="${id}">${k.enabled ? 'Disable' : 'Enable'}</button>
          <button class="btn-mini" type="button" data-action="key-edit" data-id="${id}">Edit</button>
          <button class="btn-mini danger" type="button" data-action="key-delete" data-id="${id}">Delete</button>
        </div>
      </div>
    </article>`;
}

function paint() {
  const el = byId('key-list');
  if (!el) return;
  byId('key-meta').textContent = view.keys.length ? plural(view.keys.length, 'key') : '';
  el.innerHTML = view.keys.length ? view.keys.map(keyCard).join('')
    : emptyHtml('No API key yet. Create one for a script that should call this API as itself.', true);
}

function load(ctx) {
  const urls = ['/api/access/keys', '/api/access/policy', '/api/access/catalog', '/api/integrations', '/api/mcp'];
  return api.swr(urls, results => { if (ctx.alive() && byId('key-list')) show(results); });
}

function show([keys, policy, catalog, cards, connectors]) {
  if (keys.error) {
    byId('key-list').innerHTML = errorHtml(keys.error, keys.error.status === 403 ? 'The server refused: API keys are for access admins.' : 'The API keys could not be listed.');
    return;
  }
  view.keys = keys.data.keys || [];
  view.areas = keys.data.areas || [];
  view.services = Object.keys((policy.data && policy.data.services) || {}).sort();
  view.names = new Map([...policyCards(cards.data)].map(([id, c]) => [id, c.name]));
  for (const c of connectors.data || []) view.names.set('mcp:' + c.id, c.name);
  const tools = (catalog.data && catalog.data.tools) || [];
  for (const [id, name] of Object.entries((catalog.data && catalog.data.labels) || {})) if (!view.names.has(id)) view.names.set(id, name);
  view.offered = [...new Set(tools.map(t => t.integration))];
  paint();
}

/* Form */

function rwHtml(id, level, writable, what) {
  const box = (which, on, off) => `<label title="${which === 'read' ? 'Read' : 'Write, which includes read'}"><input type="checkbox" data-change="key-level" data-level="${which}" aria-label="${escapeHtml(what + ': ' + which)}"${on ? ' checked' : ''}${off ? ' disabled' : ''}>${which === 'read' ? 'R' : 'W'}</label>`;
  return `<span class="rw" data-id="${escapeHtml(id)}">${box('read', !!level, level === 'write')}${writable ? box('write', level === 'write', false) : '<span class="rw-none"></span>'}</span>`;
}

function areaRows(perms) {
  const held = perms.api || {};
  return view.areas.map(a => {
    const [name, read, write] = KEY_AREA_LABELS[a.id] || [a.id, '', ''];
    const what = [read && 'Read: ' + read + '.', write && 'Write: ' + write + '.'].filter(Boolean).join(' ');
    return `<div class="perm-row"><span class="m-row">${escapeHtml(name)}<small>${escapeHtml(what)}</small></span>${rwHtml(a.id, held[a.id], a.writable, name)}</div>`;
  }).join('');
}

function integrationRows(perms) {
  const held = levelsOf(perms.integrations);
  const ids = [...new Set([...view.offered, ...Object.keys(held)])].sort((a, b) => intName(a).localeCompare(intName(b)));
  return ids.map(id => {
    const name = intName(id);
    return `<div class="perm-row"><span class="int-cell">${logoHtml(id)}<span>${escapeHtml(name)}</span>${name === id ? '' : `<code>${escapeHtml(id)}</code>`}${view.offered.includes(id) ? '' : '<span class="tag warn">not offered here</span>'}</span>${rwHtml(id, held[id], true, name)}</div>`;
  }).join('');
}

function startChips(perms) {
  const held = new Set(perms.start || []);
  return [...new Set([...view.services, ...held])].sort().map(name => {
    const declared = view.services.includes(name);
    return `<button type="button" class="chip plain${held.has(name) ? ' on' : ''}" data-action="chip-toggle" data-id="${escapeHtml(name)}"${declared ? '' : ' title="The access policy no longer declares this service, so nothing runs as it"'}>${escapeHtml(name)}</button>`;
  }).join('');
}

function levelsIn(containerId) {
  const out = {};
  $$('#' + containerId + ' .rw').forEach(rw => {
    const [read, write] = rw.querySelectorAll('input');
    if (write && write.checked) out[rw.dataset.id] = 'write';
    else if (read.checked) out[rw.dataset.id] = 'read';
  });
  return out;
}

function permissionsIn() {
  const reach = byId('f-reach') ? levelsIn('f-reach') : {};
  const idsAt = level => Object.keys(reach).filter(id => reach[id] === level);
  return {
    api: levelsIn('f-areas'),
    start: $$('#f-start .chip.on').map(chip => chip.dataset.id),
    integrations: { read: idsAt('read'), write: idsAt('write') },
    channels: formValue('f-channels').toUpperCase().split(/[\s,]+/).filter(Boolean),
  };
}

function revealToken(key, token) {
  view.token = token;
  const curl = `curl -sS -H "Authorization: Bearer $ARBETERN_API_KEY" ${location.origin}/api/me`;
  openForm({
    title: 'Copy the key now',
    subtitle: key.name + ' API key',
    readOnly: true,
    sticky: true,
    html: `<div class="detail-banner warn"><strong>This is the only time the key is shown.</strong> Only a hash of it is stored, so nobody can read it back. If it is lost, delete this key and create another.</div>`
      + formField('API key', `<div class="key-token"><input class="form-input mono" id="f-token" readonly value="${escapeHtml(token)}" spellcheck="false" autocomplete="off" aria-label="The new API key"><button type="button" class="btn-mini primary" data-action="key-copy">Copy</button></div>`,
        'Send it as <code>Authorization: Bearer &lt;key&gt;</code>. Keep it in a secret store, never in a repository, a ticket or a chat.')
      + formField('Check it', `<pre class="content">${escapeHtml(curl)}</pre>`, 'Answers with what the key resolves to: its name, its API levels and what its sessions may reach.'),
    onClose: () => {
      view.token = '';
      byId('form-body').innerHTML = '';
    },
  });
}

function keyForm(k) {
  const isNew = !k;
  const perms = (k && k.permissions) || {};
  const starts = startChips(perms);
  const reach = integrationRows(perms);
  const read = () => ({ name: formValue('f-name'), description: formValue('f-desc'), enabled: byId('f-enabled').checked, permissions: permissionsIn() });
  openForm({
    title: isNew ? 'New API key' : 'Edit API key',
    subtitle: isNew ? 'A credential for scripts, with permissions of its own' : k.name,
    saveLabel: isNew ? 'Create key' : 'Save changes',
    html: formField('Name', `<input class="form-input" id="f-name" maxlength="64" value="${escapeHtml(k ? k.name : '')}" placeholder="ci-deploy" autocapitalize="off" spellcheck="false">`,
      'Its work is attributed to this name, as “ci-deploy API key”. Letters, digits, spaces and . _ -')
      + formField('Description', `<input class="form-input" id="f-desc" maxlength="240" value="${escapeHtml(k ? k.description || '' : '')}" placeholder="What it is for and who holds it">`)
      + formField(`Console API <small>${LEVEL_LEGEND}</small>`, `<div class="perm-rows" id="f-areas">${areaRows(perms)}</div>`,
        'An area left blank is closed to the key. The access policy, the audit log and API keys themselves are never open to one.')
      + (starts ? formField('Start runs', `<div class="chip-select" id="f-start">${starts}</div>`,
        'Services whose workflows it may run and whose dashboards it may render or refresh, without write on either area. The run itself acts as the service.') : '')
      + (reach ? formField(`Integrations for its sessions <small>${LEVEL_LEGEND}</small>`, `<div class="perm-rows scroll" id="f-reach">${reach}</div>`,
        'What a session the key opens may reach; opening one takes write on Sessions. Nobody is present to confirm a key’s writes, so they run unasked.') : '')
      + formField('Slack channels', `<input class="form-input" id="f-channels" value="${escapeHtml((perms.channels || []).join(', '))}" placeholder="any" autocapitalize="characters" spellcheck="false">`,
        'Channel ids its sessions may post in, comma-separated. Empty means any channel the Slack app is in.')
      + checkRow('f-enabled', !k || k.enabled, 'Enabled'),
    onSave: async () => {
      if (!isNew) {
        const changes = changedFields(before, read());
        if (!changes) return undefined;
        await api.patch(keyUrl(k.id), changes);
        await load(view.ctx);
        return undefined;
      }
      const made = await api.post('/api/access/keys', read());
      await load(view.ctx);
      return () => revealToken(made.key, made.token);
    },
  });
  const before = read();
}

/** The API keys of the deployment: create one and see it once, change what it may do, disable or delete it. */
export function renderKeys(ctx, root) {
  view.ctx = ctx;
  root.innerHTML = `<div class="state-bar">
      <h2 class="group-title grow">API keys <small id="key-meta"></small></h2>
      <button type="button" class="btn-mini primary" data-action="key-new">New API key</button>
    </div>
    <p class="page-note">A key lets a script call this console’s API as itself, with only the permissions ticked for it, and what it changes is recorded in the audit log under its name. It is sent as <code>Authorization: Bearer &lt;key&gt;</code>; the <a href="/ui/api">API reference</a> says what each call takes.</p>
    <div class="cards" id="key-list">${emptyHtml('Loading…', true)}</div>`;
  return load(ctx);
}

export const keysActions = {
  'key-new': () => keyForm(null),
  'key-edit': el => { const k = find(el.dataset.id); if (k) keyForm(k); },
  'key-level': el => {
    const level = el.checked ? el.dataset.level : el.dataset.level === 'write' ? 'read' : '';
    const [read, write] = el.closest('.rw').querySelectorAll('input');
    read.checked = !!level;
    read.disabled = level === 'write';
    if (write) write.checked = level === 'write';
  },
  async 'key-copy'(el) {
    try {
      await navigator.clipboard.writeText(view.token);
      el.textContent = 'Copied';
    } catch (e) {
      byId('f-token').select();
      el.textContent = 'Select and copy';
    }
    setTimeout(() => { el.textContent = 'Copy'; }, 1500);
  },
  async 'key-toggle'(el) {
    const k = find(el.dataset.id);
    if (!k) return;
    try { await api.patch(keyUrl(k.id), { enabled: !k.enabled }); } catch (err) { await uiError('The API key was not changed', err); }
    await load(view.ctx);
  },
  async 'key-delete'(el) {
    const k = find(el.dataset.id);
    if (!k || !(await uiConfirm('Every request that sends it is refused from now on, and it cannot be brought back. To stop it for a while, disable it instead.', { title: `Delete the “${k.name}” API key?`, tone: 'danger', okLabel: 'Delete' }))) return;
    try { await api.del(keyUrl(k.id)); } catch (err) { await uiError('The API key was not deleted', err); }
    await load(view.ctx);
  },
};
