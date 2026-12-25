import { html, render, nothing } from './view.js';
import { state } from './state.js';
import { loading, couldNotLoad, message } from './parts/states.js';
import { closeSheet } from './lib/sheet.js';
import { byId } from './dom.js';

const ID = '([a-z0-9][a-z0-9-]{0,62})';

export interface PageContext {
  /** What the address names: ids, a tab. */
  params: Record<string, string>;
  query: URLSearchParams;
  /** False once the person has left the page; late answers are then dropped. */
  alive: () => boolean;
  /** Draws the page: a main.page and, when the page has one, an aside.pane. */
  render: (template: unknown) => void;
  title: (text: string) => void;
  go: (path: string) => void;
  reload: () => void;
  /** Repeats while the page is open and its tab is visible. */
  every: (ms: number, run: () => void) => void;
  /** Runs once, unless the page is left first. */
  later: (ms: number, run: () => void) => number;
  onLeave: (run: () => void) => void;
  /** Handles a move between two addresses of this page without mounting it again. */
  onRoute: (run: () => void) => void;
  /** Picks what a window too narrow for both the list and the pane shows. */
  show: (which: 'list' | 'details') => void;
}

export type Page = { mount: (ctx: PageContext) => unknown };

interface PageEntry {
  title: string;
  /** The menu item that is current while the page is open. */
  menu?: string;
  load: () => Promise<{ default: Page }>;
}

const pages = {
  overview: { title: 'Overview', menu: 'overview', load: () => import('./pages/overview.js') },
  sessions: { title: 'Sessions', menu: 'sessions', load: () => import('./pages/sessions.js') },
  session: { title: 'Session', menu: 'sessions', load: () => import('./pages/session.js') },
  pulls: { title: 'Pull requests', menu: 'pulls', load: () => import('./pages/pulls.js') },
  tickets: { title: 'Tickets', menu: 'tickets', load: () => import('./pages/tickets.js') },
  workflows: { title: 'Workflows', menu: 'workflows', load: () => import('./pages/workflows.js') },
  projects: { title: 'Projects', menu: 'projects', load: () => import('./pages/projects.js') },
  project: { title: 'Project', menu: 'projects', load: () => import('./pages/project.js') },
  dashboards: { title: 'Dashboards', menu: 'dashboards', load: () => import('./pages/dashboards.js') },
  dashboard: { title: 'Dashboard', menu: 'dashboards', load: () => import('./pages/dashboard.js') },
  skills: { title: 'Skills', menu: 'skills', load: () => import('./pages/skills.js') },
  skill: { title: 'Skill', menu: 'skills', load: () => import('./pages/skill.js') },
  connections: { title: 'Connections', menu: 'connections', load: () => import('./pages/connections.js') },
  usage: { title: 'Usage', menu: 'usage', load: () => import('./pages/usage.js') },
  access: { title: 'Access', menu: 'access', load: () => import('./pages/access.js') },
  state: { title: 'Stored state', menu: 'state', load: () => import('./pages/state.js') },
  profile: { title: 'Profile', load: () => import('./pages/profile.js') },
  changelog: { title: 'What’s new', load: () => import('./pages/changelog.js') },
  api: { title: 'API reference', load: () => import('./pages/api.js') },
  'desktop-link': { title: 'Link the desktop app', load: () => import('./pages/desktop-link.js') },
} satisfies Record<string, PageEntry>;

type PageName = keyof typeof pages;

export const PAGES: Record<PageName, PageEntry> = pages;

// The addresses the server answers with the shell: [pattern, page, names of the captured parts, fixed parts].
const ROUTES: [RegExp, PageName, string[]?, Record<string, string>?][] = [
  [/^\/ui\/?$/, 'overview'],
  [/^\/ui\/overview\/?$/, 'overview'],
  [/^\/ui\/sessions\/?$/, 'sessions'],
  [/^\/ui\/session\/(arb_[0-9a-f]{32})\/?$/, 'session', ['id']],
  [/^\/ui\/context\/?$/, 'profile'],
  [/^\/ui\/integrations\/?$/, 'connections', [], { tab: 'integrations' }],
  [/^\/ui\/mcp\/?$/, 'connections', [], { tab: 'connectors' }],
  [/^\/ui\/skills\/?$/, 'skills'],
  [new RegExp(`^/ui/skill/${ID}/?$`), 'skill', ['id']],
  [/^\/ui\/workflows\/?$/, 'workflows'],
  [new RegExp(`^/ui/${ID}/workflow/${ID}/?$`), 'workflows', ['label', 'id']],
  [/^\/ui\/dashboards\/?$/, 'dashboards'],
  [new RegExp(`^/ui/${ID}/dashboard/${ID}/?$`), 'dashboard', ['label', 'id']],
  [/^\/ui\/projects\/?$/, 'projects'],
  [new RegExp(`^/ui/project/${ID}/?$`), 'project', ['id']],
  [/^\/ui\/pulls\/?$/, 'pulls'],
  [/^\/ui\/tickets\/?$/, 'tickets'],
  [/^\/ui\/billing\/?$/, 'usage', [], { tab: 'cost' }],
  [/^\/ui\/performance\/?$/, 'usage', [], { tab: 'performance' }],
  [/^\/ui\/git\/?$/, 'usage', [], { tab: 'git' }],
  [/^\/ui\/changelog\/?$/, 'changelog'],
  [/^\/ui\/access\/?$/, 'access'],
  [/^\/ui\/backend\/?$/, 'state'],
  [/^\/ui\/api\/?$/, 'api'],
  [/^\/ui\/desktop\/link\/?$/, 'desktop-link'],
];

interface Lifetime {
  name: PageName;
  params: Record<string, string>;
  timers: number[];
  timeouts: number[];
  leaving: (() => void)[];
  moved: (() => void) | null;
}

interface Mounted extends Lifetime {
  ctx: PageContext;
}

const view = byId('view', HTMLElement);
const listeners: ((menuKey: string) => void)[] = [];
let current: Mounted | null = null;
let seq = 0;
let held = false;

export function match(path: string): { page: PageName; params: Record<string, string> } | null {
  for (const [pattern, page, names = [], fixed = {}] of ROUTES) {
    const found = path.match(pattern);
    if (!found) continue;
    const params = { ...fixed };
    names.forEach((name, i) => { params[name] = decodeURIComponent(found[i + 1] ?? '') });
    return { page, params };
  }
  return null;
}

export function setTitle(text: string) {
  document.title = `${text}, ${state.settings.header}`;
}

/** Hears every move to an address, with the name of the menu item it belongs to. */
export function onRoute(listener: (menuKey: string) => void) {
  listeners.push(listener);
}

function leave() {
  const entry = current;
  if (!entry) return;
  current = null;
  entry.timers.forEach(clearInterval);
  entry.timeouts.forEach(clearTimeout);
  for (const run of entry.leaving) {
    try { run() } catch (err) { console.error(err) }
  }
}

// In a window too narrow for both, the list and the pane take turns. The part that leaves would take the keyboard's
// place and the scroll position with it, so the part that comes gets the focus, and the list gets back where it was.
function handOver(details: boolean, cameFrom: Element | null, listTop: number) {
  const page = view.querySelector<HTMLElement>('.page.has-picks');
  const pane = view.querySelector<HTMLElement>('.pane.picks');
  const [shown, gone] = details ? [pane, page] : [page, pane];
  if (!shown || !gone || gone.getClientRects().length) return;
  window.scrollTo(0, details ? 0 : listTop);
  const active = document.activeElement;
  if (active && active !== document.body && !view.contains(active)) return;
  const back = !details && cameFrom instanceof HTMLElement && shown.contains(cameFrom) ? cameFrom : shown;
  if (back === shown) shown.tabIndex = -1;
  back.focus({ preventScroll: true });
}

function contextOf(entry: Lifetime, mine: number) {
  let cameFrom: Element | null = null;
  let listTop = 0;
  const ctx: PageContext = {
    params: entry.params,
    query: new URLSearchParams(location.search),
    alive: () => mine === seq && !held,
    render(template) { if (ctx.alive()) render(template, view) },
    title: setTitle,
    go,
    reload: () => { leave(); return route() },
    every(ms, run) {
      entry.timers.push(setInterval(() => { if (document.visibilityState === 'visible') run() }, ms));
    },
    later(ms, run) {
      const id = setTimeout(run, ms);
      entry.timeouts.push(id);
      return id;
    },
    onLeave(run) { entry.leaving.push(run) },
    onRoute(run) { entry.moved = run },
    show(which) {
      const details = which === 'details';
      if (view.classList.contains('show-details') === details) return;
      if (details) {
        cameFrom = document.activeElement;
        listTop = window.scrollY;
      }
      view.classList.toggle('show-details', details);
      view.classList.toggle('show-list', !details);
      requestAnimationFrame(() => { if (ctx.alive()) handOver(details, cameFrom, listTop) });
    },
  };
  return ctx;
}

function focusPage() {
  const active = document.activeElement;
  if (active && active !== document.body && !view.contains(active)) return;
  const main = view.querySelector('main');
  if (main) {
    main.tabIndex = -1;
    main.focus({ preventScroll: true });
  }
}

async function route() {
  if (held) return;
  closeSheet();
  const found = match(location.pathname);
  const meta = found ? PAGES[found.page] : null;
  listeners.forEach(listener => listener(meta ? meta.menu || '' : ''));

  const mounted = current;
  if (found && mounted && mounted.name === found.page && mounted.moved) {
    const params = mounted.ctx.params;
    Object.keys(params).forEach(key => delete params[key]);
    Object.assign(params, found.params);
    mounted.ctx.query = new URLSearchParams(location.search);
    mounted.moved();
    return;
  }

  leave();
  const mine = ++seq;
  view.dataset.page = found ? found.page : 'none';
  view.className = 'workspace show-list';
  window.scrollTo(0, 0);
  if (!found || !meta) {
    setTitle('No such page');
    render(html`<main class="page">${message({
      kind: 'find', title: 'There is no page at this address',
      note: 'The address may be mistyped, or the page may have been removed.',
      action: html`<a class="button" href="/ui/">Go to the overview</a>`,
    })}</main>`, view);
    return;
  }
  setTitle(meta.title);
  const lifetime: Lifetime = { name: found.page, params: found.params, timers: [], timeouts: [], leaving: [], moved: null };
  const entry: Mounted = Object.assign(lifetime, { ctx: contextOf(lifetime, mine) });
  current = entry;
  // An empty page for an instant reads better than rows that flash; the placeholder comes when the module is slow.
  const slow = setTimeout(() => { if (mine === seq && !view.firstElementChild) render(html`<main class="page">${loading(meta.title)}</main>`, view) }, 150);
  render(nothing, view);
  try {
    const page = (await meta.load()).default;
    clearTimeout(slow);
    if (mine !== seq || held) return;
    await page.mount(entry.ctx);
    if (mine === seq) focusPage();
  } catch (err) {
    clearTimeout(slow);
    console.error(err);
    if (mine !== seq || held) return;
    render(html`<main class="page">${couldNotLoad({ title: `The ${meta.title} page could not be shown`, error: err, retry: () => { leave(); route() } })}</main>`, view);
  }
}

/** Opens an address of the console. History only ever grows. */
export function go(path: string) {
  if (location.pathname + location.search !== path) history.pushState({}, '', path);
  return route();
}

/** Mounts the page of the current address again, as after the person's access changed. */
export function refresh() {
  leave();
  return route();
}

/** Takes the page away and shows a template in its place, as when the person is not signed in. Loading the console again brings the pages back. */
export function hold(template: unknown, title: string) {
  leave();
  seq++;
  held = true;
  view.dataset.page = 'gate';
  view.className = 'workspace show-list';
  setTitle(title);
  render(template, view);
}

export const isHeld = () => held;

/** Fetches the module of the page at this address before it is needed. */
export function preload(path: string) {
  const found = match(path);
  if (found) PAGES[found.page].load().catch(() => {});
}

const isPlainClick = (e: MouseEvent) => e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;

/** Starts routing: links inside the console move without loading the document again. */
export function start() {
  document.addEventListener('click', event => {
    if (event.defaultPrevented || !isPlainClick(event) || !(event.target instanceof Element)) return;
    const a = event.target.closest<HTMLAnchorElement>('a[href]');
    if (!a || a.target || a.hasAttribute('download')) return;
    if (a.origin !== location.origin || !a.pathname.startsWith('/ui/') || /\.[a-z0-9]+$/i.test(a.pathname) || a.pathname.startsWith('/ui/design/')) return;
    event.preventDefault();
    go(a.pathname + a.search);
  });
  window.addEventListener('popstate', () => route());
  return route();
}
