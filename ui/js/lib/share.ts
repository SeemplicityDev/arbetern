import * as api from '../api.js';
import { to } from '../api.js';
import type { AccessGrant, DirectoryAnswer, DirectoryGroup, DirectoryPerson, ShareView } from '../api.gen.js';
import { valueOf } from '../dom.js';
import { html, nothing, repeat, live } from '../view.js';
import { sessionPath, plural, debounce, errorText } from '../format.js';
import { openSheet } from './sheet.js';
import { toast } from './toast.js';
import { copyText, inDesktop } from './desktop.js';
import { icon } from '../parts/icons.js';
import { face } from '../parts/people.js';
import { select, changedFields } from '../parts/fields.js';
import { sectionHead } from '../parts/layout.js';
import { none } from '../parts/states.js';
import { subjectId } from './people.js';

const MAX_SHARE = 20;
const SEARCH_WAIT_MS = 250;
const ROLES = [['collaborator', 'Can send requests'], ['viewer', 'Can watch']];

/** A row of the sheet: an entry as the server stores it, or one just added, which also holds what the directory said of it. */
interface Entry extends ShareView {
  email?: string;
  members?: number;
}

/** A person or a Slack group the directory found. Each lacks what only the other kind has. */
type Hit = (DirectoryPerson & Partial<DirectoryGroup>) | (DirectoryGroup & Partial<DirectoryPerson>);

interface State {
  entries: Entry[];
  found: { people: DirectoryPerson[]; groups: DirectoryGroup[] };
  /** What the search says in place of hits. */
  said: string;
  query: string;
  /** Counts the searches, so that a late answer is dropped. */
  seq: number;
}

interface Handlers {
  typing: (event: Event) => void;
  key: (event: KeyboardEvent) => void;
  add: (hit: Hit, group: boolean) => void;
  role: (entry: Entry, role: string) => void;
  remove: (entry: Entry) => void;
  copy: () => Promise<void>;
}

export const isGroup = (subject: unknown) => String(subject || '').startsWith('group:');

/** What an access grant lacks, in the server's own form: "datadog (read), github (write)". */
export function missingText(m: AccessGrant | null | undefined) {
  return [...((m && m.read) || []).map(i => `${i} (read)`), ...((m && m.write) || []).map(i => `${i} (write)`)].join(', ');
}

/** The address a session is opened at from outside the console. */
export function sessionLink(id: string) {
  return (inDesktop() ? 'https://' + location.host : location.origin) + sessionPath(id);
}

// What a person's own access lets them do in the session, as [whether it needs a second look, the sentence].
function accessNote(e: Entry): [look: boolean, note: string] {
  if (isGroup(e.subject)) {
    return [false, `Slack group${e.members ? ` of ${plural(e.members, 'person', 'people')}` : ''}. Each member's own access decides what they can do.`];
  }
  const used = missingText(e.missing);
  const lacks = used ? `the session has used ${used}, which their access does not include.` : 'their access does not cover what the session has used.';
  switch (e.can) {
    case 'none': return [true, `Cannot open it: ${lacks}`];
    case 'viewer': return [e.role === 'collaborator', `Can watch only: ${lacks}`];
    case 'collaborator': return [false, 'Their access covers everything the session has used.'];
  }
  return [false, e.email ? `${e.email}. Checked against the session when you save.` : 'Checked against the session when you save.'];
}

function entryRow(e: Entry, on: Handlers) {
  const group = isGroup(e.subject);
  const name = e.label || e.subject;
  const [look, note] = accessNote(e);
  return html`<li class="share-row">
    ${face(subjectId(e.subject), name, { group })}
    <div><div class="title">${name}</div><div class="small ${look ? 'share-look' : 'dim'}">${look ? icon('alert', { size: 16 }) : nothing}<span>${note}</span></div></div>
    ${select({ label: `What ${name} can do`, value: e.role, options: ROLES, onChange: role => on.role(e, role) })}
    <button type="button" class="button small" aria-label="Remove ${name}" @click=${() => on.remove(e)}>Remove</button>
  </li>`;
}

function foundRow(r: Hit, group: boolean, st: State, on: Handlers) {
  const added = st.entries.some(e => e.subject === r.subject);
  const name = group ? (r.handle ? '@' + r.handle : r.name) : r.name || r.email || r.subject;
  const sub = group ? `${r.handle && r.name ? r.name + ', ' : ''}Slack group of ${plural(r.members, 'person', 'people')}` : r.email || '';
  return html`<li class="share-row">
    ${face(subjectId(r.subject), name, { group })}
    <div><div class="title">${name}</div><div class="small dim">${sub}</div></div>
    <button type="button" class="button small" ?disabled=${added} @click=${() => on.add(r, group)}>${added ? 'Added' : group ? 'Add to watch' : 'Add'}</button>
  </li>`;
}

function shareView(st: State, on: Handlers, link: string) {
  const { people, groups } = st.found;
  return html`<div class="form-row">
    <label class="field-label" for="share-find">Add people or Slack groups</label>
    <input class="field" id="share-find" type="search" autocomplete="off" spellcheck="false" placeholder="A name, an email address or a Slack group"
      aria-controls="share-found" .value=${live(st.query)} @input=${on.typing} @keydown=${on.key}>
    <div id="share-found" aria-live="polite">
      ${st.said ? html`<p class="none dim small">${st.said}</p>` : nothing}
      ${people.length || groups.length ? html`<ul>${people.map(p => foundRow(p, false, st, on))}${groups.map(g => foundRow(g, true, st, on))}</ul>` : nothing}
    </div>
  </div>
  <section class="form-section">
    ${sectionHead('Shared with', `${st.entries.length} of ${MAX_SHARE}`, { sub: true })}
    ${st.entries.length ? html`<ul>${repeat(st.entries, e => e.subject, e => entryRow(e, on))}</ul>` : none('Nobody yet. Only you and state viewers see this session.')}
    <p class="field-hint small dim">A request someone else sends runs for them: their access is checked on every call, and a write waits for their own approval. Nothing reaches further than you may.</p>
  </section>
  <section class="form-section">
    ${sectionHead('Link', null, { sub: true })}
    <div class="share-link"><span class="code wrap" id="share-link">${link}</span><button type="button" class="button small" @click=${on.copy}>Copy link</button></div>
    <p class="field-hint small dim">The link opens the session only for you and the people above.</p>
  </section>`;
}

/** Opens the sheet that says who a session is shared with; onSaved gets the stored list once the opener has saved it. */
export async function openShare(id: string, onSaved: (share: ShareView[]) => void, alive: () => boolean = () => true) {
  const url = to('/api/sessions/{id}/share', { id });
  const out = await api.get(url);
  if (!alive()) return;
  const wire = (entries: Entry[]) => entries.map(e => ({ subject: e.subject, role: e.role }));
  const before = wire(out.share || []);
  const st: State = { entries: (out.share || []).map(e => ({ ...e })), found: { people: [], groups: [] }, said: '', query: '', seq: 0 };
  const link = sessionLink(id);
  let sheet: ReturnType<typeof openSheet> | null = null;
  const redraw = () => { if (sheet) sheet.redraw() };

  async function find() {
    const q = st.query.trim();
    const seq = ++st.seq;
    st.found = { people: [], groups: [] };
    st.said = q.length < 2 ? '' : 'Searching…';
    redraw();
    if (q.length < 2) return;
    let hits: DirectoryAnswer;
    try {
      hits = await api.get(to('/api/directory', { q }));
    } catch (err) {
      if (sheet && seq === st.seq) { st.said = errorText(err); redraw() }
      return;
    }
    if (!sheet || seq !== st.seq) return;
    st.found = { people: hits.people || [], groups: hits.groups || [] };
    st.said = st.found.people.length || st.found.groups.length ? '' : 'Nobody and no Slack group matches. Try a full email address or a group name.';
    redraw();
  }
  const findSoon = debounce(find, SEARCH_WAIT_MS);

  const on: Handlers = {
    typing(event) {
      st.query = valueOf(event);
      findSoon();
    },
    // Enter in the search box looks for people; it must not save the form around it.
    key(event) {
      if (event.key !== 'Enter') return;
      event.preventDefault();
      find();
    },
    add(hit, group) {
      if (st.entries.some(e => e.subject === hit.subject)) return;
      if (st.entries.length >= MAX_SHARE) {
        st.said = `A session is shared with at most ${MAX_SHARE} people and groups.`;
        redraw();
        return;
      }
      st.entries.push({
        subject: hit.subject,
        role: group ? 'viewer' : 'collaborator',
        label: group ? (hit.handle ? '@' + hit.handle : hit.name) : hit.name || hit.email || hit.subject,
        email: hit.email || '',
        members: hit.members || 0,
      });
      st.found = { people: [], groups: [] };
      st.said = '';
      st.query = '';
      st.seq++;
      redraw();
      const box = document.getElementById('share-find');
      if (box) box.focus();
    },
    role(entry, role) {
      entry.role = role === 'viewer' ? 'viewer' : 'collaborator';
      redraw();
    },
    remove(entry) {
      st.entries = st.entries.filter(e => e !== entry);
      redraw();
    },
    async copy() {
      try {
        await copyText(link);
        toast('The link was copied');
      } catch {
        const shown = document.getElementById('share-link');
        if (shown) getSelection()?.selectAllChildren(shown);
        toast('The link could not be copied. It is selected: copy it with the keyboard.', { alert: true });
      }
    },
  };

  sheet = openSheet({
    title: 'Share this session',
    page: 'session',
    note: 'People you add see it live. Those who can send requests run them with their own access.',
    saveLabel: 'Save sharing',
    view: () => shareView(st, on, link),
    async save() {
      const changed = changedFields({ share: before }, { share: wire(st.entries) });
      if (!changed) return () => toast('Nothing was changed');
      const saved = await api.put(url, changed);
      return () => {
        toast(st.entries.length ? `Shared with ${plural(st.entries.length, 'person or group', 'people and groups')}` : 'The session is no longer shared');
        if (onSaved) onSaved(saved.share || []);
      };
    },
    onClose() { sheet = null },
  });
}
