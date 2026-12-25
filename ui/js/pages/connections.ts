import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { IntegrationView as Integration, McpConnector as Connector, McpOAuth, McpToolInfo, Permission } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { valueOf } from '../dom.js';
import { html, svg, nothing } from '../view.js';
import { hasRole, mayRead, mayWrite, policyIdOf, SENSITIVE_HINT } from '../state.js';
import { plural, hasTime, fmtDateTime } from '../format.js';
import { logo } from '../lib/logos.js';
import { openSheet } from '../lib/sheet.js';
import { act, toast, toastError } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { mark } from '../parts/marks.js';
import type { MarkKind } from '../parts/marks.js';
import { pageHead, sectionHead, facts, tabs, tag, fold } from '../parts/layout.js';
import { loading, couldNotLoad, noMatch, firstUse, none, message } from '../parts/states.js';
import { pickTable, nextSort, sortRows } from '../parts/table.js';
import type { Sort } from '../parts/table.js';
import { search as searchBox, select, textField, checkField, changedFields, textOf, tickOf } from '../parts/fields.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { person, ago } from '../parts/people.js';

const TABS = {
  integrations: {
    href: '/ui/integrations', name: 'Integrations', all: 'All integrations',
    note: 'What arbetern is connected to and with which permissions, and what the access policy lets you do through each.',
  },
  connectors: {
    href: '/ui/mcp', name: 'Connectors', all: 'All connectors',
    note: 'MCP servers whose tools sessions can be offered. Each connector is one integration in the access policy; a tool its server marks read-only is a read, any other is a write the asker confirms first.',
  },
};
const STATES = [['', 'Any state'], ['on', 'Connected'], ['off', 'Not set up']];
const DELETE_NOTE = 'Its tools disappear from sessions immediately, and its stored credentials are removed. You cannot undo it.';
const OFFERED_NOT = 'Sessions are not offered its tools';

type Tab = keyof typeof TABS;

interface Shown {
  /** Without one, the circle of something that is not there yet. */
  mark?: MarkKind;
  word: string;
  /** A second line under the word. */
  more?: unknown;
}

interface Standing extends Shown {
  is: 'on' | 'off' | 'failed' | 'new' | 'disabled';
  /** The sentence the pane says about it. */
  said: string;
  /** What to do about it. */
  next?: string;
  /** How many permissions it requires are missing. */
  missing?: number;
}

interface State {
  /** '' until the address has been read. */
  tab: Tab | '';
  /** The id of the picked integration or connector, or '' for none. */
  picked: string;
  cards: Integration[] | null;
  cardsError: ApiError | null;
  connectors: Connector[] | null;
  connectorsError: ApiError | null;
  query: string;
  state: string;
  sort: Sort | null;
  showTools: boolean;
  /** The connectors under test, by id. */
  testing: Set<string>;
}

interface Handlers {
  reload: () => void;
  pick: (row: { id: string }) => void;
  search: (value: string) => void;
  state: (value: string) => void;
  sort: (key: string) => void;
  clear: () => void;
  toggleTools: () => void;
  test: (id: string) => Promise<void>;
  create: () => void;
  edit: (id: string) => void;
  toggle: (id: string) => Promise<void>;
  remove: (id: string) => void;
}

const connectorApi = (id: string) => to('/api/mcp/{id}', { id });
const policyNameOf = (c: { id: string }) => `mcp:${c.id}`;
const nameOf = (x: { name: string; id: string }) => x.name || x.id;
const byName = (a: Connector, b: Connector) => nameOf(a).toLowerCase().localeCompare(nameOf(b).toLowerCase());
const wordsOf = (text: string) => text.toLowerCase().split(/\s+/).filter(Boolean);
const sensitiveNote = SENSITIVE_HINT.replace(/^Sensitive:\s*/, '').replace(/^./, c => c.toUpperCase());

// The shape of something that is not there yet: nothing was set up, or nothing was tested.
const offMark = (size = 18) => html`<svg class="mark mark-off" width=${size} height=${size} viewBox="0 0 18 18" aria-hidden="true">${svg`<circle cx="9" cy="9" r="6.5"></circle>`}</svg>`;

const shape = (st: Shown) => (st.mark ? mark(st.mark) : offMark());
const stateCell = (st: Shown) => html`<div class="status-block">${shape(st)}<div><span>${st.word}</span>${st.more ? html`<div class="dim">${st.more}</div>` : nothing}</div></div>`;

function hostOf(url: string) {
  try { return new URL(url).host } catch { return url || '' }
}

function integrationState(i: Integration): Standing {
  if (!i.configured) return { is: 'off', word: 'Not set up', said: `arbetern holds no credentials for it. ${OFFERED_NOT}.` };
  const missing = (i.permissions || []).filter(p => p.required && !p.extra && p.granted === false).length;
  if (missing) {
    return {
      is: 'on', mark: 'failed', word: `${plural(missing, 'permission')} missing`, missing,
      said: `It is connected, but ${missing === 1 ? 'a permission it requires is' : 'permissions it requires are'} missing. The tools that need ${missing === 1 ? 'it' : 'them'} fail; the others work.`,
    };
  }
  return { is: 'on', mark: 'done', word: 'Connected', said: 'Sessions can be offered its tools, as far as the access policy grants them.' };
}

// A server that turns the credentials down needs them entered again; any other failure may pass on its own.
const refused = (error: string) => /\bHTTP 40[13]\b/.test(error) || /^oauth token:/.test(error);

function connectorState(c: Connector): Standing {
  const tools = (c.tools || []).length;
  if (!c.enabled) return { is: 'disabled', mark: 'paused', word: 'Disabled', said: `${OFFERED_NOT} until it is enabled.` };
  if (c.last_error) {
    return refused(c.last_error)
      ? { is: 'failed', mark: 'failed', word: 'Sign-in refused', more: ago(c.last_check), said: `The server turned down the credentials arbetern holds. ${OFFERED_NOT} until a test passes.`, next: 'Edit the connector and enter them again.' }
      : { is: 'failed', mark: 'failed', word: 'Last test failed', more: ago(c.last_check), said: `${OFFERED_NOT} until a test passes.`, next: '' };
  }
  if (hasTime(c.last_check)) {
    return tools
      ? { is: 'on', mark: 'done', word: 'Connected', more: plural(tools, 'tool'), said: 'Its tools are offered to the sessions the access policy grants it to.' }
      : { is: 'on', mark: 'done', word: 'Connected', more: 'No tools', said: 'The server answered, but it lists no tools.' };
  }
  return { is: 'new', word: 'Not tested yet', said: `${OFFERED_NOT} until a test has found them.` };
}

function accessOf(policyId: string) {
  if (!policyId) return { word: 'Not governed', fact: 'Not governed by the policy', none: true };
  if (mayWrite(policyId)) return { word: 'Read and write' };
  if (mayRead(policyId)) return { word: 'Read' };
  return { word: 'Not granted', none: true };
}

const accessFact = (policyId: string) => {
  const a = accessOf(policyId);
  return a.fact || a.word;
};

const toolsHead = (s: State, on: Handlers, count: number) => html`<h3 class="subhead">${fold({ open: s.showTools, text: plural(count, 'tool'), onToggle: on.toggleTools })}</h3>`;

const accessCell = (policyId: string) => {
  const a = accessOf(policyId);
  return a.none ? html`<span class="dim">${a.word}</span>` : a.word;
};

function integrationsList(s: State, on: Handlers) {
  if (s.cardsError && !s.cards) return couldNotLoad({ title: 'The integrations could not be listed', error: s.cardsError, note: 'Sessions still use them.', retry: on.reload });
  if (!s.cards) return loading('integrations');
  if (!s.cards.length) return none('No integrations found.');
  const words = wordsOf(s.query);
  const rows = sortRows(
    s.cards.filter(i => (!s.state || integrationState(i).is === s.state) && words.every(w => `${i.name} ${i.id} ${i.auth_mode || ''}`.toLowerCase().includes(w))),
    s.sort,
    { name: i => nameOf(i).toLowerCase(), state: i => { const st = integrationState(i); return st.missing ? 0 : st.is === 'on' ? 1 : 2 } },
  );
  const filtered = !!(words.length || s.state);
  const connected = s.cards.filter(i => i.configured).length;
  return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${searchBox({ label: 'Find an integration by name', placeholder: 'Find an integration', value: s.query, onInput: on.search })}
      ${select({ label: 'State', value: s.state, options: STATES, onChange: on.state })}
      <p class="count small dim" aria-live="polite">${filtered ? `${rows.length} of ${s.cards.length}` : `${connected} of ${s.cards.length} connected`}</p>
    </form>
    ${rows.length ? html`<div class="logos">${pickTable({
      label: 'Integrations', rows, key: i => i.id, picked: s.picked, onPick: on.pick, sort: s.sort, onSort: on.sort,
      name: i => html`${logo(i.id)}<span>${nameOf(i)}</span>`,
      note: i => html`${i.auth_mode ? html`<span>${i.auth_mode}</span>` : nothing}${i.sensitive ? tag('Sensitive') : nothing}`,
      columns: [
        { name: 'Integration', sort: 'name', width: '46%', cell: () => nothing },
        { name: 'State', sort: 'state', width: '30%', cell: i => stateCell(integrationState(i)) },
        { name: 'Your access', width: '24%', cell: i => accessCell(policyIdOf(i.id)) },
      ],
    })}</div>` : noMatch({ title: 'No integration matches', note: 'Try another name, or look in any state.', clear: on.clear })}`;
}

function permissionRow(p: Permission) {
  const missing = p.granted === false;
  const lead = p.extra ? icon('info', { size: 18, cls: 'dim' })
    : p.granted === true ? mark('done')
      : missing ? (p.required ? mark('failed') : offMark())
        : html`<span></span>`;
  const word = p.extra ? 'Extra' : p.granted === true ? 'Granted' : missing ? 'Missing' : 'Not checked';
  return html`<li>
    ${lead}
    <div><span class="code wrap">${p.scope}</span><div class="dim">${p.description || (p.extra ? 'Not used by arbetern' : '')}</div></div>
    <div class="row-end"><span>${word}</span><div class="dim">${p.extra ? '' : p.required ? 'Required' : 'Optional'}</div></div>
  </li>`;
}

function integrationDetails(s: State, on: Handlers) {
  const tab = TABS.integrations;
  const toList = html`<a class="back-link to-list" href=${tab.href}>${icon('back', { size: 16 })}${tab.all}</a>`;
  if (!s.cards) return html`${toList}${s.cardsError ? nothing : loading('the integration', 3)}`;
  const i = s.cards.find(x => x.id === s.picked);
  if (!i) return html`${toList}${message({ kind: 'find', title: 'There is no such integration', note: 'Its address may be mistyped. The list has every integration.' })}`;
  const st = integrationState(i);
  const policyId = policyIdOf(i.id);
  const perms = i.permissions || [];
  const tools = i.tools || [];
  return html`${toList}
    <h2 class="type-details with-logo">${logo(i.id)}<span>${nameOf(i)}</span></h2>
    <div class="status-block">${shape(st)}<div><h3>${st.word}</h3><p class="small">${st.said}</p></div></div>
    ${i.sensitive ? message({ kind: 'lock', title: 'Sensitive', note: sensitiveNote }) : nothing}
    ${facts([
      ['Signs in with', i.auth_mode || null],
      ['Governed as', policyId ? html`<span class="code">${policyId}</span>` : null],
      ['Your access', accessFact(policyId)],
      ...Object.entries(i.active_models || {}).map(([name, value]): [unknown, unknown] => [name, html`<span class="wrap">${value}</span>`]),
    ])}
    <h3 class="subhead">${plural(perms.length, 'permission')}</h3>
    ${perms.length ? html`<ul class="pane-rows two-lines">${perms.map(permissionRow)}</ul>` : html`<p class="pane-text dim">This integration lists no permissions.</p>`}
    ${tools.length ? html`${toolsHead(s, on, tools.length)}
      ${s.showTools ? html`<ul class="tool-list">${tools.map(t => html`<li><span class="code wrap">${t.name}</span>${t.description ? html`<p class="dim">${t.description}</p>` : nothing}</li>`)}</ul>` : nothing}`
      : html`<h3 class="subhead">No tools</h3><p class="pane-text dim">No tools are exposed by this integration.</p>`}`;
}

function integrationsSummary(s: State) {
  if (!s.cards) return nothing;
  const states = s.cards.map(integrationState);
  return html`<h2 class="type-details">${TABS.integrations.all}</h2>
    <p class="small dim">Pick an integration to see its permissions and its tools.</p>
    ${facts([
      ['Connected', states.filter(st => st.is === 'on').length],
      ['Missing a permission they require', states.filter(st => st.missing).length],
      ['Not set up', states.filter(st => st.is === 'off').length],
      ['Marked sensitive', s.cards.filter(i => i.sensitive).length],
    ])}`;
}

function toolsText(tools: McpToolInfo[]) {
  const reads = tools.filter(t => t.read_only).length;
  const writes = tools.length - reads;
  if (!writes) return tools.length === 1 ? 'It only reads.' : 'All of them only read.';
  const confirmed = writes === 1 ? 'a write that the asker confirms first' : 'writes that the asker confirms first';
  if (!reads) return tools.length === 1 ? `It counts as ${confirmed}.` : `All of them count as ${confirmed}.`;
  return `${reads} only ${reads === 1 ? 'reads' : 'read'}, ${writes} ${writes === 1 ? 'counts' : 'count'} as ${confirmed}.`;
}

function connectorsList(s: State, on: Handlers) {
  const admin = hasRole('connector_admin');
  if (s.connectorsError && !s.connectors) return couldNotLoad({ title: 'The connectors could not be listed', error: s.connectorsError, note: 'Sessions still use them.', retry: on.reload });
  if (!s.connectors) return loading('connectors');
  if (!s.connectors.length) {
    return firstUse({
      title: 'No connectors yet',
      note: admin ? 'A connector is an MCP server. Add one to offer its tools to sessions.' : 'A connector is an MCP server whose tools sessions can be offered. A connector admin can add one.',
      action: admin ? html`<button type="button" class="button primary" @click=${on.create}>${icon('plus', { size: 16, weight: 'bold' })}Add connector</button>` : undefined,
    });
  }
  const words = wordsOf(s.query);
  const rows = sortRows(
    s.connectors.filter(c => words.every(w => `${c.name} ${c.description || ''} ${hostOf(c.url)} ${c.server_name || ''}`.toLowerCase().includes(w))),
    s.sort,
    { name: c => nameOf(c).toLowerCase(), state: c => ['failed', 'new', 'on', 'disabled'].indexOf(connectorState(c).is) },
  );
  const stateOf = (c: Connector): Shown => (s.testing.has(c.id) ? { mark: 'working', word: 'Testing' } : connectorState(c));
  return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${searchBox({ label: 'Find a connector by name or server', placeholder: 'Find a connector', value: s.query, onInput: on.search })}
      <p class="count small dim" aria-live="polite">${words.length ? `${rows.length} of ${s.connectors.length}` : plural(s.connectors.length, 'connector')}</p>
    </form>
    ${rows.length ? pickTable({
      label: 'Connectors', rows, key: c => c.id, picked: s.picked, onPick: on.pick, sort: s.sort, onSort: on.sort,
      name: nameOf,
      note: c => html`<span>${hostOf(c.url)}</span>${c.sensitive ? tag('Sensitive') : nothing}`,
      columns: [
        { name: 'Connector', sort: 'name', width: '46%', cell: () => nothing },
        { name: 'State', sort: 'state', width: '30%', cell: c => stateCell(stateOf(c)) },
        { name: 'Your access', width: '24%', cell: c => accessCell(policyNameOf(c)) },
      ],
    }) : noMatch({ title: 'No connector matches', note: 'Try another name.', clear: on.clear, clearLabel: 'Clear search' })}`;
}

function connectorDetails(s: State, on: Handlers, confirm: Confirmer) {
  const tab = TABS.connectors;
  const toList = html`<a class="back-link to-list" href=${tab.href}>${icon('back', { size: 16 })}${tab.all}</a>`;
  if (!s.connectors) return html`${toList}${s.connectorsError ? nothing : loading('the connector', 3)}`;
  const c = s.connectors.find(x => x.id === s.picked);
  if (!c) return html`${toList}${message({ kind: 'find', title: 'There is no such connector', note: 'It may have been deleted, or its address mistyped. The list has every connector.' })}`;
  const admin = hasRole('connector_admin');
  const testing = s.testing.has(c.id);
  const st = connectorState(c);
  const tools = c.tools || [];
  const server = [c.server_name, c.server_version].filter(Boolean).join(' ');
  const headers = Object.keys(c.headers || {});
  return html`${toList}
    <h2 class="type-details">${nameOf(c)}</h2>
    ${c.description ? html`<p class="small dim">${c.description}</p>` : nothing}
    <p class="code wrap address">${c.url}</p>
    ${testing
      ? html`<div class="status-block">${mark('working')}<div><h3>Testing</h3><p class="small">arbetern is asking the server for its tools.</p></div></div>`
      : html`<div class="status-block">${shape(st)}<div><h3>${st.word}</h3><p class="small">${st.said}${st.next ? ` ${st.next}` : ''}</p>
        ${c.last_error ? html`<p class="small wrap said">${c.last_error}</p>` : nothing}</div></div>`}
    ${admin ? html`<div class="actions">
      <button type="button" class="button primary" aria-busy=${testing ? 'true' : nothing} @click=${act(() => on.test(c.id), 'The connector was not tested.')}>Test now</button>
      <button type="button" class="button" @click=${() => on.edit(c.id)}>Edit</button>
      <button type="button" class="button" @click=${act(() => on.toggle(c.id), 'The connector was not changed.')}>${c.enabled ? 'Disable' : 'Enable'}</button>
    </div>` : nothing}
    ${c.sensitive ? message({ kind: 'lock', title: 'Sensitive', note: sensitiveNote }) : nothing}
    ${facts([
      ['Server', server || null],
      ['Protocol', c.protocol_version || null],
      ['OAuth', c.oauth ? 'Client credentials' : null],
      ['Headers', headers.length ? html`<span class="wrap">${headers.join(', ')}</span>` : null],
      ['Credentials', c.oauth || headers.length ? null : 'None'],
      ['Governed as', html`<span class="code wrap">${policyNameOf(c)}</span>`],
      ['Your access', accessFact(policyNameOf(c))],
      ['Last tested', hasTime(c.last_check) ? ago(c.last_check) : 'Never'],
      ['Added by', c.created_by ? person(c.created_by) : null],
      ['Added', hasTime(c.created_at) ? fmtDateTime(c.created_at) : null],
    ])}
    ${tools.length ? html`${toolsHead(s, on, tools.length)}
      <p class="pane-text">${toolsText(tools)}${st.is === 'failed' ? ' This is what the last test that passed found.' : ''}</p>
      ${s.showTools ? html`<ul class="tool-list">${tools.map(t => html`<li><div class="tool-name"><span class="code wrap">${t.name}</span><span class="dim">${t.read_only ? 'Read' : 'Write'}</span></div>${t.description ? html`<p class="dim">${t.description}</p>` : nothing}</li>`)}</ul>` : nothing}`
      : html`<h3 class="subhead">No tools</h3><p class="pane-text dim">${hasTime(c.last_check) && !c.last_error ? 'The server lists none.' : 'A test that passes lists them here.'}</p>`}
    ${admin ? (confirm.isOpen('delete') ? confirm.view('delete') : html`<div class="actions end"><button type="button" class="button danger" @click=${() => on.remove(c.id)}>Delete connector</button></div>`) : nothing}`;
}

function connectorsSummary(s: State) {
  if (!s.connectors) return nothing;
  const states = s.connectors.map(connectorState);
  const count = (is: Standing['is']) => states.filter(st => st.is === is).length;
  const offered = s.connectors.filter(c => c.enabled && !c.last_error).reduce((n, c) => n + (c.tools || []).length, 0);
  return html`<h2 class="type-details">${TABS.connectors.all}</h2>
    <p class="small dim">${s.connectors.length ? 'Pick a connector to see its tools and when it was last tested.' : 'There is none yet.'}</p>
    ${facts([
      ['Connected', count('on')],
      ['Failed their last test', count('failed')],
      ['Not tested yet', count('new')],
      ['Disabled', count('disabled')],
      ['Tools offered to sessions', offered],
    ])}`;
}

interface Fields {
  name: string;
  description: string;
  url: string;
  enabled: boolean;
  sensitive: boolean;
  token_url: string;
  client_id: string;
  client_secret: string;
  scope: string;
}

interface ConnectorBody {
  name: string;
  description: string;
  url: string;
  headers: Record<string, string>;
  /** Left out to keep what is stored; a token URL of '' removes it. */
  oauth: Partial<McpOAuth> | undefined;
  enabled: boolean;
  sensitive: boolean;
}

function openConnectorForm(c: Connector | null, onSaved: (saved: Connector | null, sent: ConnectorBody) => void) {
  const isNew = !c;
  const e: Partial<Connector> = c || { enabled: true };
  const oauth: Partial<McpOAuth> = e.oauth || {};
  const draft = { headers: Object.entries(e.headers || {}).map(([key, value]) => ({ key, value })) };

  const headersOf = () => {
    const rows = draft.headers.map((h): [string, string] => [h.key.trim(), h.value.trim()]).filter(([key, value]) => key || value);
    rows.forEach(([key, value], i) => {
      if (!key || !value) throw new Error(`Header ${i + 1} needs both a name and a value. Fill it in, or remove it.`);
      if (rows.findIndex(([other]) => other.toLowerCase() === key.toLowerCase()) !== i) throw new Error(`The header ${key} is listed twice.`);
    });
    // Sorted, so the same headers in another order do not count as a change: sending them clears what the last test found.
    return Object.fromEntries(rows.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
  };
  const oauthOf = (values: Fields): ConnectorBody['oauth'] => {
    if (!values.token_url) {
      if (values.client_id || values.client_secret || values.scope) throw new Error('Enter the token URL, or clear the other OAuth fields.');
      return c && c.oauth ? { token_url: '' } : undefined;
    }
    return { token_url: values.token_url, client_id: values.client_id, client_secret: values.client_secret, scope: values.scope };
  };
  const read = (values: Fields): ConnectorBody => ({
    name: values.name, description: values.description, url: values.url,
    headers: headersOf(), oauth: oauthOf(values), enabled: values.enabled, sensitive: values.sensitive,
  });
  const before = isNew ? null : read({
    name: e.name || '', description: e.description || '', url: e.url || '', enabled: !!e.enabled, sensitive: !!e.sensitive,
    token_url: oauth.token_url || '', client_id: oauth.client_id || '', client_secret: oauth.client_secret || '', scope: oauth.scope || '',
  });

  const sheet = openSheet({
    title: isNew ? 'Add connector' : 'Edit connector',
    note: isNew ? 'A Model Context Protocol server that arbetern reaches over HTTP.' : nameOf(c),
    saveLabel: isNew ? 'Add and test' : 'Save changes',
    view: () => html`
      ${textField({ name: 'name', label: 'Name', value: e.name || '', maxlength: 80, required: true, placeholder: 'Internal docs search' })}
      ${textField({ name: 'description', label: 'Description', value: e.description || '', maxlength: 240, placeholder: 'What this server offers' })}
      ${textField({
        name: 'url', label: 'Server URL', value: e.url || '', required: true, code: true, placeholder: 'https://mcp.example.com/mcp',
        hint: `Streamable HTTP endpoint, reached from where arbetern runs.${isNew ? '' : ' Pointing it at another server drops the stored header values, which must then be entered again.'}`,
      })}
      <fieldset class="form-row">
        <legend class="field-label">Headers</legend>
        ${draft.headers.map((h, i) => html`<div class="task-edit-head">
          <input class="field" type="text" aria-label="Name of header ${i + 1}" placeholder="Header name" autocomplete="off" spellcheck="false" .value=${h.key} @input=${(ev: Event) => { h.key = valueOf(ev) }}>
          <input class="field mono" type="text" aria-label="Value of header ${i + 1}" placeholder="Value or \${ENV_VAR}" autocomplete="off" spellcheck="false" .value=${h.value} @input=${(ev: Event) => { h.value = valueOf(ev) }}>
          <button type="button" class="button" aria-label="Remove header ${i + 1}" @click=${() => { draft.headers.splice(i, 1); sheet.redraw() }}>Remove</button>
        </div>`)}
        <div class="actions"><button type="button" class="button" @click=${() => { draft.headers.push({ key: '', value: '' }); sheet.redraw() }}>Add a header</button></div>
        <p class="field-hint small dim">Sent on every request, for example Authorization. Write a value as \${TOKEN_ENV_VAR} to read it from the environment instead of storing it. Saved values are masked.</p>
      </fieldset>
      <div class="form-section">
        ${sectionHead('OAuth client credentials', 'Optional, instead of an Authorization header', { sub: true })}
        ${textField({
          name: 'token_url', label: 'Token URL', value: oauth.token_url || '', code: true, placeholder: 'https://auth.example.com/oauth/token',
          hint: 'arbetern exchanges the client ID and secret here for an access token, sends it with every request and renews it before it expires. Leave it empty to use headers only.',
        })}
        <div class="form-row form-pair">
          ${textField({ name: 'client_id', label: 'Client ID', value: oauth.client_id || '', code: true, placeholder: 'An ID, or ${MCP_…}' })}
          ${textField({ name: 'client_secret', label: 'Client secret', value: oauth.client_secret || '', code: true, placeholder: 'A secret, or ${MCP_…}' })}
        </div>
        ${textField({ name: 'scope', label: 'Scope', value: oauth.scope || '', code: true, hint: 'Only when the server needs one.' })}
      </div>
      <div class="form-section">
        ${checkField({ name: 'enabled', label: 'Enabled', checked: e.enabled !== false, hint: 'Off keeps the connector, and offers its tools to no session.' })}
        ${checkField({ name: 'sensitive', label: 'Sensitive', checked: !!e.sensitive, hint: SENSITIVE_HINT })}
        <p class="form-row small dim">Who may use the connector is not set here: grant ${isNew ? 'its name' : html`<span class="code">${policyNameOf(c)}</span>`} in the access policy${isNew ? ', which it gets when it is added' : ''}.</p>
      </div>`,
    async save(values) {
      const body = read({
        name: textOf(values, 'name'), description: textOf(values, 'description'), url: textOf(values, 'url'), enabled: tickOf(values, 'enabled'), sensitive: tickOf(values, 'sensitive'),
        token_url: textOf(values, 'token_url'), client_id: textOf(values, 'client_id'), client_secret: textOf(values, 'client_secret'), scope: textOf(values, 'scope'),
      });
      if (!body.name) throw new Error('Give the connector a name.');
      if (!/^https?:\/\/\S+$/i.test(body.url)) throw new Error('Enter the server URL, starting with https:// or http://.');
      const changes = before ? changedFields(before, body) : body;
      if (!changes) return undefined;
      // Another server starts without credentials, except for the ones sent along.
      if (!isNew && changes.url) Object.assign(changes, { headers: body.headers, oauth: body.oauth } satisfies Partial<ConnectorBody>);
      const saved = isNew ? await api.post('/api/mcp', body) : await api.patch(connectorApi(c.id), changes);
      return () => onSaved(saved || null, body);
    },
  });
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      tab: '', picked: '',
      cards: null, cardsError: null, connectors: null, connectorsError: null,
      query: '', state: '', sort: null, showTools: false, testing: new Set(),
    };
    const confirm = confirmer(() => draw());

    const draw = () => {
      if (!s.tab) return;
      const tab = TABS[s.tab];
      const connectors = s.tab === 'connectors';
      const add = connectors && hasRole('connector_admin') && s.connectors && s.connectors.length
        ? html`<button type="button" class="button primary" @click=${on.create}>${icon('plus', { size: 16, weight: 'bold' })}Add connector</button>` : undefined;
      ctx.show(s.picked ? 'details' : 'list');
      ctx.render(html`<main class="page has-picks">
          ${pageHead({ title: 'Connections', note: connectors && !hasRole('connector_admin') ? `${tab.note} Connectors are managed by connector admins.` : tab.note, actions: add })}
          ${tabs('Kinds of connection', [
            { href: TABS.integrations.href, name: TABS.integrations.name, count: s.cards ? s.cards.length : undefined },
            { href: TABS.connectors.href, name: TABS.connectors.name, count: s.connectors ? s.connectors.length : undefined },
          ], tab.href)}
          ${connectors ? connectorsList(s, on) : integrationsList(s, on)}
        </main>
        <aside class="pane picks" aria-label=${s.picked ? (connectors ? 'The picked connector' : 'The picked integration') : tab.all}>
          <div class="in-view">${connectors ? (s.picked ? connectorDetails(s, on, confirm) : connectorsSummary(s)) : (s.picked ? integrationDetails(s, on) : integrationsSummary(s))}</div>
        </aside>`);
    };

    const title = () => {
      if (!s.tab) return;
      const list = s.tab === 'connectors' ? s.connectors : s.cards;
      const item = s.picked && list ? list.find(x => x.id === s.picked) : null;
      ctx.title(item ? nameOf(item) : TABS[s.tab].name);
    };

    const loadCards = () => api.swr('/api/integrations', r => {
      if (!ctx.alive()) return;
      s.cardsError = r.error || null;
      if (!r.error) s.cards = r.data || [];
      title();
      draw();
    });

    const loadConnectors = () => api.swr('/api/mcp', r => {
      if (!ctx.alive()) return;
      s.connectorsError = r.error || null;
      if (!r.error) s.connectors = r.data || [];
      title();
      draw();
    });

    function fromAddress() {
      const tab = ctx.params.tab === 'connectors' ? 'connectors' : 'integrations';
      const picked = ctx.query.get('open') || '';
      if (tab === s.tab && picked === s.picked) return;
      if (tab !== s.tab) {
        s.query = '';
        s.state = '';
        s.sort = null;
        if (s.tab) (tab === 'connectors' ? loadConnectors : loadCards)();
      }
      s.tab = tab;
      s.picked = picked;
      s.showTools = false;
      confirm.close();
      title();
      draw();
    }

    // A write answers with the connector as it is now; when the answer is not one, the list is read again.
    function adopt(saved: Connector | null) {
      if (!ctx.alive()) return;
      if (saved && saved.id && s.connectors) {
        const { cleared_headers: _, ...c } = saved;
        s.connectors = s.connectors.some(x => x.id === c.id) ? s.connectors.map(x => (x.id === c.id ? c : x)) : [...s.connectors, c].sort(byName);
        title();
        draw();
      } else {
        loadConnectors();
      }
    }

    const find = (id: string) => (s.connectors || []).find(c => c.id === id);
    const pathOf = (tab: Tab, id: string) => (id ? `${TABS[tab].href}?open=${encodeURIComponent(id)}` : TABS[tab].href);

    async function test(id: string) {
      if (s.testing.has(id)) return;
      s.testing.add(id);
      draw();
      try {
        const c = await api.post(to('/api/mcp/{id}/test', { id }));
        if (!ctx.alive()) return;
        if (c && c.id) toast(c.last_error ? `${nameOf(c)} failed the test` : `${nameOf(c)} passed the test and lists ${plural((c.tools || []).length, 'tool')}`);
        adopt(c);
      } finally {
        s.testing.delete(id);
        if (ctx.alive()) draw();
      }
    }

    function saved(c: Connector | null, answer: Connector | null, sent: ConnectorBody) {
      const isNew = !c;
      const cleared = answer?.cleared_headers || [];
      adopt(answer);
      if (isNew && answer?.id) ctx.go(`${TABS.connectors.href}?open=${encodeURIComponent(answer.id)}`);
      if (answer && cleared.length) {
        toast(`${sent.name} now points at another server, so the stored values of these headers were dropped: ${cleared.join(', ')}. Enter them again, or its calls go out without them.`,
          { alert: true, action: { label: 'Edit connector', run: () => on.edit(answer.id) } });
        return;
      }
      toast(`${sent.name} was ${isNew ? 'added' : 'saved'}`);
      if (answer?.id && (isNew || !answer.last_check)) test(answer.id).catch((err: unknown) => toastError(err, 'The connector was not tested.'));
    }

    const on: Handlers = {
      reload: () => (s.tab === 'connectors' ? loadConnectors() : loadCards()),
      pick: row => { if (s.tab) ctx.go(pathOf(s.tab, row.id === s.picked ? '' : row.id)) },
      search: value => { s.query = value; draw() },
      state: value => { s.state = value; draw() },
      sort: key => { s.sort = nextSort(s.sort, key); draw() },
      clear() {
        s.query = '';
        s.state = '';
        draw();
      },
      toggleTools: () => { s.showTools = !s.showTools; draw() },
      test,
      create: () => openConnectorForm(null, (answer, sent) => saved(null, answer, sent)),
      edit(id) {
        const c = find(id);
        if (c) openConnectorForm(c, (answer, sent) => saved(c, answer, sent));
      },
      async toggle(id) {
        const c = find(id);
        if (!c) return;
        const answer = await api.patch(connectorApi(id), { enabled: !c.enabled });
        toast(`${nameOf(c)} was ${c.enabled ? 'disabled' : 'enabled'}`);
        adopt(answer);
      },
      remove(id) {
        const c = find(id);
        if (!c) return;
        confirm.ask('delete', {
          title: `Delete ${nameOf(c)}?`, note: DELETE_NOTE, yes: 'Delete connector', failed: 'The connector was not deleted.',
          run: async () => {
            await api.del(connectorApi(id));
            toast(`${nameOf(c)} was deleted`);
            if (!ctx.alive()) return;
            s.connectors = (s.connectors || []).filter(x => x.id !== id);
            ctx.go(TABS.connectors.href);
          },
        });
      },
    };

    ctx.onRoute(fromAddress);
    fromAddress();
    return Promise.all([loadCards(), loadConnectors()]);
  },
};
