/** @import { Attrs, Child, Commands, Failure, Reason, View } from '../contract' */

const root = document.getElementById('stage');
if (!root) throw new Error('The connect window has no stage.');
const stage = root;

/**
 * @template {keyof Commands} C
 * @param {C} command
 * @param {Commands[C]['args']} args
 * @returns {Promise<Commands[C]['answer']>}
 */
const invoke = (command, args) => {
  const internals = window.__TAURI_INTERNALS__;
  if (!internals) return Promise.reject(new Error('This window cannot reach the app.'));
  return internals.invoke(command, args);
};

const CHECK = 'M3.5 8.5l3 3 6-7';
/** @type {View} */
const view = { screen: 'address', address: '', note: null, failure: null, checked: null, busy: false, connections: [], version: '' };
let attempts = 0;
let deferred = false;

/** @param {Partial<View>} changes */
const update = changes => { Object.assign(view, changes); };

/**
 * @template {keyof HTMLElementTagNameMap} K
 * @param {K} tag
 * @param {Attrs | null} attrs
 * @param {...(Child | Child[])} children
 * @returns {HTMLElementTagNameMap[K]}
 */
function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs || {})) {
    if (value === false || value == null) continue;
    if (typeof value === 'object') for (const [event, fn] of Object.entries(value)) node.addEventListener(event, fn);
    else if (value === true) node.setAttribute(name, '');
    else if (name === 'class') node.className = value;
    else node.setAttribute(name, value);
  }
  for (const child of children.flat()) {
    if (child == null || child === false) continue;
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
  return node;
}

/** @param {string} path */
function icon(path) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 16 16');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '2');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  svg.setAttribute('aria-hidden', 'true');
  const p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
  p.setAttribute('d', path);
  svg.append(p);
  return svg;
}

/** @param {Reason} r */
const reason = r => el('div', { class: 'reason', role: 'alert' }, el('b', null, r.title), r.detail ? el('span', null, r.detail) : null);
const logo = () => el('img', { class: 'logo-icon', src: 'gen/logo.png', alt: '' });
/**
 * @param {string} label
 * @param {(event: Event) => unknown} fn
 * @param {string} [cls]
 * @param {boolean} [disabled]
 */
const button = (label, fn, cls, disabled) => el('button', { type: 'button', class: cls || '', disabled: !!disabled, on: { click: fn } }, label);

/** @param {string} address */
function shown(address) {
  return address.replace(/^https:\/\//i, '');
}

function addressScreen() {
  const input = el('input', {
    id: 'address', type: 'text', value: shown(view.address), placeholder: 'ai.example.com', spellcheck: 'false',
    autocomplete: 'off', autocapitalize: 'off', autocorrect: 'off', 'aria-label': 'Deployment address', disabled: view.busy,
    on: {
      input: () => {
        view.address = input.value.trim();
        if (view.checked || view.failure) { view.checked = null; view.failure = null; render(); }
      },
    },
  });
  const local = /^http:\/\//i.test(view.address);
  const checked = view.checked;
  const proceed = () => { if (!checked) check(); else if (checked.signed_in) open(checked.host); else signIn(); };
  const actions = !checked
    ? [button(view.busy ? 'Checking…' : 'Continue', check, 'primary', view.busy || !view.address)]
    : checked.signed_in
      ? [button('Open the console', () => open(checked.host), 'primary', view.busy), button('Sign in again', signIn, '', view.busy)]
      : [button('Sign in with your browser', signIn, 'primary', view.busy)];
  const found = checked && (checked.signed_in
    ? `This Mac is already signed in to ${checked.name || 'arbetern'} here`
    : `${checked.name || 'arbetern'} found here, and it accepts the desktop app`);
  return el('form', { class: 'gate', novalidate: true, on: { submit: e => { e.preventDefault(); proceed(); } } },
    logo(),
    el('h1', null, 'Connect to your arbetern'),
    el('p', null, 'Enter the address you open the console at. The app checks it, then your browser opens for the usual sign-in.'),
    view.note ? reason(view.note) : null,
    el('label', { class: 'field' }, local ? null : el('span', null, 'https://'), input),
    found ? el('div', { class: 'line ok' }, icon(CHECK), found) : null,
    view.failure ? reason(view.failure) : null,
    el('div', { class: 'actions' }, actions),
    el('p', { class: 'fine' }, 'The app never sees your password. It receives a token for this Mac, which you can revoke from your profile.'));
}

function waitingScreen() {
  const host = view.checked ? view.checked.host : view.address;
  return el('div', { class: 'gate' },
    logo(),
    el('h1', null, 'Finish signing in in your browser'),
    el('p', null, `Your browser opened a console page of ${host} that names this Mac. Sign in there as usual if it asks, and choose Allow.`),
    el('div', { class: 'line' }, el('span', { class: 'spinner' }), 'Waiting for the browser…'),
    el('div', { class: 'actions' }, button('Cancel', cancel)),
    el('p', { class: 'fine' }, 'The request lasts five minutes. Nothing is signed in until you allow it.'));
}

function unreachableScreen() {
  return el('div', { class: 'gate' },
    logo(),
    el('h1', null, `Cannot reach ${view.address}`),
    el('p', null, 'The app could not reach the deployment. It needs the same network access as the console: check the connection or the VPN, then try again.'),
    view.failure && view.failure.detail ? reason(view.failure) : null,
    el('div', { class: 'actions' },
      button(view.busy ? 'Trying…' : 'Retry', () => open(view.address), 'primary', view.busy),
      button('Use another address', () => { update({ screen: 'address', failure: null, checked: null, note: null }); render(); }, '', view.busy)));
}

function savedList() {
  if (!view.connections.length || view.screen === 'waiting') return null;
  const rows = view.connections.map(c => el('li', null,
    el('div', { class: 'who' }, el('b', null, c.host), el('small', null, [c.label, c.person || c.email].filter(Boolean).join(', ') || 'Not signed in yet')),
    button('Open', () => open(c.host), 'small', view.busy),
    button('Forget', () => forget(c.host), 'small danger', view.busy)));
  return el('section', { class: 'gate' }, el('h2', null, 'Saved connections'), el('ul', { class: 'saved' }, rows));
}

function render() {
  const screen = view.screen === 'waiting' ? waitingScreen() : view.screen === 'unreachable' ? unreachableScreen() : addressScreen();
  const focus = document.activeElement && document.activeElement.id === 'address';
  stage.replaceChildren(screen, savedList() || '', el('div', { class: 'version' }, view.version ? `Arbetern ${view.version}` : ''));
  const input = document.getElementById('address');
  if (input instanceof HTMLInputElement && (focus || view.screen === 'address') && !view.busy) {
    input.focus();
    input.setSelectionRange(input.value.length, input.value.length);
  }
}

/**
 * @param {unknown} value
 * @returns {value is Failure}
 */
const isFailure = value => typeof value === 'object' && value !== null && 'title' in value && !!value.title;

/**
 * @param {unknown} failure
 * @param {boolean} [opening]
 */
function fail(failure, opening) {
  /** @type {Failure} */
  const f = isFailure(failure) ? failure : { kind: 'error', title: 'Something went wrong', detail: String(failure || '') };
  view.failure = null;
  if (f.kind === 'cancelled') return;
  if (f.kind === 'unreachable' && opening) {
    update({ screen: 'unreachable', failure: f });
    return;
  }
  view.screen = 'address';
  if (f.kind === 'signed_out') view.note = { title: f.title, detail: f.detail };
  else view.failure = f;
}

async function check() {
  if (view.busy || !view.address) return;
  update({ busy: true, failure: null, checked: null });
  render();
  try {
    view.checked = await invoke('check_host', { address: view.address });
    view.address = view.checked.host;
  } catch (e) {
    fail(e);
  }
  view.busy = false;
  render();
}

async function signIn() {
  if (view.busy || !view.checked || view.screen === 'waiting') return;
  const attempt = ++attempts;
  update({ screen: 'waiting', failure: null });
  render();
  try {
    await invoke('sign_in', { host: view.checked.host });
    if (attempt !== attempts) return;
    update({ screen: 'address', address: '', checked: null, note: null });
  } catch (e) {
    if (attempt !== attempts) return;
    view.screen = 'address';
    fail(e);
  }
  // What the app asked to show while the browser was open is shown now.
  if (deferred) {
    deferred = false;
    await load();
  } else {
    render();
  }
}

function cancel() {
  invoke('cancel_sign_in', {}).catch(() => {});
}

/** @param {string} host */
async function open(host) {
  if (view.busy) return;
  update({ busy: true, failure: null, note: null, checked: null, address: host });
  render();
  let signedOut = false;
  try {
    await invoke('open_connection', { host });
  } catch (e) {
    fail(e, true);
    signedOut = isFailure(e) && e.kind === 'signed_out';
  }
  view.busy = false;
  if (signedOut) await check(); else render();
}

/** @param {string} host */
async function forget(host) {
  if (view.busy) return;
  view.busy = true;
  render();
  try {
    await invoke('forget_connection', { host });
  } catch (e) {
    fail(e);
  }
  view.busy = false;
  await load();
}

async function load() {
  if (view.screen === 'waiting') {
    deferred = true;
    return;
  }
  let state;
  try {
    state = await invoke('connect_state', {});
  } catch (e) {
    fail(e);
    render();
    return;
  }
  view.connections = state.connections || [];
  view.version = state.version || '';
  const offer = state.offer;
  if (!offer) { render(); return; }
  update({ address: offer.host, checked: null, failure: null, note: null, busy: false });
  if (offer.kind === 'unreachable') {
    view.screen = 'unreachable';
    view.failure = { kind: 'unreachable', title: offer.title, detail: offer.detail };
    render();
    return;
  }
  view.screen = 'address';
  if (offer.kind === 'failure') view.failure = { kind: 'error', title: offer.title, detail: offer.detail };
  else view.note = { title: offer.title, detail: offer.detail };
  render();
  // A host out of a link is only shown; one the app already knows is checked right away.
  if (offer.kind === 'signed_out') await check();
}

window.__connect = { refresh: load };
window.matchMedia('(prefers-color-scheme: light)').addEventListener('change', () => render());
load();
