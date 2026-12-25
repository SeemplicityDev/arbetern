import * as api from '../api.js';
import { to } from '../api.js';
import type { Answer, ApiError, Settled, Url } from '../api.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { state } from '../state.js';
import { windowSelect } from '../lib/usage.js';
import { pageHead, tabs } from '../parts/layout.js';
import { loading, couldNotLoad } from '../parts/states.js';
import { costView } from './usage/cost.js';
import { performanceView } from './usage/performance.js';
import type { ViewTools } from './usage/performance.js';
import { gitView } from './usage/git.js';

/** Where each view reads its figures. */
interface Paths {
  cost: '/api/billing/summary';
  performance: '/api/metrics/summary';
  git: '/api/pulls/summary';
}

type Tab = keyof Paths;
type Figures = { [K in Tab]: Answer<'GET', Paths[K]> };

interface View<K extends Tab> {
  name: string;
  path: string;
  url: (days: number) => Url<Paths[K]>;
  /** api.swr, written out in each view: only next to its own address does the type check see that the answer is that view's figures. */
  swr: (url: Url<Paths[K]>, show: (result: Settled<Figures[K]>) => void) => Promise<void>;
  view: (d: Figures[K], tools: ViewTools) => unknown;
  every: number;
  about: string;
  failed: (err: ApiError) => string;
}

interface State {
  data: Partial<Figures>;
  error: Partial<Record<Tab, ApiError>>;
  days: Partial<Record<Tab, number>>;
  asked: Partial<Record<Tab, number>>;
  /** The tables shown in full. */
  more: Set<string>;
}

interface Handlers {
  window: () => void;
}

// every is how often an open tab asks again; cache.js keeps an answer for less than that.
const VIEWS: { [K in Tab]: View<K> } = {
  cost: {
    name: 'Cost', path: '/ui/billing', url: days => to('/api/billing/summary', { days }), swr: (url, show) => api.swr(url, show), view: costView, every: 30000,
    about: 'What the models cost, by team, entry path, person, model and workflow.',
    failed: () => 'The usage figures could not be read',
  },
  performance: {
    name: 'Performance', path: '/ui/performance', url: days => to('/api/metrics/summary', { days }), swr: (url, show) => api.swr(url, show), view: performanceView, every: 30000,
    about: 'How long requests take, where that time goes, and how often a turn ends without an answer. Nothing here is tied to a person, a channel or a prompt.',
    failed: () => 'The performance figures could not be read',
  },
  git: {
    name: 'Git', path: '/ui/git', url: days => to('/api/pulls/summary', { days }), swr: (url, show) => api.swr(url, show), view: gitView, every: 300000,
    about: 'Every pull request arbetern opened on GitHub: how many were merged or closed, for whom, in which repository and how fast.',
    failed: err => (err && err.status === 503 ? 'GitHub is not connected, so there are no pull requests to count' : 'The pull request figures could not be read'),
  },
};
const TICK_MS = 30000;
const READ_AHEAD_MS = 400;

const isTab = (key: string | undefined): key is Tab => key !== undefined && Object.hasOwn(VIEWS, key);

export default {
  mount(ctx: PageContext) {
    // data, error, days and asked are kept for each view; days is the window a view's data is for.
    const s: State = { data: {}, error: {}, days: {}, asked: {}, more: new Set() };
    const keyNow = () => (isTab(ctx.params.tab) ? ctx.params.tab : 'cost');
    const tools: ViewTools = { more: s.more, showMore: name => { s.more.add(name); draw() } };

    function body<K extends Tab>(key: K) {
      const view = VIEWS[key];
      if (s.data[key]) return view.view(s.data[key], tools);
      if (s.error[key]) return couldNotLoad({ title: view.failed(s.error[key]), error: s.error[key], note: 'Sessions and workflows are not affected.', retry: load });
      return loading(`the ${view.name.toLowerCase()} figures`, 5);
    }

    function draw() {
      const key = keyNow();
      const view = VIEWS[key];
      const waits = s.data[key] != null && s.days[key] !== state.days;
      ctx.title(`Usage, ${view.name.toLowerCase()}`);
      ctx.render(html`<main class="page">
        ${pageHead({ title: 'Usage', note: view.about, actions: windowSelect(on.window) })}
        ${tabs('Views of the usage figures', Object.values(VIEWS).map(v => ({ href: v.path, name: v.name })), view.path)}
        <div class=${waits ? 'held' : nothing} aria-busy=${waits ? 'true' : nothing}>${body(key)}</div>
      </main>`);
    }

    function read<K extends Tab>(key: K) {
      const view = VIEWS[key];
      const days = state.days;
      s.asked[key] = Date.now();
      return view.swr(view.url(days), r => {
        if (!ctx.alive() || days !== state.days) return;
        if (r.error) {
          s.error[key] = r.error;
          if (s.days[key] !== days) delete s.data[key];
        } else {
          s.data[key] = r.data;
          s.days[key] = days;
          delete s.error[key];
        }
        if (key === keyNow()) draw();
      });
    }

    function load() { return read(keyNow()) }

    const readAhead = () => ctx.later(READ_AHEAD_MS, () => Object.entries(VIEWS).forEach(([key, view]) => { if (key !== keyNow()) api.get(view.url(state.days)).catch(() => {}) }));

    const on: Handlers = {
      // The figures stay on the page, dimmed, until those of the other window are there.
      window() {
        draw();
        readAhead();
        load();
      },
    };

    ctx.onRoute(() => { draw(); load() });
    ctx.every(TICK_MS, () => { if (Date.now() - (s.asked[keyNow()] || 0) >= VIEWS[keyNow()].every - 1000) load() });
    readAhead();
    draw();
    return load();
  },
};
