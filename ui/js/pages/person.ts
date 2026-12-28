import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { CommandsPersonFacts, CommandsUserContextMetrics, CommandsUserContextProfile } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { fmtBytes } from '../format.js';
import { pageHead, sectionHead, facts, outLink } from '../parts/layout.js';
import { loading, couldNotLoad, none, message } from '../parts/states.js';
import { rankBars } from '../parts/figures.js';
import { turnsList, writtenProse } from '../parts/memory.js';
import type { TurnsHandlers, TurnsState } from '../parts/memory.js';
import { PROFILES, asker, channelPath, countFacts } from './context/model.js';

const SLACK_CHANNEL = 'https://slack.com/app_redirect?channel=';

interface State extends TurnsState {
  profile: Partial<CommandsUserContextProfile> | null;
  error: ApiError | null;
}

interface Handlers extends TurnsHandlers {
  retry: () => void;
}

const back = { href: PROFILES, label: 'Context' };

function refusedView(err: ApiError, on: Handlers) {
  if (err.status === 403) {
    return html`${pageHead({ title: 'Profile', back })}${message({
      kind: 'lock', title: 'This profile is not yours to open',
      note: 'What arbetern remembers of a person is shown to that person and to state viewers. An access admin grants that role in the access policy.',
      action: html`<a class="button" href="/ui/profile">Open your own profile</a>`,
    })}`;
  }
  if (err.status === 404) {
    return html`${pageHead({ title: 'Profile', back })}${message({
      kind: 'find', title: 'Nothing is remembered of this person',
      note: 'They have asked arbetern nothing, or what they asked is no longer kept.',
      action: html`<a class="button" href=${PROFILES}>Everyone arbetern remembers</a>`,
    })}`;
  }
  return html`${pageHead({ title: 'Profile', back })}${couldNotLoad({ title: 'The profile could not be read', error: err, note: 'Nothing was lost.', retry: on.retry })}`;
}

const subjectOf = (id: string, p: Partial<CommandsUserContextProfile>) => asker(id, p.person?.name);

function profileView(s: State, on: Handlers, id: string, p: Partial<CommandsUserContextProfile>) {
  const m: Partial<CommandsUserContextMetrics> = p.metrics || {};
  const who: CommandsPersonFacts = p.person || {};
  const turns = p.turns || [];
  const repos = m.repos || [];
  const channels = (m.channels || []).map(c => ({
    count: c.count,
    name: c.label ? (channelPath(c.name) ? html`<a href=${channelPath(c.name)}>${c.label}</a>` : c.label) : outLink(SLACK_CHANNEL + encodeURIComponent(c.name), 'A channel arbetern cannot name'),
    note: c.label ? '' : c.note || 'This channel has no name yet.',
  }));
  const places = new Map((m.channels || []).filter(c => c.label).map((c): [string, string | undefined] => [c.name, c.label]));
  const stale = !!(p.summary && p.summary_for && p.fingerprint && p.summary_for !== p.fingerprint);
  return html`${pageHead({ title: subjectOf(id, p), back, note: [who.title, who.timezone].filter(Boolean).join(', ') || undefined })}
    <section aria-labelledby="about-title">
      ${sectionHead('What arbetern remembers of this person', null, { id: 'about-title' })}
      <div class="split-columns memory-top">
        <div class="wide">${writtenProse({
          summary: p.summary, at: p.summary_at, stale, from: 'their requests',
          missing: 'No profile is written yet. The planner writes one from their requests in the background; a deployment without a planner has none.',
        })}</div>
        <div>${facts([...countFacts(m, undefined), ['Stored', fmtBytes(p.bytes)]])}</div>
      </div>
    </section>
    ${channels.length || repos.length ? html`<div class="split-columns memory-counts">
      ${channels.length ? html`<section aria-labelledby="channels-title">
        ${sectionHead('Channels', 'requests asked in each', { id: 'channels-title', sub: true })}
        ${rankBars({ label: 'Requests in each Slack channel', rows: channels, name: c => c.name, note: c => c.note, value: c => c.count })}
      </section>` : nothing}
      ${repos.length ? html`<section aria-labelledby="repos-title">
        ${sectionHead('Repositories', 'requests that named each', { id: 'repos-title', sub: true })}
        ${rankBars({ label: 'Requests that named each repository', rows: repos, name: r => r.name, value: r => r.count })}
      </section>` : nothing}
    </div>` : nothing}
    <section aria-labelledby="asked-title">
      ${sectionHead('What they asked', null, { id: 'asked-title' })}
      ${turns.length ? turnsList({
        turns, state: s, on,
        words: { noun: 'request', search: 'Search the requests', searched: 'was', asked: 'They asked' },
        where: t => (t.channel ? places.get(t.channel) || 'Slack' : 'Console'),
      }) : none('No request of theirs is remembered.')}
    </section>`;
}

export default {
  mount(ctx: PageContext) {
    const id = ctx.params.id || '';
    const s: State = { profile: null, error: null, query: '', open: new Set() };
    const address = to('/api/context/people/{id}', { id });

    function draw() {
      const p = s.profile;
      ctx.render(html`<main class="page">${p ? profileView(s, on, id, p) : s.error ? refusedView(s.error, on) : html`${pageHead({ title: 'Profile', back })}${loading('the profile', 5)}`}</main>`);
    }

    const load = (revalidate = false) => api.swr(address, r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) {
        s.profile = r.data || {};
        if (s.profile.person?.name) ctx.title(s.profile.person.name);
      }
      draw();
    }, { revalidate });

    const on: Handlers = {
      retry: () => load(true),
      query: value => { s.query = value; draw() },
      clearQuery: () => { s.query = ''; draw() },
      toggle: turn => { if (!s.open.delete(turn)) s.open.add(turn); draw() },
    };

    draw();
    return load();
  },
};
