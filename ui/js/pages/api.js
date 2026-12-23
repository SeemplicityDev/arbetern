import * as api from '../api.js';
import { byId, $$, escapeHtml, emptyHtml, errorHtml, plural, fmtBytes, pillsHtml } from '../dom.js';
import { hasRole } from '../state.js';
import { uiConfirm } from '../lib/dialog.js';

const SPEC_URL = '/api/openapi.json';
const METHODS = ['get', 'post', 'put', 'patch', 'delete'];
const SHOW_MAX = 200000;
const MAX_DEPTH = 6;

const MODES = [['key', 'API key'], ['cookie', 'Session cookie']];

// A pasted key or cookie stays in this module: it is never stored and is gone on reload.
const view = { ops: new Map(), cookieName: '_oauth2_proxy', mode: 'key', key: '', cookie: '', query: '', meta: '' };

const pastedKey = () => (view.mode === 'key' ? view.key.replace(/^(authorization:\s*)?bearer\s+/i, '').trim() : '');

const refName = ref => ref.slice(ref.lastIndexOf('/') + 1);

function deref(schema, schemas, seen) {
  if (!schema || !schema.$ref) return [schema, seen];
  const name = refName(schema.$ref);
  if (seen.has(name)) return [null, seen];
  return [schemas[name], new Set([...seen, name])];
}

function typeText(schema, schemas, depth = 0, seen = new Set()) {
  const name = schema && schema.$ref ? refName(schema.$ref) : '';
  const [s, inner] = deref(schema, schemas, seen);
  if (!s) return name || 'any';
  if (depth >= MAX_DEPTH) return name || s.type || 'any';
  const pad = '  '.repeat(depth + 1);
  switch (s.type) {
    case 'array': return `[${typeText(s.items, schemas, depth, inner)}]`;
    case 'object': {
      const props = Object.entries(s.properties || {});
      if (!props.length) return s.additionalProperties ? `{ [key]: ${typeText(s.additionalProperties, schemas, depth, inner)} }` : 'object';
      return `{${name ? '  // ' + name : ''}\n${props.map(([k, v]) => `${pad}${k}: ${typeText(v, schemas, depth + 1, inner)}`).join('\n')}\n${'  '.repeat(depth)}}`;
    }
    case undefined: return 'any';
    default: return s.format ? `${s.type} (${s.format})` : s.type;
  }
}

function example(schema, schemas, depth = 0, seen = new Set()) {
  const [s, inner] = deref(schema, schemas, seen);
  if (!s || depth >= MAX_DEPTH) return null;
  switch (s.type) {
    case 'array': return [];
    case 'object': return Object.fromEntries(Object.entries(s.properties || {}).map(([k, v]) => [k, example(v, schemas, depth + 1, inner)]));
    case 'boolean': return false;
    case 'integer': case 'number': return 0;
    case 'string': return '';
    default: return null;
  }
}

const jsonSchema = part => part && part.content && part.content['application/json'] && part.content['application/json'].schema;

function success(op) {
  const code = Object.keys(op.responses || {}).find(c => /^2\d\d$/.test(c));
  return code ? [code, op.responses[code]] : ['', null];
}

function groupsOf(doc) {
  const byTag = new Map((doc.tags || []).map(t => [t.name, { doc: t.description || '', ops: [] }]));
  view.ops.clear();
  for (const [path, item] of Object.entries(doc.paths || {})) {
    for (const method of METHODS) {
      const op = item[method];
      if (!op) continue;
      const key = method + ' ' + path;
      const tag = (op.tags || ['Other'])[0];
      if (!byTag.has(tag)) byTag.set(tag, { doc: '', ops: [] });
      const o = { key, method, path, op };
      byTag.get(tag).ops.push(o);
      view.ops.set(key, o);
    }
  }
  for (const g of byTag.values()) g.ops.sort((a, b) => a.path.localeCompare(b.path) || METHODS.indexOf(a.method) - METHODS.indexOf(b.method));
  return [...byTag].filter(([, g]) => g.ops.length);
}

function opHtml(o) {
  const role = o.op['x-role'];
  const hay = [o.key, o.op.summary, role, o.op['x-key'], ...(o.op.tags || [])].join(' ').toLowerCase();
  return `<details class="api-op" data-key="${escapeHtml(o.key)}" data-hay="${escapeHtml(hay)}">
      <summary data-action="api-open">
        <span class="api-method m-${o.method}">${o.method.toUpperCase()}</span>
        <code class="api-path">${escapeHtml(o.path)}</code>
        <span class="api-summary">${escapeHtml(o.op.summary || '')}</span>
        ${role ? `<span class="tag" title="The console role it takes">${escapeHtml(role)}</span>` : ''}
        ${o.op['x-undocumented'] ? '<span class="tag warn">undocumented</span>' : ''}
      </summary>
      <div class="api-body"></div>
    </details>`;
}

function paramsHtml(params) {
  if (!params.length) return '';
  return `<h4>Parameters</h4><div class="scroll-x"><table class="data-table api-params"><thead><tr><th>Name</th><th>In</th><th>Type</th><th>Meaning</th></tr></thead><tbody>${params.map(p => `<tr>
      <td><code>${escapeHtml(p.name)}</code>${p.required ? ' <span class="api-required">required</span>' : ''}</td>
      <td>${escapeHtml(p.in)}</td>
      <td><code>${escapeHtml((p.schema && p.schema.type) || 'string')}</code></td>
      <td>${escapeHtml(p.description || '')}</td>
    </tr>`).join('')}</tbody></table></div>`;
}

function bodyHtml(o, schemas) {
  const op = o.op;
  const params = op.parameters || [];
  const body = jsonSchema(op.requestBody);
  const [code, ok] = success(op);
  const answer = jsonSchema(ok);
  const field = p => `<label class="api-field"><span>${escapeHtml(p.name)}${p.required ? ' *' : ''} <small>${escapeHtml(p.in)}</small></span>
      <input class="form-input" name="${escapeHtml(p.in + ':' + p.name)}" autocomplete="off" spellcheck="false" data-input="api-curl"></label>`;
  return `${op.description ? `<p class="api-desc">${escapeHtml(op.description)}</p>` : ''}
    ${paramsHtml(params)}
    ${body ? `<h4>Request body</h4><pre class="content api-schema">${escapeHtml(typeText(body, schemas))}</pre>` : ''}
    <h4>Answer <small>${escapeHtml(code)}</small></h4>
    ${answer ? `<pre class="content api-schema">${escapeHtml(typeText(answer, schemas))}</pre>` : `<div class="muted small">${escapeHtml((ok && ok.description) || 'No body.')}</div>`}
    <h4>Try it</h4>
    <form class="api-try" data-action="api-send" novalidate>
      ${params.length ? `<div class="api-fields">${params.map(field).join('')}</div>` : ''}
      ${body ? `<label class="api-field wide"><span>Body <small>JSON</small></span><textarea class="form-textarea api-json" name="body" spellcheck="false" data-input="api-curl">${escapeHtml(JSON.stringify(example(body, schemas), null, 2))}</textarea></label>` : ''}
      <div class="api-try-foot">
        <button class="btn-mini primary" type="submit">Send ${o.method.toUpperCase()}</button>
        <span class="muted small" data-role="sender"></span>
      </div>
    </form>
    <div class="api-curl">
      <div class="api-curl-head"><span>curl</span><button type="button" class="btn-mini" data-action="api-copy">Copy</button></div>
      <pre class="content" data-role="curl"></pre>
    </div>
    <div data-role="result"></div>`;
}

function requestOf(details) {
  const o = view.ops.get(details.dataset.key);
  const form = details.querySelector('form.api-try');
  let path = o.path;
  const query = new URLSearchParams();
  const missing = [];
  for (const p of o.op.parameters || []) {
    const input = form.elements.namedItem(p.in + ':' + p.name);
    const v = input ? input.value.trim() : '';
    if (!v) {
      if (p.required) missing.push(p.name);
      continue;
    }
    if (p.in === 'path') path = path.replace('{' + p.name + '}', encodeURIComponent(v));
    else if (p.in === 'query') query.append(p.name, v);
  }
  const qs = query.toString();
  const bodyInput = form.elements.namedItem('body');
  return { method: o.method.toUpperCase(), url: path + (qs ? '?' + qs : ''), body: bodyInput ? bodyInput.value.trim() : '', missing };
}

const shellQuote = s => `'${String(s).replace(/'/g, `'\\''`)}'`;

function cookieArg() {
  const pasted = view.cookie.replace(/^cookie:\s*/i, '').trim();
  if (!pasted) return `-b "${view.cookieName}=$ARBETERN_COOKIE"`;
  const named = new RegExp(`(^|;\\s*)${view.cookieName}(_\\d+)?=`).test(pasted);
  return '-b ' + shellQuote(named ? pasted : `${view.cookieName}=${pasted}`);
}

function authArg() {
  if (view.mode !== 'key') return cookieArg();
  const key = pastedKey();
  return key ? '-H ' + shellQuote('Authorization: Bearer ' + key) : '-H "Authorization: Bearer $ARBETERN_API_KEY"';
}

function curlText(req) {
  const lines = [`curl -sS${req.method === 'GET' ? '' : ' -X ' + req.method} ${shellQuote(location.origin + req.url)}`, '  ' + authArg()];
  if (req.body) lines.push("  -H 'Content-Type: application/json'", '  --data ' + shellQuote(req.body));
  return lines.join(' \\\n');
}

function paintCurl(details) {
  const pre = details.querySelector('[data-role="curl"]');
  if (!pre) return;
  const req = requestOf(details);
  pre.textContent = curlText(req);
  const sender = pastedKey() ? 'Sent as the pasted API key' : 'Sent with your browser session';
  details.querySelector('[data-role="sender"]').textContent = req.method === 'GET' ? sender + '.' : sender + ', and it changes real data.';
}

function authHtml() {
  const asKey = view.mode === 'key';
  const where = hasRole('access_admin') ? 'Create one under <a href="/ui/access?tab=keys">Admin, API keys</a>.' : 'Ask an access admin for one.';
  const how = asKey
    ? `<p class="api-how">An API key is the way in for a script. It acts as itself, with only the permissions it was given, and what it changes is recorded in the audit log under its name. ${where} Each endpoint below says what a key needs to call it.</p>`
    : `<ol class="api-steps">
        <li>Open your browser's developer tools on this page.</li>
        <li>Under <b>Application</b> (Chrome, Edge) or <b>Storage</b> (Firefox), open <b>Cookies</b> and this site.</li>
        <li>Copy the value of <code>${escapeHtml(view.cookieName)}</code>. When the proxy split it into numbered cookies, copy them all as <code>name=value; name=value</code>.</li>
      </ol>`;
  const note = asKey
    ? 'This page writes it into the curl lines below and sends Try it with it, keeps it in this tab, and forgets it on reload. Without it the lines read <code>$ARBETERN_API_KEY</code> and Try it uses your browser session.'
    : 'This page only writes it into the curl lines, keeps it in this tab, and forgets it on reload; without it they read <code>$ARBETERN_COOKIE</code>. Anyone holding the cookie acts as you until your sign-in expires, so keep it out of shared files and chats.';
  return `<h2>From a script <small>${escapeHtml(view.meta)}</small><span class="h2-actions"><span class="pills">${pillsHtml(MODES, view.mode, 'api-mode')}</span></span></h2>
    ${how}
    <label class="api-field wide"><span>${asKey ? 'API key' : 'Session cookie'}</span>
      <input class="form-input" type="password" value="${escapeHtml(asKey ? view.key : view.cookie)}" placeholder="Paste it to fill it into every curl line below" autocomplete="off" spellcheck="false" data-input="api-credential"></label>
    <p class="panel-note api-cookie-note">${note}</p>`;
}

function paintAuth() {
  byId('api-auth').innerHTML = authHtml();
  $$('.api-op .api-body[data-filled]').forEach(body => paintCurl(body.closest('.api-op')));
}

function resultHtml(res) {
  let text = res.text;
  if (/json/.test(res.type)) {
    try { text = JSON.stringify(JSON.parse(text), null, 2); } catch (e) { /* shown as sent */ }
  }
  const cut = text.length > SHOW_MAX;
  const cls = res.status >= 200 && res.status < 300 ? 'ok' : 'failed';
  return `<div class="api-result-head"><span class="status-pill ${cls}">${escapeHtml(String(res.status || 'no answer'))} ${escapeHtml(res.statusText || '')}</span>
      <span class="muted small">${res.ms} ms · ${fmtBytes(res.text.length)}</span></div>
    ${text ? `<pre class="content api-answer">${escapeHtml(cut ? text.slice(0, SHOW_MAX) : text)}</pre>` : ''}
    ${cut ? `<div class="rows-note">Showing the first ${fmtBytes(SHOW_MAX)}.</div>` : ''}`;
}

function filter() {
  const words = view.query.split(/\s+/).filter(Boolean);
  let shown = 0;
  $$('.api-group').forEach(group => {
    let any = false;
    group.querySelectorAll('.api-op').forEach(d => {
      const hit = words.every(w => d.dataset.hay.includes(w));
      d.hidden = !hit;
      if (hit) { any = true; shown++; }
    });
    group.hidden = !any;
  });
  const note = byId('api-note');
  note.hidden = !words.length;
  note.textContent = words.length ? `${plural(shown, 'endpoint')} match “${view.query}”` : '';
}

function paint(doc) {
  const scheme = ((doc.components || {}).securitySchemes || {}).sessionCookie;
  if (scheme && scheme.name) view.cookieName = scheme.name;
  view.schemas = (doc.components || {}).schemas || {};
  const groups = groupsOf(doc);
  view.meta = `${plural(view.ops.size, 'endpoint')} · OpenAPI ${doc.openapi || ''} · ${(doc.info && doc.info.version) || ''}`;
  paintAuth();
  byId('api-groups').innerHTML = groups.map(([tag, g]) => `<section class="api-group">
      <h2 class="group-title">${escapeHtml(tag)} <small>${plural(g.ops.length, 'endpoint')}</small></h2>
      ${g.doc ? `<p class="page-note">${escapeHtml(g.doc)}</p>` : ''}
      <div class="api-ops">${g.ops.map(opHtml).join('')}</div>
    </section>`).join('') || emptyHtml('The API description lists no endpoints.', true);
  filter();
}

export default {
  render(ctx) {
    view.query = '';
    ctx.root.innerHTML = `<div class="page-head">
        <div>
          <h1 class="page-title">API</h1>
          <p class="page-desc">Every endpoint behind this console, described as OpenAPI. Try one here, or call it from a script with an API key. A call does only what its caller may: you in the console, or the key with the permissions it was given.</p>
        </div>
        <div class="page-actions">
          <input class="search-input" type="search" placeholder="Filter by path, summary or role…" autocomplete="off" aria-label="Filter endpoints" data-input="api-filter">
          <a class="btn-mini" href="${SPEC_URL}" download="openapi.json">Download OpenAPI</a>
        </div>
      </div>
      <section class="panel api-auth" id="api-auth">${authHtml()}</section>
      <p class="search-note" id="api-note" hidden></p>
      <div id="api-groups">${emptyHtml('Loading the API description…', true)}</div>`;
    return api.swr(SPEC_URL, r => {
      if (!ctx.alive()) return;
      if (r.error) { byId('api-groups').innerHTML = errorHtml(r.error, 'The API description could not be loaded.'); return; }
      paint(r.data);
    });
  },

  actions: {
    'api-filter': el => { view.query = el.value.trim().toLowerCase(); filter(); },
    'api-open': el => {
      const details = el.closest('.api-op');
      const body = details.querySelector('.api-body');
      if (body.dataset.filled) return;
      body.dataset.filled = '1';
      body.innerHTML = bodyHtml(view.ops.get(details.dataset.key), view.schemas);
      paintCurl(details);
    },
    'api-curl': el => paintCurl(el.closest('.api-op')),
    'api-mode': el => { view.mode = el.dataset.value === 'cookie' ? 'cookie' : 'key'; paintAuth(); },
    'api-credential': el => {
      view[view.mode] = el.value;
      $$('.api-op .api-body[data-filled]').forEach(body => paintCurl(body.closest('.api-op')));
    },
    async 'api-copy'(el) {
      const text = el.closest('.api-curl').querySelector('[data-role="curl"]').textContent;
      try {
        await navigator.clipboard.writeText(text);
        el.textContent = 'Copied';
      } catch (e) {
        el.textContent = 'Select and copy';
      }
      setTimeout(() => { el.textContent = 'Copy'; }, 1500);
    },
    async 'api-send'(form) {
      const details = form.closest('.api-op');
      const out = details.querySelector('[data-role="result"]');
      const req = requestOf(details);
      if (req.missing.length) { out.innerHTML = `<div class="form-error">Fill in ${escapeHtml(req.missing.join(', '))} first.</div>`; return; }
      if (req.body) {
        try { JSON.parse(req.body); } catch (err) { out.innerHTML = `<div class="form-error">The body is not valid JSON: ${escapeHtml(err.message)}</div>`; return; }
      }
      const key = pastedKey();
      const as = key ? 'with the access of the pasted API key' : 'with your own access, exactly as if you did it in the console';
      if (req.method !== 'GET' && !(await uiConfirm(`${req.method} ${req.url} runs ${as}.`, { title: `Send a real ${req.method}?`, okLabel: 'Send' }))) return;
      const btn = form.querySelector('button[type="submit"]');
      btn.disabled = true;
      out.innerHTML = emptyHtml('Sending…');
      const res = await api.call(req.method, req.url, req.body || undefined, key ? { Authorization: 'Bearer ' + key } : undefined);
      btn.disabled = false;
      if (details.isConnected) out.innerHTML = resultHtml(res);
    },
  },
};
