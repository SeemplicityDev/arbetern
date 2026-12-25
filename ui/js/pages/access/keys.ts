import * as api from '../../api.js';
import { to } from '../../api.js';
import type { ApiError, Settled } from '../../api.js';
import type { AccessAPIKey as Key, AccessAction, AccessGrant, AccessKeyArea, AccessKeyPermissions, AccessPolicy, IntegrationView, KeysAnswer, McpConnector, PolicyCatalogAnswer } from '../../api.gen.js';
import { own } from '../../data.js';
import { checkedOf } from '../../dom.js';
import { html, nothing, live } from '../../view.js';
import { KEY_AREA_LABELS, policyCards } from '../../state.js';
import { hasTime } from '../../format.js';
import { logo } from '../../lib/logos.js';
import { copyText } from '../../lib/desktop.js';
import { openSheet } from '../../lib/sheet.js';
import { act, toast } from '../../lib/toast.js';
import { facts, tag } from '../../parts/layout.js';
import { loading, couldNotLoad, firstUse, message } from '../../parts/states.js';
import { pickTable, nextSort, sortRows } from '../../parts/table.js';
import type { Sort } from '../../parts/table.js';
import { textField, checkField, changedFields, textOf, tickOf } from '../../parts/fields.js';
import { confirmer } from '../../parts/confirm.js';
import { mark, status } from '../../parts/marks.js';
import { person, ago } from '../../parts/people.js';
import { icon } from '../../parts/icons.js';
import type { PageContext } from '../../router.js';

const LIST = '/ui/access?tab=keys';
const STALE_MS = 30 * 86400000;
const DELETE_NOTE = 'Every request that sends it is refused from now on, and it cannot be brought back. To stop it for a while, disable it instead.';
const LEVEL_WORDS: Record<AccessAction, string> = { read: 'Read', write: 'Read and write' };

/** A level a form's row holds: none is ''. */
type Level = AccessAction | '';

/** The answers the tab is drawn from, in the order they are asked for. */
type Loaded = [Settled<KeysAnswer>, Settled<AccessPolicy>, Settled<PolicyCatalogAnswer>, Settled<IntegrationView[] | null>, Settled<McpConnector[] | null>];

interface Fields {
  name: string;
  description: string;
  enabled: boolean;
  channels: string;
}

interface State {
  keys: Key[] | null;
  areas: AccessKeyArea[];
  error: ApiError | null;
  /** The services the policy declares. */
  services: string[];
  /** What each integration is called, by its id in the policy. */
  names: Map<string, string>;
  /** The integrations this deployment has tools for. */
  offered: string[];
  /** The id of the picked key, or '' for none. */
  picked: string;
  sort: Sort | null;
}

interface Handlers {
  pick: (k: Key) => void;
  sort: (key: string) => void;
  create: () => void;
  edit: () => void;
  disable: () => void;
  enable: () => Promise<void>;
  remove: () => void;
}

const keyUrl = (id: string) => to('/api/access/keys/{id}', { id });
const pathOf = (id: string) => `${LIST}&key=${encodeURIComponent(id)}`;
const areaName = (id: string) => (own(KEY_AREA_LABELS, id) || ([id] as const))[0];
const usedAt = (k: Key) => (k.last_used_at && hasTime(k.last_used_at) ? new Date(k.last_used_at).getTime() : 0);

// Write includes read, so it wins over read.
function levelsOf(grant: AccessGrant | undefined) {
  const out: Record<string, AccessAction> = {};
  for (const id of (grant && grant.read) || []) out[id] = 'read';
  for (const id of (grant && grant.write) || []) out[id] = 'write';
  return out;
}

// Ticking write gives read too, and unticking write keeps read.
const levelAfter = (which: AccessAction, checked: boolean): Level => (checked ? which : which === 'write' ? 'read' : '');

function levelRow({ what, label, level, writable, set }: { what: string; label: unknown; level: AccessAction | undefined; writable: boolean; set: (level: Level) => void }) {
  return html`<div class="level-row">
    <div class="level-what">${label}</div>
    <label class="check"><input type="checkbox" aria-label="${what}: read" .checked=${live(!!level)} ?disabled=${level === 'write'} @change=${(e: Event) => set(levelAfter('read', checkedOf(e)))}><span>Read</span></label>
    ${writable
      ? html`<label class="check"><input type="checkbox" aria-label="${what}: write" .checked=${live(level === 'write')} @change=${(e: Event) => set(levelAfter('write', checkedOf(e)))}><span>Write</span></label>`
      : html`<span></span>`}
  </div>`;
}

// The new key is held only while this sheet shows it, and for as long as the offer to show it once more stands.
function showToken(key: { name: string }, token: string, again = false) {
  const held = { copied: false, said: '' };
  const check = `curl -sS -H "Authorization: Bearer $ARBETERN_API_KEY" ${location.origin}/api/me`;
  const copy = async (event: Event) => {
    const button = event.currentTarget;
    const field = button instanceof Element ? button.closest('.token-row')?.querySelector('input') : null;
    try {
      await copyText(token);
      held.copied = true;
      held.said = 'Copied. Put it in your secret store now.';
    } catch {
      if (field) field.select();
      held.said = 'It could not be copied for you. The key is selected: copy it by hand.';
    }
    sheet.redraw();
  };
  const sheet = openSheet({
    title: 'Copy the key now',
    note: `${key.name} API key`,
    page: 'access',
    view: () => html`
      ${message({ kind: 'alert', title: 'This is the only time the key is shown', note: 'Only a hash of it is stored, so nobody can read it back. If it is lost, delete this key and create another.' })}
      <div class="form-row">
        <label class="field-label" for="new-key-token">API key</label>
        <div class="token-row">
          <input class="field mono" id="new-key-token" type="text" readonly .value=${token} spellcheck="false" autocomplete="off" aria-describedby="new-key-hint" @focus=${(e: Event) => { if (e.target instanceof HTMLInputElement) e.target.select() }}>
          <button type="button" class="button primary" @click=${copy}>${icon(held.copied ? 'check' : 'copy', { size: 16 })}${held.copied ? 'Copied' : 'Copy key'}</button>
        </div>
        <p class="small copy-said" role="status">${held.said}</p>
        <p class="field-hint small dim" id="new-key-hint">Send it as <span class="code">Authorization: Bearer &lt;key&gt;</span>. Keep it in a secret store, never in a repository, a ticket or a chat.</p>
      </div>
      <div class="form-row">
        <p class="field-label">Check it</p>
        <pre class="output mono as-written" tabindex="0">${check}</pre>
        <p class="field-hint small dim">Answers with what the key resolves to: its name, its API levels and what its sessions may reach.</p>
      </div>`,
    onClose() {
      if (held.copied || again) return;
      toast('The new key was not copied, and it cannot be read back later.', { action: { label: 'Show it once more', run: () => showToken(key, token, true) } });
    },
  });
}

/** The API keys of the deployment: create one and see it once, change what it may do, disable or delete it. */
export function keysTab(ctx: PageContext, draw: () => void) {
  const s: State = { keys: null, areas: [], error: null, services: [], names: new Map(), offered: [], picked: '', sort: null };
  const confirm = confirmer(() => draw());
  const intName = (id: string) => s.names.get(id) || id;
  const pickedKey = () => (s.keys || []).find(k => k.id === s.picked) || null;

  function show([keys, policy, catalog, cards, connectors]: Loaded) {
    s.error = keys.error || null;
    if (!keys.error) {
      s.keys = keys.data.keys || [];
      s.areas = keys.data.areas || [];
      s.services = Object.keys((policy.data && policy.data.services) || {}).sort();
      s.names = new Map([...policyCards(cards.data)].map(([id, c]): [string, string] => [id, c.name]));
      for (const c of connectors.data || []) s.names.set('mcp:' + c.id, c.name);
      for (const [id, name] of Object.entries<string>((catalog.data && catalog.data.labels) || {})) if (!s.names.has(id)) s.names.set(id, name);
      s.offered = [...new Set(((catalog.data && catalog.data.tools) || []).map(t => t.integration))];
    }
    draw();
  }

  const load = () => api.swr(['/api/access/keys', '/api/access/policy', '/api/access/catalog', '/api/integrations', '/api/mcp'], results => { if (ctx.alive()) show(results) });

  function openForm(k: Key | null) {
    const isNew = !k;
    const perms: AccessKeyPermissions = (k && k.permissions) || {};
    const draft = { api: { ...(perms.api || {}) }, reach: levelsOf(perms.integrations), start: new Set(perms.start || []) };
    const startNames = [...new Set([...s.services, ...draft.start])].sort();
    const reachIds = [...new Set([...s.offered, ...Object.keys(draft.reach)])].sort((a, b) => intName(a).localeCompare(intName(b)));
    const bodyOf = (values: Fields) => ({
      name: values.name,
      description: values.description,
      enabled: values.enabled,
      permissions: {
        api: Object.fromEntries(s.areas.filter(a => draft.api[a.id]).map((a): [string, AccessAction | undefined] => [a.id, draft.api[a.id]])),
        start: startNames.filter(name => draft.start.has(name)),
        integrations: { read: reachIds.filter(id => draft.reach[id] === 'read'), write: reachIds.filter(id => draft.reach[id] === 'write') },
        channels: values.channels.toUpperCase().split(/[\s,]+/).filter(Boolean),
      },
    });
    const before = isNew ? null : bodyOf({ name: k.name, description: k.description || '', enabled: !!k.enabled, channels: (perms.channels || []).join(', ') });
    const setLevel = (levels: Record<string, AccessAction>, id: string) => (level: Level) => {
      if (level) levels[id] = level; else delete levels[id];
      sheet.redraw();
    };

    const sheet = openSheet({
      title: isNew ? 'New API key' : 'Edit API key',
      note: isNew ? 'A credential for scripts, with permissions of its own.' : k.name,
      saveLabel: isNew ? 'Create key' : 'Save changes',
      page: 'access',
      view: () => html`
        ${textField({ name: 'name', label: 'Name', value: k ? k.name : '', maxlength: 64, placeholder: 'ci-deploy', required: true,
          hint: 'Its work is attributed to this name, as “ci-deploy API key”. Letters, digits, spaces and . _ -' })}
        ${textField({ name: 'description', label: 'Description', value: k ? k.description || '' : '', maxlength: 240, placeholder: 'What it is for and who holds it' })}
        <fieldset class="form-row">
          <legend class="field-label">Console API</legend>
          <div class="level-rows">${s.areas.map(a => {
            const [name, read, write] = own(KEY_AREA_LABELS, a.id) || [a.id, '', ''];
            const about = [read ? `Read: ${read}.` : '', write ? `Write: ${write}.` : ''].filter(Boolean).join(' ');
            return levelRow({ what: name, label: html`${name}${about ? html`<span class="small dim">${about}</span>` : nothing}`, level: draft.api[a.id], writable: a.writable, set: setLevel(draft.api, a.id) });
          })}</div>
          <p class="field-hint small dim">An area left blank is closed to the key, and write includes read. The access policy, the audit log and API keys themselves are never open to one.</p>
        </fieldset>
        ${startNames.length ? html`<fieldset class="form-row checks">
          <legend class="field-label">Start runs</legend>
          ${startNames.map(name => html`<label class="check"><input type="checkbox" .checked=${live(draft.start.has(name))}
            @change=${(e: Event) => { if (checkedOf(e)) draft.start.add(name); else draft.start.delete(name) }}><span><span class="code">${name}</span>${s.services.includes(name) ? nothing : html` ${tag('Not in the policy')}`}</span></label>`)}
          <p class="field-hint small dim">Services whose workflows it may run and whose dashboards it may render or refresh, without write on either area. The run itself acts as the service. Nothing runs as a service the policy does not declare.</p>
        </fieldset>` : nothing}
        ${reachIds.length ? html`<fieldset class="form-row">
          <legend class="field-label">Integrations for its sessions</legend>
          <div class="level-rows">${reachIds.map(id => levelRow({
            what: intName(id),
            label: html`<span class="row-title">${logo(id)}<span>${intName(id)}</span>${s.offered.includes(id) ? nothing : tag('Not offered here')}</span>`,
            level: draft.reach[id], writable: true, set: setLevel(draft.reach, id),
          }))}</div>
          <p class="field-hint small dim">What a session the key opens may reach; opening one takes write on Sessions. Nobody is present to confirm a key’s writes, so they run unasked.</p>
        </fieldset>` : nothing}
        ${textField({ name: 'channels', label: 'Slack channels', value: (perms.channels || []).join(', '), placeholder: 'Any', code: true,
          hint: 'Channel ids its sessions may post in, comma-separated. Empty means any channel the Slack app is in.' })}
        ${checkField({ name: 'enabled', label: 'Enabled', checked: !k || !!k.enabled, hint: 'A disabled key is refused until it is enabled again.' })}`,
      async save(values) {
        const body = bodyOf({ name: textOf(values, 'name'), description: textOf(values, 'description'), enabled: tickOf(values, 'enabled'), channels: textOf(values, 'channels') });
        if (!body.name) throw new Error('Give the key a name.');
        if (!k || !before) {
          const made = await api.post('/api/access/keys', body);
          return () => {
            load();
            showToken(made.key || body, made.token);
          };
        }
        const changes = changedFields(before, body);
        if (!changes) return undefined;
        await api.patch(keyUrl(k.id), changes);
        return () => {
          toast(`${body.name} was saved`);
          load();
        };
      },
    });
  }

  const newButton = () => html`<button type="button" class="button primary" @click=${on.create}>${icon('plus', { size: 16, weight: 'bold' })}New API key</button>`;

  function view() {
    if (s.error && !s.keys) {
      const refused = s.error.status === 403;
      return couldNotLoad({ title: 'The API keys could not be listed', error: refused ? null : s.error, note: refused ? 'The server refused: API keys are for access admins.' : 'Keys that were handed out keep working.', retry: load });
    }
    if (!s.keys) return loading('API keys', 3);
    if (!s.keys.length) {
      return firstUse({ title: 'No API keys yet', note: 'A key lets a script call this console’s API as itself, with only the permissions ticked for it. Create one for a script that should do that.', action: newButton() });
    }
    const rows = sortRows(s.keys, s.sort || { key: 'name', down: false }, { name: k => String(k.name).toLowerCase(), status: k => (k.enabled ? 0 : 1), used: usedAt });
    return html`<p class="tab-text">A key lets a script call this console’s API as itself, with only the permissions ticked for it. What it changes is recorded in the audit log under its name.</p>
      ${pickTable({
        label: 'API keys',
        rows,
        key: k => k.id,
        picked: s.picked,
        onPick: on.pick,
        sort: s.sort,
        onSort: on.sort,
        name: k => k.name,
        note: k => k.description || '',
        columns: [
          { name: 'API key', sort: 'name', width: '40%', cell: () => nothing },
          { name: 'Status', sort: 'status', width: '18%', cell: k => (k.enabled ? status('done', 'Enabled') : status('paused', 'Disabled')) },
          { name: 'Last used', sort: 'used', width: '18%', cell: k => ago(k.last_used_at, 'Never') },
          { name: 'Created by', width: '24%', cell: k => person(k.created_by) },
        ],
      })}`;
  }

  function summary() {
    if (!s.keys) return nothing;
    const sending = html`<p class="pane-text">A script sends its key with every request, as <span class="code">Authorization: Bearer &lt;key&gt;</span>. The <a href="/ui/api">API reference</a> says what each call takes.</p>`;
    if (!s.keys.length) return html`<h2 class="type-details">How a key is sent</h2>${sending}`;
    const stale = Date.now() - STALE_MS;
    return html`<h2 class="type-details">All API keys</h2>
      <p class="small dim">Pick a key to see what it may do.</p>
      ${facts([
        ['Enabled', s.keys.filter(k => k.enabled).length],
        ['Disabled', s.keys.filter(k => !k.enabled).length],
        ['Never used', s.keys.filter(k => !usedAt(k)).length],
        ['Not used for 30 days or longer', s.keys.filter(k => usedAt(k) && usedAt(k) < stale).length],
      ])}
      <h3 class="subhead">How a key is sent</h3>
      ${sending}`;
  }

  const by = (when: string | undefined, who: string | undefined) => html`${ago(when)}${who ? html` by ${person(who)}` : nothing}`;

  function details(k: Key) {
    const p: AccessKeyPermissions = k.permissions || {};
    const held: Record<string, AccessAction> = p.api || {};
    const areas = s.areas.filter(a => held[a.id]);
    const starts = p.start || [];
    const reach = Object.entries(levelsOf(p.integrations)).sort(([a], [b]) => intName(a).localeCompare(intName(b)));
    const channels = p.channels || [];
    return html`<h2 class="type-details wrap">${k.name}</h2>
      ${k.description ? html`<p class="small dim">${k.description}</p>` : nothing}
      <div class="status-block">${mark(k.enabled ? 'done' : 'paused')}<div><h3>${k.enabled ? 'Enabled' : 'Disabled'}</h3>
        <p class="small">${k.enabled ? 'Requests that send it are accepted.' : 'Every request that sends it is refused until it is enabled again.'}</p></div></div>
      ${confirm.isOpen('disable') ? confirm.view('disable') : html`<div class="actions">
        ${k.enabled
          ? html`<button type="button" class="button" @click=${on.disable}>Disable</button>`
          : html`<button type="button" class="button primary" @click=${act(on.enable, 'The API key was not enabled.')}>Enable</button>`}
        <button type="button" class="button" @click=${on.edit}>Edit</button>
      </div>`}
      ${areas.length || starts.length || reach.length ? nothing : message({ kind: 'info', title: 'No permissions yet', note: 'It can only ask who it is.' })}
      ${facts([
        ['Starts with', html`<span class="code">arbk_${k.id}…</span>`],
        ['Created', hasTime(k.created_at) ? by(k.created_at, k.created_by) : null],
        ['Changed', hasTime(k.updated_at) ? by(k.updated_at, k.updated_by) : null],
        ['Last used', hasTime(k.last_used_at) ? html`${ago(k.last_used_at)}<div class="dim">Recorded every ten minutes at most</div>` : 'Never'],
      ])}
      <h3 class="subhead">Console API</h3>
      ${areas.length
        ? html`<dl class="facts names">${areas.map(a => html`<dt>${areaName(a.id)}</dt><dd>${own(LEVEL_WORDS, held[a.id]) || held[a.id]}</dd>`)}</dl>`
        : html`<p class="pane-text dim">Closed to every area.</p>`}
      ${starts.length ? html`<h3 class="subhead">Starts runs of</h3>
        <dl class="facts names">${starts.map(name => html`<dt><span class="code">${name}</span></dt><dd>${s.services.includes(name) ? 'Service' : html`<span class="dim">Not in the policy, so nothing runs as it</span>`}</dd>`)}</dl>` : nothing}
      ${reach.length ? html`<h3 class="subhead">Its sessions reach</h3>
        <dl class="facts names">${reach.map(([id, level]) => html`<dt><span class="row-title">${logo(id)}<span>${intName(id)}</span></span></dt>
          <dd>${LEVEL_WORDS[level]}${s.offered.includes(id) ? nothing : html`<div class="dim">Not offered here</div>`}</dd>`)}</dl>` : nothing}
      ${channels.length ? html`<h3 class="subhead">Slack channels</h3>
        <p class="pane-text">Its sessions may post only in <span class="code wrap">${channels.join(', ')}</span>.</p>` : nothing}
      ${confirm.isOpen('delete') ? confirm.view('delete') : html`<div class="actions end"><button type="button" class="button danger" @click=${on.remove}>Delete key</button></div>`}`;
  }

  function pane() {
    if (!s.picked) return summary();
    const toList = html`<a class="back-link to-list" href=${LIST}>${icon('back', { size: 16 })}All API keys</a>`;
    if (!s.keys) return html`${toList}${s.error ? nothing : loading('the API key', 3)}`;
    const k = pickedKey();
    if (!k) return html`${toList}${message({ kind: 'find', title: 'There is no such API key', note: 'It may have been deleted, or its address mistyped.' })}`;
    return html`${toList}${details(k)}`;
  }

  const on: Handlers = {
    pick: k => ctx.go(k.id === s.picked ? LIST : pathOf(k.id)),
    sort: key => { s.sort = nextSort(s.sort, key); draw() },
    create: () => openForm(null),
    edit() {
      const k = pickedKey();
      if (k) openForm(k);
    },
    disable() {
      const k = pickedKey();
      if (!k) return;
      confirm.ask('disable', {
        title: `Disable ${k.name}?`, note: 'Every request that sends it is refused until it is enabled again.', yes: 'Disable key', no: 'Keep it enabled', danger: false, failed: 'The API key was not disabled.',
        run: async () => {
          await api.patch(keyUrl(k.id), { enabled: false });
          toast(`${k.name} was disabled`);
          await load();
        },
      });
    },
    async enable() {
      const k = pickedKey();
      if (!k) return;
      await api.patch(keyUrl(k.id), { enabled: true });
      toast(`${k.name} was enabled`);
      await load();
    },
    remove() {
      const k = pickedKey();
      if (!k) return;
      confirm.ask('delete', {
        title: `Delete the ${k.name} API key?`, note: DELETE_NOTE, yes: 'Delete key', failed: 'The API key was not deleted.',
        run: async () => {
          await api.del(keyUrl(k.id));
          toast(`${k.name} was deleted`);
          await load();
          if (ctx.alive()) ctx.go(LIST);
        },
      });
    },
  };

  return {
    load,
    view,
    pane,
    paneLabel: () => (s.picked ? 'The picked API key' : 'About API keys'),
    showing: () => (s.picked ? 'details' : 'list'),
    actions: () => (s.keys && s.keys.length ? newButton() : nothing),
    route() {
      const next = ctx.query.get('key') || '';
      if (next === s.picked) return;
      s.picked = next;
      confirm.close();
    },
  };
}
