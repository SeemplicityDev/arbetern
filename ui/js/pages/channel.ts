import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { CommandsChannelContext, CommandsUserContextMetrics, ContextAnswer } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { pageHead, sectionHead, facts, outLink } from '../parts/layout.js';
import { loading, couldNotLoad, none, message } from '../parts/states.js';
import { ago } from '../parts/people.js';
import { rankBars } from '../parts/figures.js';
import { turnsList, writtenProse } from '../parts/memory.js';
import type { TurnsHandlers, TurnsState } from '../parts/memory.js';
import { CHANNELS, asker, channelName, countFacts } from './context/model.js';

const SLACK_CHANNEL = 'https://slack.com/app_redirect?channel=';
const MOST_PEOPLE = 8;

interface State extends TurnsState {
  channel: Partial<CommandsChannelContext> | null;
  error: ApiError | null;
  /** The names the organization's context has for the people who asked. */
  names: Map<string, string>;
}

interface Handlers extends TurnsHandlers {
  retry: () => void;
}

const back = { href: CHANNELS, label: 'Context' };

function refusedView(err: ApiError, on: Handlers) {
  if (err.status === 403) {
    return html`${pageHead({ title: 'Channel', back })}${message({
      kind: 'lock', title: 'This channel is not public',
      note: 'What was asked in it is shown to state viewers only. An access admin grants that role in the access policy.',
    })}`;
  }
  if (err.status === 404) {
    return html`${pageHead({ title: 'Channel', back })}${message({
      kind: 'find', title: 'Nothing is remembered of this channel',
      note: 'Nobody has asked arbetern anything there, or what was asked is no longer kept.',
      action: html`<a class="button" href=${CHANNELS}>All channels</a>`,
    })}`;
  }
  return html`${pageHead({ title: 'Channel', back })}${couldNotLoad({ title: 'The channel could not be read', error: err, note: 'Nothing was lost.', retry: on.retry })}`;
}

function askersOf(c: Partial<CommandsChannelContext>) {
  const tally = new Map<string, number>();
  for (const t of c.turns || []) if (t.identity) tally.set(t.identity, (tally.get(t.identity) || 0) + 1);
  return [...tally].map(([id, count]) => ({ id, count })).sort((a, b) => b.count - a.count || a.id.localeCompare(b.id)).slice(0, MOST_PEOPLE);
}

function channelView(s: State, on: Handlers, c: Partial<CommandsChannelContext>) {
  const m: Partial<CommandsUserContextMetrics> = c.metrics || {};
  const turns = c.turns || [];
  const repos = m.repos || [];
  const people = askersOf(c);
  const name = channelName(c);
  return html`${pageHead({
      title: name, back,
      note: c.public ? 'A public channel: everyone can read what was asked in it.' : 'Not a public channel: this page is shown to state viewers only.',
      actions: c.id ? outLink(SLACK_CHANNEL + encodeURIComponent(c.id), 'Open in Slack') : undefined,
    })}
    <section aria-labelledby="about-title">
      ${sectionHead('What arbetern remembers of this channel', null, { id: 'about-title' })}
      <div class="split-columns memory-top">
        <div class="wide">${writtenProse({
          summary: c.summary, at: c.summary_at, stale: !!(c.summary_for && c.fingerprint && c.summary_for !== c.fingerprint), from: 'what was asked here',
          missing: c.label ? 'No summary is written yet. The planner writes one in the background, the busiest channels first; a deployment without a planner has none.' : c.note || 'No summary is written yet.',
        })}</div>
        <div>${facts([...countFacts(m, c.askers), ['Updated', ago(c.updated)]])}</div>
      </div>
    </section>
    ${people.length || repos.length ? html`<div class="split-columns memory-counts">
      ${people.length ? html`<section aria-labelledby="people-title">
        ${sectionHead('Who asks here', 'requests of each person', { id: 'people-title', sub: true })}
        ${rankBars({ label: 'Requests of each person in this channel', rows: people, name: p => asker(p.id, s.names.get(p.id)), value: p => p.count })}
      </section>` : nothing}
      ${repos.length ? html`<section aria-labelledby="repos-title">
        ${sectionHead('Repositories', 'requests that named each', { id: 'repos-title', sub: true })}
        ${rankBars({ label: 'Requests that named each repository', rows: repos, name: r => r.name, value: r => r.count })}
      </section>` : nothing}
    </div>` : nothing}
    <section aria-labelledby="asked-title">
      ${sectionHead('What was asked here', null, { id: 'asked-title' })}
      ${turns.length ? turnsList({
        turns, state: s, on,
        words: { noun: 'request', search: 'Search the requests', searched: 'was' },
        who: t => asker(t.identity, s.names.get(t.identity || '')),
      }) : none('No request asked here is remembered.')}
    </section>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { channel: null, error: null, names: new Map(), query: '', open: new Set() };
    const address = to('/api/context/channels/{id}', { id: ctx.params.id || '' });

    function draw() {
      const c = s.channel;
      if (c) ctx.title(channelName(c));
      ctx.render(html`<main class="page">${c ? channelView(s, on, c) : s.error ? refusedView(s.error, on) : html`${pageHead({ title: 'Channel', back })}${loading('the channel', 5)}`}</main>`);
    }

    const load = (revalidate = false) => api.swr(address, r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) s.channel = r.data || {};
      draw();
    }, { revalidate });

    const nameThem = (d: Partial<ContextAnswer> | undefined) => {
      s.names = new Map((d?.people || []).map((p): [string, string] => [p.id, p.name || '']));
    };
    const loadNames = () => api.swr('/api/context', r => {
      if (!ctx.alive() || r.error) return;
      nameThem(r.data);
      draw();
    });

    const on: Handlers = {
      retry: () => load(true),
      query: value => { s.query = value; draw() },
      clearQuery: () => { s.query = ''; draw() },
      toggle: id => { if (!s.open.delete(id)) s.open.add(id); draw() },
    };

    draw();
    return Promise.all([load(), loadNames()]);
  },
};
