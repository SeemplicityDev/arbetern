import { html, render, nothing } from '../js/view.js';
import { match, noSuchPage, PAGES } from '../js/routes.js';
import type { PageContext } from '../js/router.js';
import { closeSheet } from '../js/lib/sheet.js';
import { toast } from '../js/lib/toast.js';
import { loading, couldNotLoad } from '../js/parts/states.js';
import { select } from '../js/parts/fields.js';
import { icon } from '../js/parts/icons.js';
import { gate } from '../js/shell/gate.js';
import { isGuide } from '../js/format.js';
import { readySheet } from './overlays.js';

interface PageSample {
  name: string;
  /** The console address of the page; for what is drawn in place of a page, a name of its own. */
  at: string;
  draw?: () => unknown;
}

const SAMPLES: PageSample[] = [
  { name: 'Overview', at: '/ui/' },
  { name: 'Sessions', at: '/ui/sessions' },
  { name: 'A session', at: '/ui/session/arb_39ea51c07b2d4e8fa6d1c0b94f7e232a' },
  { name: 'Pull requests', at: '/ui/pulls' },
  { name: 'Tickets', at: '/ui/tickets' },
  { name: 'Workflows', at: '/ui/workflows' },
  { name: 'A workflow', at: '/ui/platform/workflow/cert-check' },
  { name: 'Projects', at: '/ui/projects' },
  { name: 'A project', at: '/ui/project/4be07c2d915a3f68' },
  { name: 'Dashboards', at: '/ui/dashboards' },
  { name: 'A dashboard', at: '/ui/platform/dashboard/cluster-health' },
  { name: 'Skills', at: '/ui/skills' },
  { name: 'A skill', at: '/ui/skill/oncall-triage' },
  { name: 'Integrations', at: '/ui/integrations' },
  { name: 'Connectors', at: '/ui/mcp' },
  { name: 'Subscriptions', at: '/ui/subscriptions' },
  { name: 'Context', at: '/ui/context' },
  { name: 'A channel', at: '/ui/channel/C0EXAMPLE10' },
  { name: 'A person’s profile', at: '/ui/profile/U0EXAMPLE02' },
  { name: 'Usage, cost', at: '/ui/billing' },
  { name: 'Usage, performance', at: '/ui/performance' },
  { name: 'Usage, Git', at: '/ui/git' },
  { name: 'Access', at: '/ui/access' },
  { name: 'All subscriptions', at: '/ui/subscriptions/all' },
  { name: 'Stored state', at: '/ui/backend' },
  { name: 'Profile', at: '/ui/profile' },
  { name: 'What’s new', at: '/ui/changelog' },
  { name: 'API reference', at: '/ui/api' },
  { name: 'Link the desktop app', at: '/ui/desktop/link?challenge=E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM&state=example&port=53124&name=Dana%E2%80%99s+MacBook+Pro&platform=macos&version=0.1.4' },
  { name: 'No page at the address', at: '/ui/nowhere' },
  { name: 'Not signed in', at: 'signed-out', draw: () => gate('anonymous') },
  { name: 'May not use the assistant', at: 'no-access', draw: () => gate('forbidden', 'Your account is in no group that the access policy lets in.') },
];

interface Mounted {
  name: string;
  ctx: PageContext;
  timers: number[];
  timeouts: number[];
  leaving: (() => void)[];
  moved: (() => void) | null;
}

const isPlainClick = (e: MouseEvent) => e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;

/** Shows the console's pages in view, one at a time, with the list to pick from in bar; shown hears each page's menu item. The answer opens a page by its address, or the first one if none is open. */
export function showPageSamples(bar: HTMLElement, view: HTMLElement, shown: (menuKey: string) => void) {
  const first = SAMPLES[0]?.at ?? '/ui/';
  let mounted: Mounted | null = null;
  let seq = 0;
  let at = first;
  let opened = false;

  const drawBar = () => {
    const place = SAMPLES.findIndex(s => s.at === at);
    const sample = SAMPLES[place];
    const step = (by: number) => { const next = SAMPLES[place + by]; if (next) open(next.at) };
    render(html`<button type="button" class="button" aria-label="The page before" ?disabled=${place <= 0} @click=${() => step(-1)}>${icon('back', { size: 16 })}</button>
      ${select({ label: 'Page', id: 'page-pick', value: sample ? at : '', options: [...(sample ? [] : [['', 'Opened from a page']]), ...SAMPLES.map(s => [s.at, s.name])], onChange: open })}
      <button type="button" class="button" aria-label="The next page" ?disabled=${place < 0 || place >= SAMPLES.length - 1} @click=${() => step(1)}>${icon('opens', { size: 16 })}</button>
      ${sample?.draw ? nothing : html`<span class="code dim" aria-label="Its address in the console">${at.split('?')[0]}</span>`}`, bar);
  };

  function leave() {
    const entry = mounted;
    if (!entry) return;
    mounted = null;
    entry.timers.forEach(clearInterval);
    entry.timeouts.forEach(clearTimeout);
    for (const run of entry.leaving) {
      try { run() } catch (err) { console.error(err) }
    }
  }

  function contextOf(entry: Omit<Mounted, 'ctx'>, mine: number, query: URLSearchParams, params: Record<string, string>): PageContext {
    const ctx: PageContext = {
      params,
      query,
      alive: () => mine === seq,
      render(template) { if (ctx.alive()) render(template, view) },
      title() {},
      go: open,
      reload: () => { leave(); open(at) },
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
        view.classList.toggle('show-details', which === 'details');
        view.classList.toggle('show-list', which !== 'details');
      },
    };
    return ctx;
  }

  // What the console's router does for an address, without the browser's own address, title, scroll position or focus.
  async function open(address: string) {
    at = address;
    opened = true;
    drawBar();
    closeSheet();
    const sample = SAMPLES.find(s => s.at === address);
    const url = new URL(address, location.origin);
    const found = sample?.draw ? null : match(url.pathname);

    const current = mounted;
    if (found && current && current.name === found.page && current.moved) {
      const params = current.ctx.params;
      Object.keys(params).forEach(key => delete params[key]);
      Object.assign(params, found.params);
      current.ctx.query = url.searchParams;
      current.moved();
      return;
    }

    leave();
    const mine = ++seq;
    shown(found ? PAGES[found.page].menu ?? '' : '');
    view.dataset.page = found ? found.page : sample?.draw ? 'gate' : 'none';
    view.classList.remove('show-details');
    view.classList.add('show-list');
    if (!found) {
      render(sample?.draw ? sample.draw() : noSuchPage(), view);
      return;
    }
    const meta = PAGES[found.page];
    const entry: Omit<Mounted, 'ctx'> = { name: found.page, timers: [], timeouts: [], leaving: [], moved: null };
    const ctx = contextOf(entry, mine, url.searchParams, found.params);
    mounted = Object.assign(entry, { ctx });
    const slow = setTimeout(() => { if (mine === seq && !view.firstElementChild) render(html`<main class="page">${loading(meta.title)}</main>`, view) }, 150);
    render(nothing, view);
    try {
      const page = (await meta.load()).default;
      clearTimeout(slow);
      if (mine !== seq) return;
      await page.mount(ctx);
    } catch (err) {
      clearTimeout(slow);
      console.error(err);
      if (mine !== seq) return;
      render(html`<main class="page">${couldNotLoad({ title: `The ${meta.title} page could not be shown`, error: err, retry: () => { leave(); open(at) } })}</main>`, view);
    }
  }

  document.addEventListener('click', event => {
    if (event.defaultPrevented || !isPlainClick(event) || !(event.target instanceof Element)) return;
    const a = event.target.closest<HTMLAnchorElement>('a[href]');
    if (!a || !(view.contains(a) || a.closest('#sheet, #toasts')) || a.origin !== location.origin || a.pathname === location.pathname || isGuide(a.pathname)) return;
    event.preventDefault();
    if (a.pathname.startsWith('/ui/') && !a.hasAttribute('download')) open(a.pathname + a.search);
    else toast('This link leads to the server, and the examples here have none behind them.');
  });

  bar.replaceChildren();
  readySheet();
  drawBar();
  return { open, start: () => { if (!opened) open(first) } };
}
