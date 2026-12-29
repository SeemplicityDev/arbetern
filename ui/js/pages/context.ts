import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { CommandsContextChannel, CommandsContextRepository, CommandsOrganizationAbout, CommandsUserContextMetrics, ContextAnswer, ContextPerson, ContextRequestsAnswer } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { hasRole } from '../state.js';
import { fmtInt, millisOf, plural } from '../format.js';
import { finder, hasWords } from '../lib/search.js';
import { openSheet } from '../lib/sheet.js';
import { toast } from '../lib/toast.js';
import { pageHead, sectionHead, facts, tabs, tag, outLink } from '../parts/layout.js';
import { table, nextSort, sortRows } from '../parts/table.js';
import type { Sort } from '../parts/table.js';
import { search, textArea, textOf } from '../parts/fields.js';
import { loading, couldNotLoad, noMatch, firstUse, none, message } from '../parts/states.js';
import { status } from '../parts/marks.js';
import { face, ago, person } from '../parts/people.js';
import { rankBars } from '../parts/figures.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { paragraphs, turnsHandlers, turnsList, writtenProse } from '../parts/memory.js';
import type { TurnsHandlers, TurnsState } from '../parts/memory.js';
import { CONTEXT, CHANNELS, PROFILES, REQUESTS, OWN_PROFILE, asker, channelName, channelPath, closed, countFacts, personPath, placeOf } from './context/model.js';

const MOST_PLACES = 8;
const CLOSED_PROFILE = 'Only state viewers open another person’s profile';
const GITHUB = 'https://github.com/';

/** What is remembered, as far as the server has said. */
type Remembered = Partial<ContextAnswer>;

interface ListState {
  query: string;
  sort: Sort | null;
}

interface State {
  data: Remembered | null;
  error: ApiError | null;
  asked: Partial<ContextRequestsAnswer> | null;
  askedError: ApiError | null;
  channels: ListState;
  people: ListState;
  repos: ListState;
  requests: TurnsState;
}

interface ListHandlers {
  search: (value: string) => void;
  sort: (key: string) => void;
  clear: () => void;
}

interface Handlers {
  retry: () => void;
  retryAsked: () => void;
  writeAbout: () => void;
  removeAbout: () => void;
  channels: ListHandlers;
  people: ListHandlers;
  repos: ListHandlers;
  requests: TurnsHandlers;
}

interface Place {
  name: unknown;
  value: number;
  note?: string;
}

const KINDS = {
  organization: { name: 'Organization', href: CONTEXT },
  channel: { name: 'Channel', href: CHANNELS },
  profile: { name: 'Profile', href: PROFILES },
  request: { name: 'Request', href: REQUESTS },
};

type Kind = keyof typeof KINDS;

const isKind = (key: string | null): key is Kind => key !== null && Object.hasOwn(KINDS, key);

const findChannel = finder<CommandsContextChannel>([{ text: channelName }, { text: c => c.note, weight: 0.4 }]);
const findPerson = finder<ContextPerson>([{ text: p => p.name }, { text: p => p.title, weight: 0.6 }]);
const findRepo = finder<CommandsContextRepository>([{ text: r => r.name }, { text: r => r.language, weight: 0.6 }, { text: r => r.description, weight: 0.4 }]);

const channelLink = (c: CommandsContextChannel) => (channelPath(c.id) ? html`<a href=${channelPath(c.id)}>${channelName(c)}</a>` : channelName(c));
const writtenMark = (written: boolean) => (written ? status('done', 'Written') : html`<span class="dim">Not yet</span>`);

function placeRows(d: Remembered): Place[] {
  const places = d.organization?.places;
  const named = (d.channels || []).slice(0, MOST_PLACES);
  const rest = (places?.public || 0) + (places?.private || 0) - named.reduce((n, c) => n + c.turns, 0);
  return [
    ...named.map(c => ({ name: channelLink(c), value: c.turns, note: c.public ? '' : 'Not a public channel' })),
    { name: 'Other channels', value: rest },
    { name: 'Direct messages', value: places?.direct || 0 },
    { name: 'The console', value: places?.console || 0 },
  ].filter(row => row.value > 0);
}

// What an access admin wrote about the organization, which every session is told, with the controls of an access admin.
function aboutView(about: CommandsOrganizationAbout | undefined, on: Handlers, confirm: Confirmer) {
  const admin = hasRole('access_admin');
  if (!about) {
    return html`<div class="told">
      <p class="small dim">${admin
        ? 'Sessions are told nothing about the organization yet. Write what it is, and every new session is told what you wrote.'
        : 'Sessions are told about the organization what an access admin writes here. Nobody has written it yet.'}</p>
      ${admin ? html`<div class="actions"><button type="button" class="button" @click=${on.writeAbout}>Write what the organization is</button></div>` : nothing}
    </div>`;
  }
  return html`${paragraphs(about.text)}
    <p class="small dim memory-written">Written by ${person(about.edited_by, about.editor_name || 'an access admin')} ${ago(about.edited_at)}. Every session is told this.</p>
    ${admin ? (confirm.isOpen('about') ? confirm.view('about') : html`<div class="actions told-actions">
      <button type="button" class="button" @click=${on.writeAbout}>Edit</button>
      <button type="button" class="button danger" @click=${on.removeAbout}>Remove</button>
    </div>`) : nothing}`;
}

function withAbout(d: Remembered, on: Handlers, confirm: Confirmer, below: unknown) {
  return d.organization?.about || hasRole('access_admin')
    ? html`<section class="early" aria-label="About the organization">${aboutView(d.organization?.about, on, confirm)}</section>${below}`
    : below;
}

function repositoriesView(d: Remembered, s: State, on: Handlers) {
  const all = d.organization?.repositories || [];
  if (!all.length) return nothing;
  const searching = hasWords(s.repos.query);
  const rows = sortRows(findRepo(all, s.repos.query), s.repos.sort, {
    name: r => r.name.toLowerCase(), language: r => (r.language || '').toLowerCase(), pushed: r => millisOf(r.pushed_at), turns: r => r.turns,
  });
  return html`<section class="repositories" aria-labelledby="repositories-title">
    ${sectionHead('The organization’s repositories', 'those arbetern reaches on GitHub, with the requests in public channels that named each', { id: 'repositories-title' })}
    <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${search({ label: 'Find a repository, by its name, language or description', placeholder: 'Find a repository', value: s.repos.query, onInput: on.repos.search })}
      <p class="count small dim" aria-live="polite">${searching ? `${rows.length} of ${all.length}` : plural(all.length, 'repository', 'repositories')}</p>
    </form>
    ${rows.length ? table({
      label: 'Repositories of the organization', rows, key: r => r.name, sort: s.repos.sort, onSort: on.repos.sort,
      columns: [
        { name: 'Repository', head: true, sort: 'name', width: '26%', cell: r => outLink(GITHUB + r.name, r.name) },
        { name: 'What it is', width: '36%', cell: r => r.description || html`<span class="dim">No description on GitHub</span>` },
        { name: 'Language', sort: 'language', width: '12%', cell: r => r.language || html`<span class="dim">Not known</span>` },
        { name: 'Last push', sort: 'pushed', width: '13%', cell: r => ago(r.pushed_at, 'Not recorded') },
        { name: 'Requests', sort: 'turns', num: true, width: '13%', cell: r => fmtInt(r.turns) },
      ],
    }) : noMatch({ title: 'No repository matches', note: 'Try another word.', clear: on.repos.clear, clearLabel: 'Clear the search' })}
  </section>`;
}

function organizationView(d: Remembered, s: State, on: Handlers, confirm: Confirmer) {
  const o = d.organization;
  const m: Partial<CommandsUserContextMetrics> = o?.metrics || {};
  const listed = (o?.repositories || []).length > 0;
  if (!m.turns && !o?.about && !listed) {
    return withAbout(d, on, confirm, firstUse({
      title: 'Nothing is remembered yet',
      note: 'Ask arbetern something in Slack or in a session. What it remembers of everyone is put together here within the hour.',
      action: html`<a class="button" href="/ui/sessions">Go to sessions</a>`,
    }));
  }
  const places = placeRows(d);
  const repos = m.repos || [];
  const from = listed ? 'the organization’s repositories and what was asked in public channels' : 'what was asked in public channels';
  return html`<section aria-labelledby="org-title">
      ${sectionHead('What arbetern remembers of the organization', null, { id: 'org-title' })}
      <div class="split-columns memory-top">
        <div class="wide">
          ${aboutView(o?.about, on, confirm)}
          ${o?.about ? sectionHead('What arbetern wrote itself', null, { id: 'own-title', sub: true }) : nothing}
          ${writtenProse({
            summary: o?.summary, at: o?.summary_at, stale: o?.stale, from,
            missing: `No summary is written yet. The planner writes one in the background from ${from}; a deployment without a planner has none.`,
          })}
        </div>
        <div>${facts([
          ...countFacts(m, o?.askers),
          ['Kept', d.retention_days ? `${plural(d.retention_days, 'day')} after a person’s last request` : ''],
          ['Updated', ago(o?.updated)],
        ])}</div>
      </div>
    </section>
    ${places.length || repos.length ? html`<div class="split-columns memory-counts">
      ${places.length ? html`<section aria-labelledby="places-title">
        ${sectionHead('Where it is asked', 'requests in each place', { id: 'places-title', sub: true })}
        ${rankBars({ label: 'Requests asked in each place', rows: places, name: p => p.name, note: p => p.note, value: p => p.value })}
      </section>` : nothing}
      ${repos.length ? html`<section aria-labelledby="repos-title">
        ${sectionHead('Repositories asked about', 'requests in public channels that named each', { id: 'repos-title', sub: true })}
        ${rankBars({ label: 'Requests in public channels that named each repository', rows: repos, name: r => r.name, value: r => r.count })}
      </section>` : nothing}
    </div>` : nothing}
    ${repositoriesView(d, s, on)}`;
}

function openAboutForm(d: Remembered, onSaved: (about: CommandsOrganizationAbout) => void) {
  const o = d.organization;
  const most = d.about_max || 0;
  openSheet({
    title: 'About the organization',
    note: 'Every new session is told what you save here.',
    saveLabel: 'Save',
    wide: true,
    page: 'context',
    view: () => html`<p class="small">Write what holds for every session: what the organization builds, its products and teams, and the names it uses for them. Everyone who uses arbetern can read it, so leave out secrets.</p>
      ${textArea({
        name: 'text', label: 'What the organization is', value: o?.about?.text || o?.summary || '', rows: 16, maxlength: most || undefined, required: true,
        hint: `${most ? `Up to ${fmtInt(most)} characters. ` : ''}${!o?.about && o?.summary ? 'It starts from what arbetern wrote itself: correct it and add what it could not know.' : 'Plain text; a line break stays a line break.'}`,
      })}`,
    async save(values) {
      const text = textOf(values, 'text');
      if (!text) throw new Error('Write what the organization is.');
      const saved = await api.put('/api/context/organization', { text, replaces: o?.about?.edited_at });
      return () => onSaved(saved);
    },
  });
}

function channelsView(d: Remembered, s: State, on: Handlers) {
  const all = d.channels || [];
  const hidden = d.hidden_channels || 0;
  const left = hidden ? html`<p class="small dim left-out">${closed('Only state viewers see them')}<span>${plural(hidden, 'channel')} that not everyone can read ${hidden === 1 ? 'is' : 'are'} left out. State viewers see ${hidden === 1 ? 'it' : 'them'}.</span></p>` : nothing;
  if (!all.length) return html`${none('No request asked in a channel is remembered yet.')}${left}`;
  const searching = hasWords(s.channels.query);
  const rows = sortRows(findChannel(all, s.channels.query), s.channels.sort, {
    name: c => channelName(c).toLowerCase(), turns: c => c.turns, people: c => c.askers, last: c => millisOf(c.last_seen),
  });
  return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${search({ label: 'Find a channel, by its name', placeholder: 'Find a channel', value: s.channels.query, onInput: on.channels.search })}
      <p class="count small dim" aria-live="polite">${searching ? `${rows.length} of ${all.length}` : plural(all.length, 'channel')}</p>
    </form>
    ${rows.length ? table({
      label: 'Channels with remembered requests', rows, key: c => c.id, sort: s.channels.sort, onSort: on.channels.sort,
      columns: [
        { name: 'Channel', head: true, sort: 'name', width: '40%', cell: c => html`${channelLink(c)}${c.public ? nothing : html` ${tag('Not public')}`}${c.label ? nothing : html`<div class="dim">${c.note || 'It has no name yet.'}</div>`}` },
        { name: 'Summary', width: '16%', cell: c => writtenMark(c.written) },
        { name: 'Last asked', sort: 'last', width: '18%', cell: c => ago(c.last_seen, 'Not recorded') },
        { name: 'People', sort: 'people', num: true, width: '12%', cell: c => fmtInt(c.askers) },
        { name: 'Requests', sort: 'turns', num: true, width: '14%', cell: c => fmtInt(c.turns) },
      ],
    }) : noMatch({ title: 'No channel matches', note: 'Try another word.', clear: on.channels.clear, clearLabel: 'Clear the search' })}
    ${left}`;
}

function personCell(p: ContextPerson) {
  const name = asker(p.id, p.name);
  const path = p.you ? OWN_PROFILE : personPath(p.id);
  return html`<span class="who-row">${face(p.id, p.name || 'Someone')}<span>${p.open && path ? html`<a href=${path}>${name}</a>` : name}${p.you ? html` ${tag('You')}` : nothing}</span>${p.open ? nothing : closed(CLOSED_PROFILE)}</span>`;
}

function peopleView(d: Remembered, s: State, on: Handlers) {
  const all = d.people || [];
  if (!all.length) return none('Nobody is remembered yet.');
  const searching = hasWords(s.people.query);
  const rows = sortRows(findPerson(all, s.people.query), s.people.sort, {
    name: p => (p.name || '').toLowerCase(), turns: p => p.turns, last: p => millisOf(p.last_seen),
  });
  return html`<p class="lead small dim">${hasRole('state_viewer')
      ? 'Everyone arbetern remembers. You are a state viewer, so each profile opens for you.'
      : 'Everyone arbetern remembers. A profile opens for the person it is about and for state viewers.'}</p>
    <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${search({ label: 'Find a person, by name or title', placeholder: 'Find a person', value: s.people.query, onInput: on.people.search })}
      <p class="count small dim" aria-live="polite">${searching ? `${rows.length} of ${all.length}` : plural(all.length, 'person', 'people')}</p>
    </form>
    ${rows.length ? table({
      label: 'People arbetern remembers', rows, key: (p, i) => p.id || i, sort: s.people.sort, onSort: on.people.sort,
      columns: [
        { name: 'Person', head: true, sort: 'name', width: '34%', cell: personCell },
        { name: 'Title', width: '22%', cell: p => p.title || html`<span class="dim">Not known</span>` },
        { name: 'Profile', width: '14%', cell: p => writtenMark(p.written) },
        { name: 'Last asked', sort: 'last', width: '16%', cell: p => ago(p.last_seen, 'Not recorded') },
        { name: 'Requests', sort: 'turns', num: true, width: '14%', cell: p => fmtInt(p.turns) },
      ],
    }) : noMatch({ title: 'No person matches', note: 'Try another word.', clear: on.people.clear, clearLabel: 'Clear the search' })}`;
}

function requestsView(d: Remembered, s: State, on: Handlers) {
  if (!s.asked) {
    return s.askedError
      ? couldNotLoad({ title: 'The requests could not be read', error: s.askedError, note: 'Nothing was lost.', retry: on.retryAsked })
      : loading('the remembered requests', 5);
  }
  const turns = s.asked.requests || [];
  const lead = s.asked.whole
    ? 'The newest requests arbetern remembers, of everyone. You see them all because you are a state viewer.'
    : 'The newest requests arbetern remembers: your own, and those asked in public channels. State viewers see them all.';
  if (!turns.length) return html`<p class="lead small dim">${lead}</p>${none('No request is remembered yet.')}`;
  const names = new Map((d.people || []).map((p): [string, string] => [p.id, p.name || '']));
  const labels = new Map((d.channels || []).map((c): [string, string] => [c.id, channelName(c)]));
  return html`<p class="lead small dim">${lead}</p>
    ${turnsList({
      turns, state: s.requests, on: on.requests,
      words: { noun: 'request', search: 'Search the requests', searched: 'was' },
      who: t => asker(t.identity, names.get(t.identity || '')),
      where: t => placeOf(t, labels),
    })}`;
}

function bodyView(kind: Kind, s: State, on: Handlers, confirm: Confirmer) {
  const d = s.data;
  if (!d) {
    return s.error
      ? couldNotLoad({ title: 'What arbetern remembers could not be read', error: s.error, note: 'Nothing was lost, and sessions are not affected.', retry: on.retry })
      : loading('what arbetern remembers', 5);
  }
  if (!d.built) {
    const waiting = message({
      kind: 'clock', title: 'Nothing is put together yet',
      note: 'arbetern counts what it remembers when it starts, and then once an hour. This page fills in after the first count.',
    });
    return kind === 'organization' ? withAbout(d, on, confirm, waiting) : waiting;
  }
  if (kind === 'channel') return channelsView(d, s, on);
  if (kind === 'profile') return peopleView(d, s, on);
  if (kind === 'request') return requestsView(d, s, on);
  return organizationView(d, s, on, confirm);
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      data: null, error: null, asked: null, askedError: null,
      channels: { query: '', sort: null }, people: { query: '', sort: null }, repos: { query: '', sort: null }, requests: { query: '', open: new Set() },
    };
    const confirm = confirmer(() => draw());
    const kindNow = (): Kind => {
      const key = ctx.query.get('tab');
      return isKind(key) ? key : 'organization';
    };

    function draw() {
      const kind = kindNow();
      const d = s.data;
      const counts: Record<Kind, number | undefined> = {
        organization: undefined,
        channel: d?.built ? (d.channels || []).length : undefined,
        profile: d?.built ? (d.people || []).length : undefined,
        request: s.asked ? (s.asked.requests || []).length : undefined,
      };
      ctx.title(`Context, ${KINDS[kind].name.toLowerCase()}`);
      ctx.render(html`<main class="page">
        ${pageHead({ title: 'Context', note: 'What arbetern remembers of the organization, of each channel, of each person and of what was asked. Read-only, but for what an access admin writes about the organization.' })}
        ${tabs('Kinds of context', Object.entries(KINDS).map(([key, k]) => ({ href: k.href, name: k.name, count: isKind(key) && counts[key] !== undefined ? fmtInt(counts[key]) : undefined })), KINDS[kind].href)}
        ${bodyView(kind, s, on, confirm)}
      </main>`);
    }

    const load = (revalidate = false) => api.swr('/api/context', r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) s.data = r.data || {};
      draw();
    }, { revalidate });

    const loadAsked = (revalidate = false) => api.swr('/api/context/requests', r => {
      if (!ctx.alive()) return;
      s.askedError = r.error || null;
      if (!r.error) s.asked = r.data || {};
      draw();
    }, { revalidate });

    const list = (state: ListState): ListHandlers => ({
      search: value => { state.query = value; draw() },
      sort: key => { state.sort = nextSort(state.sort, key); draw() },
      clear: () => { state.query = ''; draw() },
    });

    const setAbout = (about: CommandsOrganizationAbout | undefined) => {
      if (!s.data) return;
      const o = s.data.organization;
      // Marked here, not re-read: a replica that has not seen the change yet would answer with the text before it.
      s.data = { ...s.data, organization: o && { ...o, about, stale: Boolean(o.summary) } };
      draw();
    };

    const on: Handlers = {
      retry: () => load(true),
      retryAsked: () => loadAsked(true),
      writeAbout: () => {
        if (s.data) {
          openAboutForm(s.data, about => {
            setAbout(about);
            toast('Saved. New sessions are told it within a minute.');
          });
        }
      },
      removeAbout: () => confirm.ask('about', {
        title: 'Remove what sessions are told about the organization?',
        note: 'New sessions are told nothing about the organization until an access admin writes it again. What arbetern wrote itself is written again without this text.',
        yes: 'Remove it',
        failed: 'The text was not removed.',
        run: async () => {
          const about = s.data?.organization?.about;
          if (!about) return;
          await api.del(api.to('/api/context/organization', { replaces: about.edited_at }));
          if (!ctx.alive()) return;
          setAbout(undefined);
          toast('Removed. New sessions are told nothing about the organization.');
        },
      }),
      channels: list(s.channels),
      people: list(s.people),
      repos: list(s.repos),
      requests: turnsHandlers(s.requests, draw),
    };

    const route = () => {
      draw();
      return kindNow() === 'request' && !s.asked ? loadAsked() : undefined;
    };

    ctx.onRoute(route);
    draw();
    return Promise.all([load(), route()]);
  },
};
