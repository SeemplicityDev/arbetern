import { html, nothing, live } from '../view.js';
import * as api from '../api.js';
import type { Address, Answer, PathOf } from '../api.js';
import type { SessionsState } from '../api.gen.js';
import { state } from '../state.js';
import { GUIDE_PATH, safeId, sessionPath } from '../format.js';
import { finder, hasWords } from '../lib/search.js';
import { fieldError } from '../parts/states.js';
import { shownMenu, PROFILE_LINKS } from './menu.js';

const MOST_HITS = 7;
const SESSION_WORDS: Record<SessionsState, string> = { starting: 'Starting', live: 'Open', done: 'Ended', failed: 'Failed' };

/** Somewhere a person can jump to: a page, or one session, workflow, dashboard, project or skill. */
export interface Place {
  kind: string;
  name: string;
  note: string;
  href: string;
}

/** What the find panel draws from. */
export interface FindState {
  query: string;
  hits: Place[];
  starting: boolean;
  error: string;
  places: Place[];
}

export interface FindHandlers {
  closeFind: () => void;
  findInput: (event: Event) => void;
  findStart: (event: Event) => void;
  findKey: (event: KeyboardEvent) => void;
}

interface Source {
  url: string;
  wanted?: () => boolean;
  load: (found: (places: Place[]) => void) => Promise<void>;
}

function pagePlaces(): Place[] {
  const pages = shownMenu().flatMap(g => g.items).map(i => ({ kind: 'Page', name: i.name, note: '', href: i.href }));
  const more = [
    ...PROFILE_LINKS.map(l => ({ kind: 'Page', name: l.name, note: '', href: l.href })),
    { kind: 'Page', name: 'Cost', note: 'Usage', href: '/ui/billing' },
    { kind: 'Page', name: 'Performance', note: 'Usage', href: '/ui/performance' },
    { kind: 'Page', name: 'Git', note: 'Usage', href: '/ui/git' },
    { kind: 'Page', name: 'Connectors', note: 'Connections', href: '/ui/mcp' },
    { kind: 'Page', name: 'Design guide', note: '', href: GUIDE_PATH },
  ];
  return [...pages, ...more];
}

const itemPlace = (kind: string, word: string) => (item: { id: string; name: string; label: string }): Place => ({
  kind, name: item.name || item.id, note: item.label || '', href: safeId(item.label) && safeId(item.id) ? `/ui/${item.label}/${word}/${item.id}` : '',
});

const listed = <P extends PathOf<'GET'>>(url: Address<'GET', P>, places: (data: NonNullable<Answer<'GET', P>>) => Place[], wanted?: () => boolean): Source => ({
  url,
  wanted,
  load: found => api.swr(url, r => { if (!r.error && r.data) found(places(r.data)) }),
});

// Each list is one the pages keep in the cache anyway; one that cannot be read leaves its places out.
const SOURCES = [
  listed('/api/sessions', d => [...(d.sessions || []), ...(d.shared || [])].map(s => ({
    kind: 'Session', name: s.title || 'Untitled session', note: SESSION_WORDS[s.state] || '', href: sessionPath(s.id),
  }))),
  listed('/api/workflows', d => d.map(itemPlace('Workflow', 'workflow'))),
  listed('/api/dashboards', d => d.map(itemPlace('Dashboard', 'dashboard'))),
  listed('/api/projects', d => d.map(p => ({
    kind: 'Project', name: p.name || p.id, note: '', href: safeId(p.id) ? `/ui/project/${p.id}` : '',
  })), () => state.settings.projects === true),
  listed('/api/skills', d => d.filter(s => safeId(s.id)).map(s => ({ kind: 'Skill', name: s.name || s.id, note: '', href: `/ui/skill/${s.id}` }))),
];

/** Asks for the places a person can jump to; found is called as each list arrives. */
export function loadPlaces(found: (places: Place[]) => void) {
  const lists = new Map([['pages', pagePlaces()]]);
  const tell = () => found([...lists.values()].flat().filter(p => p.href));
  tell();
  for (const { url, wanted, load } of SOURCES) {
    if (wanted && !wanted()) continue;
    load(places => {
      lists.set(url, places);
      tell();
    }).catch(() => {});
  }
}

const find = finder<Place>([{ text: p => p.name }, { text: p => [p.kind, p.note], weight: 0.5 }]);

/** The places a query finds, best first; without one, the sessions. */
export function hitsFor(places: Place[], query: string) {
  const found = hasWords(query) ? find(places, query) : places.filter(p => p.kind === 'Session');
  return found.slice(0, MOST_HITS);
}

/** The panel that opens beside the menu: one box that starts a session or finds a place. */
export function findPanel(find: FindState, on: FindHandlers) {
  const query = find.query.trim();
  return html`<div class="find-inner" @keydown=${on.findKey}>
    <div class="find-bar">
      <label class="visually-hidden" for="find-input">Ask arbetern, or find a session, workflow, dashboard or page</label>
      <input id="find-input" type="text" autocomplete="off" spellcheck="false" maxlength="60000" placeholder="Ask, or type a name" aria-describedby=${find.error ? 'find-error' : nothing}
        .value=${live(find.query)} @input=${on.findInput}>
      <button type="button" id="find-close" @click=${on.closeFind}>Close</button>
    </div>
    <a class="find-hit first" id="find-start" href="/ui/sessions" aria-busy=${find.starting ? 'true' : nothing} @click=${on.findStart}>
      <span class="find-name">${find.starting ? 'Starting the session' : query ? `Start a session: “${query}”` : 'Start a session'}</span><span class="find-note">Enter</span>
    </a>
    ${fieldError(find.error, 'find-error')}
    <ul id="find-hits">${find.hits.map(p => html`<li><a class="find-hit" href=${p.href} @click=${on.closeFind}>
      <span class="find-kind">${p.kind}</span><span class="find-name">${p.name}</span><span class="find-note">${p.note}</span>
    </a></li>`)}</ul>
    ${query && !find.hits.length ? html`<p class="find-empty">Nothing here has that name. You can still start a session with it.</p>` : nothing}
  </div>`;
}
