import { theme, toggleTheme, setSidebarCollapsed, sidebarCollapsed } from './theme.js';
import * as api from './api.js';
import { byId, $$, escapeHtml, avatarHtml, personLabel, errorHtml, watchCss } from './dom.js';
import { state, hasRole } from './state.js';
import * as dialog from './lib/dialog.js';
import { renderGate } from './pages/gate.js';
import { initDesktop } from './lib/desktop.js';

const ID = '([a-z0-9][a-z0-9-]{0,62})';

const PAGES = {
  overview: { title: 'Overview', load: () => import('./pages/overview.js') },
  sessions: { title: 'Sessions', load: () => import('./pages/sessions.js') },
  profile: { title: 'Profile', load: () => import('./pages/profile.js') },
  integrations: { title: 'Integrations', load: () => import('./pages/integrations.js') },
  skills: { title: 'Skills and instructions', load: () => import('./pages/skills.js') },
  connectors: { title: 'Connectors', load: () => import('./pages/connectors.js') },
  workflows: { title: 'Workflows', load: () => import('./pages/workflows.js') },
  dashboards: { title: 'Dashboards', load: () => import('./pages/dashboards.js') },
  projects: { title: 'Projects', load: () => import('./pages/projects.js') },
  pulls: { title: 'Pull requests', load: () => import('./pages/pulls.js') },
  tickets: { title: 'Tickets', load: () => import('./pages/tickets.js') },
  usage: { title: 'Usage', load: () => import('./pages/usage.js') },
  changelog: { title: 'Changelog', load: () => import('./pages/changelog.js') },
  admin: { title: 'Admin', load: () => import('./pages/admin.js') },
  api: { title: 'API', load: () => import('./pages/api.js') },
  'desktop-link': { title: 'Link the desktop app', load: () => import('./pages/desktop-link.js') },
};

// Paths are the ones the server answers with the shell; each maps to a page module and its route parameters.
const ROUTES = [
  [/^\/ui\/?$/, 'overview'],
  [/^\/ui\/overview\/?$/, 'overview'],
  [/^\/ui\/sessions\/?$/, 'sessions'],
  [/^\/ui\/session\/(arb_[0-9a-f]{32})\/?$/, 'sessions', ['id']],
  [/^\/ui\/context\/?$/, 'profile'],
  [/^\/ui\/integrations\/?$/, 'integrations'],
  [/^\/ui\/skills\/?$/, 'skills'],
  [new RegExp(`^/ui/skill/${ID}/?$`), 'skills', ['id']],
  [/^\/ui\/mcp\/?$/, 'connectors'],
  [/^\/ui\/workflows\/?$/, 'workflows'],
  [new RegExp(`^/ui/${ID}/workflow/${ID}/?$`), 'workflows', ['label', 'id']],
  [/^\/ui\/dashboards\/?$/, 'dashboards'],
  [new RegExp(`^/ui/${ID}/dashboard/${ID}/?$`), 'dashboards', ['label', 'id']],
  [/^\/ui\/projects\/?$/, 'projects'],
  [new RegExp(`^/ui/project/${ID}/?$`), 'projects', ['id']],
  [/^\/ui\/pulls\/?$/, 'pulls'],
  [/^\/ui\/tickets\/?$/, 'tickets'],
  [/^\/ui\/billing\/?$/, 'usage', [], { tab: 'cost' }],
  [/^\/ui\/performance\/?$/, 'usage', [], { tab: 'performance' }],
  [/^\/ui\/git\/?$/, 'usage', [], { tab: 'git' }],
  [/^\/ui\/changelog\/?$/, 'changelog'],
  [/^\/ui\/access\/?$/, 'admin', [], { section: 'access' }],
  [/^\/ui\/backend\/?$/, 'admin', [], { section: 'state' }],
  [/^\/ui\/api\/?$/, 'api'],
  [/^\/ui\/desktop\/link\/?$/, 'desktop-link'],
];

const view = byId('view');
let current = null;
let routeSeq = 0;
let gate = null;

function match(path) {
  for (const [re, page, names = [], fixed = {}] of ROUTES) {
    const m = path.match(re);
    if (!m) continue;
    const params = { ...fixed };
    names.forEach((name, i) => { params[name] = decodeURIComponent(m[i + 1]); });
    return { page, params };
  }
  return null;
}

function setTitle(text) {
  document.title = `${state.settings.header} — ${text}`;
}

function markNav(page) {
  $$('.nav-item, .api-link').forEach(a => {
    const active = a.dataset.nav === page;
    a.classList.toggle('active', active);
    if (active) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  });
}

function leave() {
  if (!current) return;
  current.timers.forEach(clearInterval);
  current.timeouts.forEach(clearTimeout);
  try { if (current.module && current.module.leave) current.module.leave(current.ctx); } catch (e) { console.error(e); }
  current = null;
}

function makeContext(seq, route) {
  const entry = { timers: [], timeouts: [], module: null, ctx: null, page: route.page };
  entry.ctx = {
    root: view,
    params: route.params,
    query: new URLSearchParams(location.search),
    alive: () => seq === routeSeq && !gate,
    title: setTitle,
    go,
    reload: () => route_(),
    every(ms, fn) {
      entry.timers.push(setInterval(() => { if (document.visibilityState === 'visible' && !dialog.formOpen()) fn(); }, ms));
    },
    later(ms, fn) {
      const id = setTimeout(fn, ms);
      entry.timeouts.push(id);
      return id;
    },
  };
  return entry;
}

async function route_() {
  if (gate) return;
  refreshMe();
  leave();
  const seq = ++routeSeq;
  const route = match(location.pathname) || { page: 'overview', params: {}, unknown: true };
  const meta = PAGES[route.page];
  markNav(route.page);
  setTitle(meta.title);
  delete document.documentElement.dataset.drawer;
  const entry = makeContext(seq, route);
  current = entry;
  if (route.unknown) {
    view.innerHTML = `<div class="empty tall error-note"><strong>There is no page at this address.</strong><span><a href="/ui/">Go to the overview</a></span></div>`;
    return;
  }
  view.innerHTML = '<div class="empty tall">Loading…</div>';
  window.scrollTo(0, 0);
  try {
    const mod = (await meta.load()).default;
    if (seq !== routeSeq) return;
    entry.module = mod;
    await mod.render(entry.ctx);
  } catch (err) {
    console.error(err);
    if (seq === routeSeq && !gate) view.innerHTML = errorHtml(err, `The ${meta.title} page could not be shown.`);
  }
}

/** Navigates within the console; history only ever grows by pushState. */
function go(path) {
  if (location.pathname + location.search !== path) history.pushState({}, '', path);
  return route_();
}

function showGate(kind, reason) {
  if (gate && gate.kind === kind) return;
  leave();
  routeSeq++;
  gate = { kind };
  document.documentElement.dataset.gate = kind;
  setTitle(kind === 'anonymous' ? 'Sign in' : 'No access');
  renderGate(view, kind, reason);
}

function renderIdentity() {
  const me = state.me;
  const btn = byId('user-button');
  if (!me || me.anonymous) {
    btn.innerHTML = avatarHtml('', true) + '<span class="user-name">Not signed in</span>';
    return;
  }
  const name = personLabel(me);
  btn.innerHTML = avatarHtml(name, false) + `<span class="user-name">${escapeHtml(name)}</span>`;
}

function renderNav() {
  const show = { projects: state.settings.projects === true, admin: hasRole('access_admin') || hasRole('state_viewer') };
  $$('.nav-item').forEach(a => { if (a.dataset.nav in show) a.hidden = !show[a.dataset.nav]; });
}

function adoptMe(me) {
  state.me = me;
  renderIdentity();
  renderNav();
  if (me.anonymous) { showGate('anonymous'); return false; }
  if (me.may_use === false && !hasRole('access_admin')) { showGate('forbidden', me.reason); return false; }
  return true;
}

async function loadMe() {
  return adoptMe(await api.get('/api/me', { revalidate: true }));
}

// Roles and grants change while a tab stays open.
function refreshMe() {
  api.get('/api/me').then(me => { if (me !== state.me && adoptMe(me)) route_(); }).catch(() => {});
}

function adoptSettings(settings) {
  if (!settings) return;
  if (settings.header) state.settings.header = String(settings.header);
  state.settings.projects = settings.projects === true;
  state.settings.desktop = settings.desktop || null;
  state.settings.version = settings.version || '';
  byId('header-title').textContent = state.settings.header;
}

let recheck = null;
// A 403 is either "you may not do this one thing" (the page shows it) or "you may not use the assistant at all",
// which only /api/me can tell apart.
function onForbidden() {
  if (gate || recheck) return;
  recheck = loadMe().catch(() => {}).finally(() => { setTimeout(() => { recheck = null; }, 5000); });
}

const globalActions = {
  ...dialog.actions,
  'theme-toggle': () => { toggleTheme(); syncThemeToggle(); },
  'sidebar-collapse': () => { setSidebarCollapsed(!sidebarCollapsed()); syncSidebarToggle(); },
  'drawer-toggle': () => {
    const root = document.documentElement;
    if (root.dataset.drawer === 'open') delete root.dataset.drawer; else root.dataset.drawer = 'open';
  },
  'drawer-close': () => { delete document.documentElement.dataset.drawer; },
  'reload-page': () => location.reload(),
  'set-days': el => { state.days = Number(el.dataset.value) || 0; return route_(); },
};

async function run(name, el, e) {
  const handler = (current && current.module && current.module.actions && current.module.actions[name]) || globalActions[name];
  if (!handler) return;
  try {
    await handler(el, e, current ? current.ctx : null);
  } catch (err) {
    console.error(err);
    if (!(err instanceof api.ApiError && err.status === 401)) dialog.uiError('That did not work', err);
  }
}

function syncThemeToggle() {
  const btn = byId('theme-toggle');
  btn.title = 'Switch to ' + (theme() === 'light' ? 'dark' : 'light') + ' theme';
  btn.setAttribute('aria-checked', String(theme() !== 'light'));
}

function syncSidebarToggle() {
  const btn = byId('sidebar-collapse');
  btn.title = sidebarCollapsed() ? 'Expand navigation' : 'Collapse navigation';
  btn.setAttribute('aria-label', btn.title);
  btn.setAttribute('aria-expanded', String(!sidebarCollapsed()));
}

function isPlainClick(e) {
  return e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;
}

document.addEventListener('click', e => {
  const el = e.target.closest('a[href], [data-action]:not(form)');
  if (!el) return;
  if (el.dataset.action) {
    if (el.tagName === 'A') e.preventDefault();
    run(el.dataset.action, el, e);
    return;
  }
  if (!isPlainClick(e) || el.target || el.hasAttribute('download')) return;
  if (el.origin !== location.origin || !el.pathname.startsWith('/ui/') || /\.[a-z0-9]+$/i.test(el.pathname)) return;
  e.preventDefault();
  go(el.pathname + el.search);
});

document.addEventListener('submit', e => {
  const form = e.target.closest('form[data-action]');
  if (!form) return;
  e.preventDefault();
  run(form.dataset.action, form, e);
});

for (const type of ['change', 'input']) {
  document.addEventListener(type, e => {
    const el = e.target.closest(`[data-${type}]`);
    if (el) run(el.dataset[type], el, e);
  });
}

document.addEventListener('keydown', e => {
  dialog.onKeydown(e);
  if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return;
  const el = e.target.closest('[data-enter]');
  if (!el) return;
  e.preventDefault();
  run(el.dataset.enter, el, e);
});

window.addEventListener('popstate', () => route_());
document.addEventListener('themechange', syncThemeToggle);

function loadLogo() {
  const img = new Image();
  img.addEventListener('load', () => {
    const el = byId('logo-icon');
    el.textContent = '';
    el.classList.add('has-logo');
    el.appendChild(img);
  });
  img.alt = '';
  img.src = '/ui/logo.png';
}

async function boot() {
  watchCss();
  initDesktop({ go });
  syncThemeToggle();
  syncSidebarToggle();
  loadLogo();
  api.onStatus('unauthorized', () => showGate('anonymous'));
  api.onStatus('forbidden', onForbidden);
  const first = match(location.pathname);
  if (first) PAGES[first.page].load().catch(() => {});
  const [settings, me] = await Promise.all([api.settle(api.get('/api/settings')), api.settle(api.get('/api/me'))]);
  adoptSettings(settings.data);
  try {
    if (me.error) throw me.error;
    if (adoptMe(me.data)) await route_();
  } catch (err) {
    if (!gate) view.innerHTML = errorHtml(err, 'The console could not find out who you are.');
  }
}

boot();
