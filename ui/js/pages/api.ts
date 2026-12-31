import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { PageContext } from '../router.js';
import { own } from '../data.js';
import { html, nothing, repeat } from '../view.js';
import { hasRole, ROLE_LABELS, state } from '../state.js';
import { fmtInt, fmtBytes, plural, errorSentence, shellQuote } from '../format.js';
import { finder } from '../lib/search.js';
import { pageHead, sectionHead, tag, fold } from '../parts/layout.js';
import { loading, couldNotLoad, noMatch, none, fieldError } from '../parts/states.js';
import { table } from '../parts/table.js';
import { textField, textArea, select, search } from '../parts/fields.js';
import { status } from '../parts/marks.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { icon } from '../parts/icons.js';
import { copyText, inDesktop } from '../lib/desktop.js';
import { copyWithSignIn, headerLine } from '../lib/gateway.js';
import { toast } from '../lib/toast.js';

const METHODS = ['get', 'post', 'put', 'patch', 'delete'];
const MAX_DEPTH = 6;
const SHOW_MAX = 200000;
const WAIT_MS = 60000;
const KEY_VAR = 'ARBETERN_API_KEY';
const COOKIE_VAR = 'ARBETERN_COOKIE';
const HEADER_VAR = 'ARBETERN_HEADER';
const ROLES = ROLE_LABELS;

// The parts of the OpenAPI document that this page reads; internal/apidoc writes it.

interface Schema {
  $ref?: string;
  type?: string;
  format?: string;
  properties?: Record<string, Schema>;
  items?: Schema;
  additionalProperties?: Schema | boolean;
}

/** A request body or an answer. */
interface Carrier {
  description?: string;
  content?: Record<string, { schema?: Schema }>;
}

interface RawParam {
  name: string;
  in?: string;
  required?: boolean;
  description?: string;
  schema?: Schema;
}

interface RawOp {
  tags?: string[];
  summary?: string;
  description?: string;
  operationId?: string;
  parameters?: RawParam[] | null;
  requestBody?: Carrier;
  responses?: Record<string, Carrier>;
  'x-role'?: string;
  'x-key'?: string;
  'x-undocumented'?: boolean;
}

interface SpecDoc {
  openapi?: string;
  info?: { description?: string; version?: string };
  tags?: { name: string; description?: string }[];
  paths?: Record<string, Record<string, RawOp>>;
  components?: { schemas?: Record<string, Schema>; securitySchemes?: Record<string, { name?: string; description?: string }> };
}

interface Param {
  name: string;
  /** path or query, as the document's "in" says. */
  where: string;
  required: boolean;
  description: string;
  type: string;
}

interface Op {
  id: string;
  method: string;
  path: string;
  group: string;
  summary: string;
  description: string;
  role: string;
  undocumented: boolean;
  stream: boolean;
  params: Param[];
  bodyType: string;
  bodyExample: string;
  answers: { code: string; description: string; type: string }[];
  /** What the search looks at besides the path and the summary. */
  words: string;
}

type Spec = ReturnType<typeof readSpec>;

/** What a person typed into an endpoint's "Try it". */
interface Typed {
  params: Record<string, string>;
  body: string;
}

interface Request {
  url: string;
  body: string;
  /** The names of the required parameters that are still empty. */
  missing: string[];
}

interface Result {
  status: number;
  statusText: string;
  type: string;
  text: string;
  ms: number;
  method: string;
  url: string;
}

/** What a script signs in with; the header is the cookie of this browser as the server hands it out, where it does. */
type Mode = 'key' | 'cookie' | 'header';

interface State {
  spec: Spec | null;
  error: ApiError | null;
  query: string;
  group: string;
  mode: Mode;
  secrets: Record<Mode, string>;
  copying: boolean;
  /** The endpoints that are unfolded, by id. */
  open: Set<string>;
  typed: Map<string, Typed>;
  problems: Map<string, string>;
  busy: Set<string>;
  results: Map<string, Result>;
}

interface Handlers {
  retry: () => void;
  search: (value: string) => void;
  group: (value: string) => void;
  clear: () => void;
  mode: (mode: Mode) => void;
  secret: (value: string) => void;
  toggle: (op: Op) => void;
  typeParam: (op: Op, name: string, value: string) => void;
  typeBody: (op: Op, value: string) => void;
  tryIt: (op: Op) => void;
  copy: (op: Op) => Promise<void>;
  copyHeader: () => Promise<void>;
}

const refName = (ref: string) => String(ref).split('/').pop() || '';

function typeText(schema: Schema | undefined, schemas: Record<string, Schema>, depth = 0, seen: string[] = []): string {
  if (!schema || typeof schema !== 'object') return 'any';
  if (schema.$ref) {
    const name = refName(schema.$ref);
    const target = schemas[name];
    if (!target) return name || 'any';
    // A shape that holds itself is named the second time instead of being opened for ever.
    if (seen.includes(name) || depth >= MAX_DEPTH) return `${name}, not opened again`;
    return typeText(target, schemas, depth, [...seen, name]);
  }
  if (schema.type === 'array') return `list of ${typeText(schema.items, schemas, depth, seen)}`;
  const props = schema.properties || {};
  const names = Object.keys(props);
  if (names.length) {
    if (depth >= MAX_DEPTH) return 'object';
    const pad = '  '.repeat(depth + 1);
    return `{\n${names.map(n => `${pad}${n}: ${typeText(props[n], schemas, depth + 1, seen)}`).join('\n')}\n${'  '.repeat(depth)}}`;
  }
  if (schema.additionalProperties && typeof schema.additionalProperties === 'object') return `map of string to ${typeText(schema.additionalProperties, schemas, depth, seen)}`;
  if (!schema.type) return 'any';
  return schema.format ? `${schema.type} (${schema.format})` : schema.type;
}

function example(schema: Schema | undefined, schemas: Record<string, Schema>, depth = 0, seen: string[] = []): unknown {
  if (!schema || typeof schema !== 'object') return null;
  if (schema.$ref) {
    const name = refName(schema.$ref);
    const target = schemas[name];
    if (!target || seen.includes(name) || depth >= MAX_DEPTH) return null;
    return example(target, schemas, depth, [...seen, name]);
  }
  if (schema.type === 'array') return [];
  if (schema.type === 'integer' || schema.type === 'number') return 0;
  if (schema.type === 'boolean') return false;
  if (schema.type === 'string') return '';
  const props = schema.properties || {};
  const names = Object.keys(props);
  if (!names.length) return schema.type === 'object' ? {} : null;
  if (depth >= MAX_DEPTH) return {};
  return Object.fromEntries(names.map(n => [n, example(props[n], schemas, depth + 1, seen)]));
}

const jsonSchema = (carrier: Carrier | undefined) => (carrier && carrier.content && carrier.content['application/json'] && carrier.content['application/json'].schema) || undefined;

function readSpec(doc: SpecDoc) {
  const schemas = (doc.components && doc.components.schemas) || {};
  const schemes = (doc.components && doc.components.securitySchemes) || {};
  const ops: Op[] = [];
  for (const [path, item] of Object.entries(doc.paths || {})) {
    for (const verb of METHODS) {
      const raw = item && item[verb];
      if (!raw) continue;
      const method = verb.toUpperCase();
      const params: Param[] = (raw.parameters || []).filter(p => p && p.name).map(p => ({
        name: p.name, where: p.in || 'query', required: p.required === true || p.in === 'path', description: p.description || '', type: typeText(p.schema, schemas),
      }));
      // A placeholder the description left out is still needed to build the address.
      for (const [, name = ''] of path.matchAll(/\{([^}.]+)(?:\.\.\.)?\}/g)) {
        if (!params.some(p => p.where === 'path' && p.name === name)) params.push({ name, where: 'path', required: true, description: '', type: 'string' });
      }
      const body = jsonSchema(raw.requestBody);
      const role = raw['x-role'] || '';
      const id = (raw.operationId || `${verb}-${path}`).replace(/[^A-Za-z0-9_-]+/g, '-');
      ops.push({
        id,
        method,
        path,
        group: (raw.tags && raw.tags[0]) || 'Other',
        summary: raw.summary || '',
        description: raw.description || '',
        role,
        undocumented: raw['x-undocumented'] === true,
        stream: method === 'GET' && /\/stream$/.test(path),
        params,
        bodyType: body ? typeText(body, schemas) : '',
        bodyExample: body ? JSON.stringify(example(body, schemas), null, 2) : '',
        answers: Object.entries(raw.responses || {}).map(([code, answer]) => ({
          code, description: (answer && answer.description) || '', type: jsonSchema(answer) ? typeText(jsonSchema(answer), schemas) : '',
        })),
        words: [method, raw.operationId, role, own(ROLES, role)?.[0] ?? '', raw['x-key'], ...(raw.tags || [])].filter(Boolean).join(' '),
      });
    }
  }
  ops.sort((a, b) => a.path.localeCompare(b.path) || METHODS.indexOf(a.method.toLowerCase()) - METHODS.indexOf(b.method.toLowerCase()));
  const described = new Map((doc.tags || []).map(t => [t.name, t.description || '']));
  const names = [...described.keys()];
  for (const op of ops) if (!names.includes(op.group)) names.push(op.group);
  const cookie = schemes.sessionCookie && schemes.sessionCookie.name;
  return {
    ops,
    groups: names.map(name => ({ name, description: described.get(name) || '', ops: ops.filter(op => op.group === name) })).filter(g => g.ops.length),
    // The name goes into a shell command between double quotes, so only a plain one is used.
    cookie: cookie && /^[A-Za-z0-9_.-]+$/.test(cookie) ? cookie : '',
    about: (doc.info && doc.info.description) || '',
    version: (doc.info && doc.info.version) || '',
    openapi: doc.openapi || '',
  };
}

const blank = (op: Op): Typed => ({ params: {}, body: op.bodyExample });

function requestOf(op: Op, typed: Typed): Request {
  const missing: string[] = [];
  const query = new URLSearchParams();
  let path = op.path;
  for (const p of op.params) {
    const value = (typed.params[p.name] || '').trim();
    if (p.where === 'path') {
      if (!value) { missing.push(p.name); continue }
      path = path.replace(`{${p.name}...}`, value.split('/').map(encodeURIComponent).join('/')).replace(`{${p.name}}`, encodeURIComponent(value));
    } else if (p.where === 'query') {
      if (value) query.set(p.name, value);
      else if (p.required) missing.push(p.name);
    }
  }
  const asked = query.toString();
  return { url: asked ? `${path}?${asked}` : path, body: op.bodyType ? typed.body.trim() : '', missing };
}

const cleanKey = (raw: string) => raw.trim().replace(/^authorization:\s*/i, '').replace(/^bearer\s+/i, '').trim();

function cookiePairs(raw: string, name: string) {
  const pasted = raw.replace(/^\s*cookie:\s*/i, '').trim();
  if (!pasted) return '';
  // A sign-in proxy may split its cookie into numbered ones, which are pasted as name=value; name=value.
  const named = pasted.split(';').some(pair => {
    const at = pair.indexOf('=');
    if (at < 0) return false;
    const key = pair.slice(0, at).trimStart();
    return key === name || (key.startsWith(`${name}_`) && /^\d+$/.test(key.slice(name.length + 1)));
  });
  return named ? pasted : `${name}=${pasted}`;
}

const VARS: Readonly<Record<Mode, string>> = { key: KEY_VAR, cookie: COOKIE_VAR, header: HEADER_VAR };

const handsOutHeader = () => state.settings.gateway && !inDesktop();

function secretOf(s: State) {
  if (s.mode === 'header') return '';
  return s.mode === 'cookie' ? cookiePairs(s.secrets.cookie, s.spec ? s.spec.cookie : '') : cleanKey(s.secrets.key);
}

const varOf = (s: State) => VARS[s.mode];

/** On the page the header names the shell variable; only a copied command carries what was pasted. */
function authArg(s: State, withSecret: boolean) {
  if (s.mode === 'header') return `-H "$${HEADER_VAR}"`;
  const secret = withSecret ? secretOf(s) : '';
  if (s.mode === 'cookie' && s.spec) return secret ? `-b ${shellQuote(secret)}` : `-b "${s.spec.cookie}=$${COOKIE_VAR}"`;
  return secret ? `-H ${shellQuote(`Authorization: Bearer ${secret}`)}` : `-H "Authorization: Bearer $${KEY_VAR}"`;
}

function compact(body: string) {
  try {
    const parsed: unknown = JSON.parse(body);
    return JSON.stringify(parsed);
  } catch {
    return body;
  }
}

function curlText(s: State, op: Op, request: Request, withSecret: boolean) {
  const lines = [`curl -sS${op.stream ? 'N' : ''}${op.method === 'GET' ? '' : ` -X ${op.method}`} ${shellQuote(location.origin + request.url)}`, authArg(s, withSecret)];
  if (request.body) lines.push("-H 'Content-Type: application/json'", `--data ${shellQuote(compact(request.body))}`);
  return lines.join(' \\\n  ');
}

function shownText(r: Result) {
  let text = r.text;
  if (/json/i.test(r.type) || /^\s*[[{]/.test(text)) {
    try {
      const parsed: unknown = JSON.parse(text);
      text = JSON.stringify(parsed, null, 2);
    } catch { /* shown as it came */ }
  }
  return { text: text.slice(0, SHOW_MAX), cut: text.length > SHOW_MAX, all: text.length };
}

const findOp = finder<Op>([{ text: op => [op.path, op.summary] }, { text: op => op.words, weight: 0.6 }]);

function shownOps(s: State) {
  if (!s.spec) return [];
  return findOp(s.spec.ops.filter(op => !s.group || op.group === s.group), s.query);
}

const paragraphs = (text: string) => String(text || '').split(/\n{2,}/).filter(p => p.trim()).map(p => html`<p>${p}</p>`);
const WHERE = { path: 'Path', query: 'Query' };

function paramsTable(op: Op) {
  return table({
    label: `Parameters of ${op.method} ${op.path}`,
    key: p => `${p.where} ${p.name}`,
    rows: op.params,
    columns: [
      { name: 'Parameter', width: '34%', head: true, cell: p => html`<span class="code">${p.name}</span>${p.required ? nothing : html`<div class="small dim">Optional</div>`}` },
      { name: 'Where', width: '17%', cell: p => own(WHERE, p.where) || p.where },
      { name: 'What it is', cell: p => html`${p.description || nothing}<div class="small dim">${p.type}</div>` },
    ],
  });
}

function answersView(op: Op) {
  if (!op.answers.length) return nothing;
  return html`<h4>Answer</h4>${op.answers.map(a => (a.code === 'default'
    ? html`<p class="small answer-note">Any other status: ${a.description}</p>`
    : html`<p class="small answer-note">Status ${a.code}${a.description ? `: ${a.description}` : ''}</p>${a.type ? html`<pre class="output mono" tabindex="0" aria-label="Shape of the answer">${a.type}</pre>` : nothing}`))}`;
}

function resultView(r: Result) {
  const fine = r.status >= 200 && r.status < 400;
  const word = r.status ? `${r.status} ${r.statusText}`.trim() : r.statusText;
  const shown = shownText(r);
  return html`<div class="result">
    <p class="result-line" role="status">${status(fine ? 'done' : 'failed', word)}<span class="small dim">${r.method} ${r.url} answered in ${fmtInt(r.ms)} ms${r.text ? ` with ${fmtBytes(new Blob([r.text]).size)}` : ''}.</span></p>
    ${r.text
      ? html`<pre class="output mono" tabindex="0" aria-label="The answer">${shown.text}</pre>${shown.cut ? html`<p class="small dim">Showing the first ${fmtInt(SHOW_MAX)} of ${fmtInt(shown.all)} characters.</p>` : nothing}`
      : html`<p class="small dim">The answer has no body.</p>`}
  </div>`;
}

function senderText(s: State, op: Op) {
  const who = s.mode === 'key' && cleanKey(s.secrets.key) ? 'Sent as the pasted API key' : 'Sent with your browser session';
  return op.method === 'GET' ? `${who}.` : `${who}, and it changes real data.`;
}

function tryView(s: State, on: Handlers, confirm: Confirmer, op: Op, typed: Typed) {
  if (op.stream) return html`<h4>Try it</h4><p class="small">This endpoint answers with a stream that stays open, so it cannot be tried here. Run the command below instead.</p>`;
  const result = s.results.get(op.id);
  const fields = op.params.filter(p => p.where === 'path' || p.where === 'query');
  return html`<h4>Try it</h4>
    ${fields.map(p => textField({
      name: `${op.id}-${p.name}`, label: p.name, hint: p.required ? '' : 'Optional', value: typed.params[p.name] || '', code: true, required: p.required,
      onInput: value => on.typeParam(op, p.name, value),
    }))}
    ${op.bodyType ? textArea({
      name: `${op.id}--body`, label: 'Request body, as JSON', value: typed.body, code: true, rows: Math.min(16, Math.max(4, typed.body.split('\n').length)),
      onInput: value => on.typeBody(op, value),
    }) : nothing}
    ${fieldError(s.problems.get(op.id), `${op.id}-problem`)}
    ${confirm.isOpen(op.id) ? confirm.view(op.id) : html`<div class="actions">
      <button type="button" class="button" aria-busy=${s.busy.has(op.id) ? 'true' : nothing} @click=${() => on.tryIt(op)}>Send ${op.method}</button>
      <span class="small dim">${senderText(s, op)}</span>
    </div>`}
    ${result ? resultView(result) : nothing}`;
}

function sampleView(s: State, on: Handlers, op: Op, request: Request, title: string) {
  return html`<div class="sample">
    <div class="sample-head"><h4>${title}</h4><button type="button" class="button small" @click=${() => on.copy(op)}>${icon('copy', { size: 16 })}Copy the command</button></div>
    <pre class="output mono" tabindex="0" aria-label="The command">${curlText(s, op, request, false)}</pre>
  </div>`;
}

function detailView(s: State, on: Handlers, confirm: Confirmer, op: Op) {
  const typed = s.typed.get(op.id) || blank(op);
  const role = own(ROLES, op.role);
  return html`<div class="endpoint-body" id="op-${op.id}">
    ${paragraphs(op.description)}
    ${op.role ? html`<p>Needs the role ${role ? role[0] : op.role}.</p>` : nothing}
    ${op.undocumented ? html`<p>The server answers this route, but the API description has no entry for it, so only its address is known.</p>` : nothing}
    <div class="columns">
      <div>
        ${op.params.length ? html`<h4>Parameters</h4>${paramsTable(op)}` : nothing}
        ${op.bodyType ? html`<h4>Request body</h4><pre class="output mono" tabindex="0" aria-label="Shape of the request body">${op.bodyType}</pre>` : nothing}
        ${answersView(op)}
      </div>
      <div class="try">
        ${tryView(s, on, confirm, op, typed)}
        ${sampleView(s, on, op, requestOf(op, typed), 'As a command')}
      </div>
    </div>
  </div>`;
}

function endpointView(s: State, on: Handlers, confirm: Confirmer, op: Op) {
  const open = s.open.has(op.id);
  const role = own(ROLES, op.role);
  return html`<li class="endpoint">
    ${fold({
      open, cls: 'endpoint-toggle', controls: open ? `op-${op.id}` : '', onToggle: () => on.toggle(op),
      text: html`<span class="endpoint-line">
        <span class="endpoint-call mono"><b>${op.method}</b> ${op.path}</span>
        <span class="endpoint-summary">${op.summary}</span>
        ${op.role || op.undocumented ? html`<span class="tags">${op.role ? tag(role ? role[0] : op.role) : nothing}${op.undocumented ? tag('Not described') : nothing}</span>` : nothing}
      </span>`,
    })}
    ${open ? detailView(s, on, confirm, op) : nothing}
  </li>`;
}

function signInText(s: State, spec: Spec) {
  if (s.mode === 'header') {
    return html`<p>The OAuth header is what this browser is signed in with. A script that sends it acts as you, with your roles, until your sign-in expires. Copy it with the button at the top of this page, and keep it out of shared files and chats.</p>`;
  }
  if (s.mode === 'cookie') {
    return html`<ol>
      <li>Open your browser’s developer tools on this page.</li>
      <li>Under Application (Chrome, Edge) or Storage (Firefox), open Cookies and this site.</li>
      <li>Copy the value of <span class="code">${spec.cookie}</span>. When the proxy split it into numbered cookies, copy them all as <span class="code">name=value; name=value</span>.</li>
    </ol>`;
  }
  return html`<p>An API key is the way in for a script. It acts as itself, with only the permissions it was given, and what it changes is recorded in the audit log under its name. ${hasRole('access_admin')
    ? html`Create one under <a href="/ui/access?tab=keys">Access, API keys</a>.`
    : 'Ask an access admin for one.'} Each endpoint below says what a key needs to call it.</p>`;
}

function secretField(s: State, on: Handlers) {
  if (s.mode === 'header') return nothing;
  const cookie = s.mode === 'cookie';
  return textField({
    name: 'credential',
    type: 'password',
    label: cookie ? 'Session cookie' : 'API key',
    value: s.secrets[s.mode],
    hint: cookie
      ? 'Optional. A copied command then carries it, and Try it keeps using the session of this browser. It is never shown or stored, and it is forgotten when you leave this page. Anyone holding the cookie acts as you until your sign-in expires, so keep it out of shared files and chats.'
      : 'Optional. Try it then sends as this key, and a copied command carries it. It is never shown or stored, and it is forgotten when you leave this page.',
    onInput: value => on.secret(value),
  });
}

// A terminal on macOS takes a typed line of about 1,000 characters, and a sign-in is longer than that.
const setVarText = (s: State) => (s.mode === 'key'
  ? html`Set it with <span class="code">read -rs ${varOf(s)}</span>, which asks for it without showing it and keeps it out of the shell history.`
  : html`Copy it, then set it with <span class="code">${varOf(s)}="$(pbpaste)"</span>, which keeps it out of the shell history. On Linux, use <span class="code">wl-paste</span> or <span class="code">xclip -o -selection clipboard</span> in place of <span class="code">pbpaste</span>.`);

function scriptView(s: State, on: Handlers, spec: Spec) {
  const signIn: Mode = handsOutHeader() ? 'header' : 'cookie';
  const first = spec.ops.find(op => op.path === '/api/me' && op.method === 'GET') || spec.ops.find(op => op.method === 'GET' && !op.params.length);
  return html`<section class="script">
    ${sectionHead('Call it from a script')}
    <div class="split-columns">
      <div>
        ${spec.cookie ? html`<fieldset class="form-row choices">
          <legend class="field-label">The script signs in with</legend>
          <label class="check"><input type="radio" name="signs-in" value="key" .checked=${s.mode === 'key'} @change=${() => on.mode('key')}><span>An API key</span></label>
          <label class="check"><input type="radio" name="signs-in" value=${signIn} .checked=${s.mode === signIn} @change=${() => on.mode(signIn)}><span>${signIn === 'header' ? 'Your OAuth header' : 'Your session cookie'}</span></label>
        </fieldset>` : nothing}
        ${signInText(s, spec)}
        ${secretField(s, on)}
      </div>
      <div class="wide">
        ${first ? sampleView(s, on, first, requestOf(first, blank(first)), 'A first call') : nothing}
        <p class="small">The commands on this page read the ${s.mode} from <span class="code">$${varOf(s)}</span>. ${setVarText(s)}</p>
      </div>
    </div>
  </section>`;
}

function referenceView(s: State, on: Handlers, confirm: Confirmer, spec: Spec) {
  const shown = shownOps(s);
  const filtered = shown.length !== spec.ops.length;
  const groups = spec.groups.map(g => ({ ...g, ops: g.ops.filter(op => shown.includes(op)) })).filter(g => g.ops.length);
  return html`<section class="reference">
    ${sectionHead('Endpoints', `${plural(spec.ops.length, 'endpoint')}${spec.version ? ` in version ${spec.version}` : ''}${spec.openapi ? `, described as OpenAPI ${spec.openapi}` : ''}`)}
    <div class="filters">
      ${search({ label: 'Search endpoints', value: s.query, onInput: on.search })}
      ${select({ label: 'Group', value: s.group, options: [['', 'All groups'], ...spec.groups.map(g => [g.name, `${g.name} (${g.ops.length})`])], onChange: on.group })}
      ${filtered ? html`<span class="count small dim" role="status">${fmtInt(shown.length)} of ${plural(spec.ops.length, 'endpoint')}</span>` : nothing}
    </div>
    ${groups.length ? groups.map(g => html`<div class="group">
      ${sectionHead(g.name, plural(g.ops.length, 'endpoint'), { sub: true })}
      ${g.description ? html`<p class="small dim group-note">${g.description}</p>` : nothing}
      <ul class="endpoints">${repeat(g.ops, op => op.id, op => endpointView(s, on, confirm, op))}</ul>
    </div>`) : noMatch({
      title: 'No endpoint matches',
      note: 'The search looks at the method, the address, the summary, the group and the role an endpoint needs.',
      clear: on.clear,
    })}
  </section>`;
}

function pageView(s: State, on: Handlers, confirm: Confirmer) {
  const spec = s.spec;
  const head = pageHead({
    title: 'API reference',
    note: (spec && spec.about) || 'Everything the console shows and does goes through this API, with the access of whoever calls it.',
    actions: html`${handsOutHeader() ? html`<button type="button" class="button" aria-busy=${s.copying ? 'true' : nothing} @click=${on.copyHeader}>${icon('copy', { size: 16 })}Copy the OAuth header</button>` : nothing}
      <a class="button" href="/api/openapi.json" download="openapi.json">Download the OpenAPI file</a>`,
  });
  if (!spec) {
    return html`<main class="page">${head}${s.error ? couldNotLoad({
      title: 'The API description could not be loaded',
      note: `${errorSentence(s.error)} The rest of the console works as before.`,
      retry: on.retry,
    }) : loading('the API description', 6)}</main>`;
  }
  if (!spec.ops.length) return html`<main class="page">${head}${none('The API description lists no endpoints.')}</main>`;
  return html`<main class="page">${head}${scriptView(s, on, spec)}${referenceView(s, on, confirm, spec)}</main>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      spec: null, error: null, query: '', group: '', mode: 'key', secrets: { key: '', cookie: '', header: '' }, copying: false,
      open: new Set(), typed: new Map(), problems: new Map(), busy: new Set(), results: new Map(),
    };
    const confirm = confirmer(() => draw());
    const draw = () => ctx.render(pageView(s, on, confirm));
    const load = (revalidate = false) => api.swr('/api/openapi.json', r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) s.spec = readSpec(api.fromServer<SpecDoc>(r.data || {}));
      draw();
    }, { revalidate });

    const typedOf = (op: Op) => {
      let typed = s.typed.get(op.id);
      if (!typed) { typed = blank(op); s.typed.set(op.id, typed) }
      return typed;
    };

    async function send(op: Op, request: Request, key: string) {
      s.busy.add(op.id);
      draw();
      let timer = 0;
      const late: Promise<Awaited<ReturnType<typeof api.call>>> = new Promise(resolve => {
        timer = window.setTimeout(() => resolve({ status: 0, statusText: 'No complete answer arrived within a minute.', type: '', text: '', ms: WAIT_MS }), WAIT_MS);
      });
      const answer = await Promise.race([api.call(op.method, request.url, request.body || undefined, key ? { Authorization: `Bearer ${key}` } : undefined), late]);
      window.clearTimeout(timer);
      if (!ctx.alive()) return;
      s.busy.delete(op.id);
      s.results.set(op.id, { ...answer, method: op.method, url: request.url });
      draw();
    }

    const on: Handlers = {
      retry: () => { s.error = null; draw(); load(true) },
      search: value => { s.query = value; draw() },
      group: value => { s.group = value; draw() },
      clear: () => { s.query = ''; s.group = ''; draw() },
      mode: mode => { s.mode = mode; draw() },
      secret: value => { s.secrets[s.mode] = value; draw() },
      toggle(op) {
        if (s.open.has(op.id)) s.open.delete(op.id);
        else { s.open.add(op.id); typedOf(op) }
        draw();
      },
      typeParam(op, name, value) { typedOf(op).params[name] = value; s.problems.delete(op.id); draw() },
      typeBody(op, value) { typedOf(op).body = value; s.problems.delete(op.id); draw() },
      tryIt(op) {
        if (s.busy.has(op.id)) return;
        const request = requestOf(op, typedOf(op));
        let problem = request.missing.length ? `Fill in ${request.missing.join(', ')} first.` : '';
        if (!problem && request.body) {
          try { JSON.parse(request.body) } catch (e) { problem = `The body is not valid JSON: ${e instanceof Error ? e.message : e}` }
        }
        if (problem) { s.problems.set(op.id, problem); draw(); return }
        s.problems.delete(op.id);
        const key = s.mode === 'key' ? cleanKey(s.secrets.key) : '';
        if (op.method === 'GET') { send(op, request, key); return }
        confirm.ask(op.id, {
          title: `Send a real ${op.method}?`,
          note: `${op.method} ${request.url} runs with ${key ? 'the access of the pasted API key' : 'your own access, exactly as if you did it in the console'}.`,
          yes: `Send ${op.method}`,
          no: 'Do not send',
          danger: op.method === 'DELETE',
          run: () => send(op, request, key),
        });
      },
      async copy(op) {
        const pasted = !!secretOf(s);
        try {
          await copyText(curlText(s, op, requestOf(op, s.typed.get(op.id) || blank(op)), true));
          toast(pasted ? `The command was copied with the pasted ${s.mode === 'cookie' ? 'cookie' : 'key'} in it.` : `The command was copied. It reads $${varOf(s)} from your shell.`);
        } catch {
          toast('The command could not be copied. Select its text and copy it yourself.', { alert: true });
        }
      },
      async copyHeader() {
        if (s.copying) return;
        s.copying = true;
        draw();
        try {
          await copyWithSignIn(headerLine);
          toast('Your OAuth header was copied. Whoever holds it acts as you until your sign-in expires.');
        } catch (err) {
          toast(errorSentence(err), { alert: true });
        } finally {
          s.copying = false;
          if (ctx.alive()) draw();
        }
      },
    };

    draw();
    return load();
  },
};
