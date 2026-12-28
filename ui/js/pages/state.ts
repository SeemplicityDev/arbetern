import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { BackendFile, BackendFolderTotal as FolderTotal, BackendListing, BackendObject, BackendSummary, BackendTotals, BackendVectors } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { own } from '../data.js';
import { html, nothing } from '../view.js';
import { hasRole } from '../state.js';
import { fmtBytes, fmtInt, fmtDateTime, plural, debounce, hasTime } from '../format.js';
import { act } from '../lib/toast.js';
import { pageHead, sectionHead, tabs, facts } from '../parts/layout.js';
import { loading, couldNotLoad, message, noMatch, none } from '../parts/states.js';
import { table } from '../parts/table.js';
import { search as searchBox } from '../parts/fields.js';
import { ago } from '../parts/people.js';
import { icon } from '../parts/icons.js';

const PATH = '/ui/backend';
const VECTORS = `${PATH}?tab=vectors`;
const COUNT_POLL_MS = 1500;
const SEARCH_WAIT_MS = 250;
const KIND_WORDS = { json: 'JSON', text: 'Text', binary: 'Binary', large: 'Too large to show' };
const ABOUT = 'Everything arbetern stores: sessions, transcripts, workflows, projects, the access policy. Nothing can be changed here.';

// Slashes stay readable in the address; everything else is encoded.
const inQuery = (value: string) => encodeURIComponent(value).replace(/%2F/g, '/');
const folderPath = (path: string) => (path ? `${PATH}?path=${inQuery(path)}` : PATH);
const objectPath = (key: string) => `${PATH}?key=${inQuery(key)}`;
const folderOf = (key: string) => key.slice(0, key.lastIndexOf('/') + 1);
const lastName = (path: string) => path.split('/').filter(Boolean).pop() || '';
const asFolder = (path: string | null) => {
  const clean = String(path || '').replace(/^\/+/, '');
  return clean && !clean.endsWith('/') ? clean + '/' : clean;
};

const code = (text: string) => html`<span class="code wrap">${text}</span>`;

/** One page of a folder's names. */
interface Page {
  /** The name the page starts after; '' for the first one. */
  after: string;
  folders: string[];
  objects: BackendObject[];
  /** The name the next page starts after; '' when this is the last one. */
  next: string;
  /** Whether the totals of its folders have arrived. */
  counted: boolean;
}

/** An object as the server answered it: neither being read nor failed. */
interface ReadFile extends BackendFile {
  loading?: undefined;
  error?: undefined;
}

type OpenFile = { key: string; loading: true; error?: undefined } | { key: string; error: ApiError; loading?: undefined } | ReadFile;

interface ReadVectors extends BackendVectors {
  error?: undefined;
}

interface State {
  tab: 'objects' | 'vectors';
  path: string;
  /** The folder whose listing was asked for last; null before the first. */
  listed: string | null;
  prefix: string;
  find: string;
  long: boolean;
  /** Counts the listings asked for, so a late answer to an earlier one is dropped. */
  seq: number;
  /** A round of totals is on its way. */
  asking: boolean;
  pages: Page[];
  totals: Map<string, FolderTotal>;
  error: ApiError | null;
  /** The key of the open object, or '' for a folder. */
  key: string;
  file: OpenFile | null;
  summary: BackendSummary | null;
  vectors: ReadVectors | { error: ApiError } | null;
}

interface Handlers {
  find: (value: string) => void;
  clear: () => void;
  relist: () => void;
  reread: () => void;
  more: () => Promise<void>;
}

export default {
  mount(ctx: PageContext) {
    if (!hasRole('state_viewer')) {
      ctx.render(html`<main class="page">
        ${pageHead({ title: 'Stored state' })}
        ${message({
          kind: 'lock',
          title: 'This page is for state viewers',
          note: html`You do not hold that role, so nothing was asked of the server. An access admin grants roles in the access policy; yours are listed on your <a href="/ui/profile">profile</a>.`,
        })}
      </main>`);
      return undefined;
    }

    // path is the open folder. prefix is what is listed: path, or path and the start of a name when the folder is long,
    // which is when it takes more than one page and only the server can search it.
    const s: State = {
      tab: 'objects', path: '', listed: null, prefix: '', find: '', long: false, seq: 0, asking: false,
      pages: [], totals: new Map<string, FolderTotal>(), error: null,
      key: '', file: null, summary: null, vectors: null,
    };

    const query = () => s.find.trim();
    const nameIn = (key: string) => key.slice(s.path.length);
    const matches = (key: string) => s.long || !query() || nameIn(key).toLowerCase().includes(query().toLowerCase());
    const counting = () => s.pages.some(p => !p.counted);
    const hasMore = () => !!(s.pages.length && s.pages.at(-1)?.next);
    const pageQuery = (after: string) => ({ prefix: s.prefix, after });
    const refused = (err: ApiError) => (err.status === 403 ? 'The server refused: this view takes the state viewer role.' : '');

    function takeTotals(data: BackendTotals) {
      for (const [key, total] of Object.entries(data.folders || {})) s.totals.set(key, total);
    }

    function pageOf(after: string, listing: BackendListing): Page {
      const kept = api.peek(to('/api/backend/totals', pageQuery(after)));
      if (kept) takeTotals(kept.data);
      const folders = listing.folders || [];
      return { after, folders, objects: listing.objects || [], next: listing.next || '', counted: !folders.length };
    }

    async function loadTotals() {
      const seq = s.seq;
      const open = s.pages.filter(p => !p.counted);
      if (s.asking || !open.length || s.tab !== 'objects' || s.key) return;
      s.asking = true;
      const answers = await Promise.all(open.map(p => api.settle(api.get(to('/api/backend/totals', pageQuery(p.after))))));
      if (!ctx.alive() || seq !== s.seq) return;
      s.asking = false;
      answers.forEach((r, i) => {
        const page = open[i];
        if (page) page.counted = !!r.error || !r.data.counting;
        if (r.data) takeTotals(r.data);
      });
      draw();
    }

    async function list(prefix: string) {
      const seq = ++s.seq;
      Object.assign(s, { prefix, pages: [], totals: new Map<string, FolderTotal>(), error: null, asking: false } satisfies Partial<State>);
      draw();
      await api.swr(to('/api/backend/objects', pageQuery('')), r => {
        if (!ctx.alive() || seq !== s.seq) return;
        s.error = r.error || null;
        if (r.data) {
          s.pages = [pageOf('', r.data)];
          if (prefix === s.path) s.long = !!r.data.next;
          if (prefix === s.path && s.long && query()) searchSoon();
        }
        draw();
        loadTotals();
      });
    }

    const searchSoon = debounce(() => { if (ctx.alive() && s.tab === 'objects' && !s.key) list(s.path + query()) }, SEARCH_WAIT_MS);

    function openFolder(path: string) {
      Object.assign(s, { path, listed: path, find: '', long: false } satisfies Partial<State>);
      return list(path);
    }

    async function openObject(key: string) {
      s.file = { key, loading: true };
      draw();
      const r = await api.settle(api.get(to('/api/backend/object', { key })));
      if (!ctx.alive() || s.key !== key) return;
      s.file = r.error ? { key, error: r.error } : r.data;
      draw();
    }

    async function loadVectors() {
      s.vectors = null;
      draw();
      const r = await api.settle(api.get('/api/backend/vectors'));
      if (!ctx.alive()) return;
      s.vectors = r.error ? { error: r.error } : r.data;
      draw();
    }

    const on: Handlers = {
      find(value) {
        s.find = value;
        if (s.tab === 'objects' && s.long) searchSoon();
        draw();
      },
      clear() {
        s.find = '';
        if (s.tab === 'objects' && s.prefix !== s.path) list(s.path);
        else draw();
      },
      relist: () => list(s.prefix),
      reread: () => openObject(s.key),
      async more() {
        const seq = s.seq;
        const last = s.pages.at(-1);
        if (!last) return;
        const after = last.next;
        const listing = await api.get(to('/api/backend/objects', pageQuery(after)));
        if (!ctx.alive() || seq !== s.seq) return;
        s.pages.push(pageOf(after, listing));
        draw();
        loadTotals();
      },
    };

    function crumbs() {
      const parts = s.path.split('/').filter(Boolean);
      let at = '';
      return html`<nav class="crumbs" aria-label="The open folder">
        ${parts.length ? html`<a href=${PATH}>Top</a>` : html`<span aria-current="page">Top</span>`}
        ${parts.map((part, i) => {
          at += part + '/';
          return html`<span aria-hidden="true">/</span>${i === parts.length - 1 ? html`<span class="wrap" aria-current="page">${part}</span>` : html`<a class="wrap" href=${folderPath(at)}>${part}</a>`}`;
        })}
      </nav>`;
    }

    const plus = (total: { partial?: boolean }) => (total.partial ? '+' : '');

    function sumText() {
      if (s.error || !s.pages.length) return '';
      const names = s.pages.flatMap(p => [...p.folders, ...p.objects.map(o => o.key)]);
      if (query()) {
        const found = names.filter(matches).length;
        return s.long ? `${fmtInt(found)}${hasMore() ? '+' : ''} starting with “${query()}”` : `${fmtInt(found)} of ${fmtInt(names.length)} match “${query()}”`;
      }
      if (hasMore()) return `The first ${plural(names.length, 'name')}`;
      if (counting()) return 'Counting…';
      const sum = { objects: 0, bytes: 0, partial: false };
      for (const p of s.pages) {
        for (const key of p.folders) {
          const total = s.totals.get(key);
          if (!total) return '';
          sum.objects += total.objects;
          sum.bytes += total.bytes;
          sum.partial ||= !!total.partial;
        }
        for (const o of p.objects) {
          sum.objects++;
          sum.bytes += o.size;
        }
      }
      return `${fmtInt(sum.objects)}${plus(sum)} ${sum.objects === 1 && !sum.partial ? 'object' : 'objects'}, ${fmtBytes(sum.bytes)}${plus(sum)}`;
    }

    function folderCells(key: string) {
      const total = s.totals.get(key);
      if (!total) return { objects: html`<span class="dim">${counting() ? 'Counting…' : 'Not counted'}</span>`, size: '', changed: nothing };
      return { objects: `${fmtInt(total.objects)}${plus(total)}`, size: `${fmtBytes(total.bytes)}${plus(total)}`, changed: ago(total.last_modified) };
    }

    function listing() {
      if (s.error) return couldNotLoad({ title: 'This folder could not be listed', error: s.error.status === 403 ? null : s.error, note: refused(s.error) || 'Nothing in the stored state was changed.', retry: on.relist });
      if (!s.pages.length) return loading('the folder', 5);
      const rows = s.pages.flatMap(p => [
        ...p.folders.filter(matches).map(key => ({ key, folder: true, ...folderCells(key) })),
        ...p.objects.filter(o => matches(o.key)).map(o => ({ key: o.key, folder: false, objects: '', size: fmtBytes(o.size), changed: ago(o.last_modified) })),
      ]);
      if (!rows.length) {
        if (!query()) return none('This folder is empty.');
        return noMatch({
          title: s.long ? `No name in this folder starts with “${query()}”` : `No name in this folder contains “${query()}”`,
          note: s.long ? 'This folder is too long to search by any part of a name, so only the start of a name is matched.' : '',
          clear: on.clear, clearLabel: 'Clear the filter',
        });
      }
      const partial = [...s.totals.values()].some(total => total.partial);
      return html`<div class="table-scroll">${table({
        label: s.path ? `What the folder ${lastName(s.path)} holds` : 'What the stored state holds',
        rows,
        key: row => row.key,
        columns: [
          { name: 'Name', head: true, cell: row => html`<a class="entry" href=${row.folder ? folderPath(row.key) : objectPath(row.key)}>${icon(row.folder ? 'projects' : 'file', { size: 18 })}<span class="wrap">${nameIn(row.key)}</span><span class="visually-hidden">${row.folder ? ', folder' : ', object'}</span></a>` },
          { name: 'Objects', num: true, width: '128px', cell: row => row.objects },
          { name: 'Size', num: true, width: '112px', cell: row => row.size },
          { name: 'Changed', width: '128px', cell: row => row.changed },
        ],
      })}</div>
      ${hasMore() ? html`<p class="more"><button type="button" class="button" @click=${act(on.more, 'The next names could not be listed.')}>Show more</button></p>` : nothing}
      ${partial ? html`<p class="small dim table-note">A figure with + stopped at the limit of one count: the folder holds more.</p>` : nothing}`;
    }

    function objectsView() {
      return html`${crumbs()}
        <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
          ${searchBox({ label: s.long ? 'Find names in this folder by how they start' : 'Filter the names in this folder', placeholder: s.long ? 'Name starts with' : 'Filter this folder', value: s.find, onInput: on.find })}
          <p class="count small dim" aria-live="polite">${sumText()}</p>
        </form>
        ${listing()}`;
    }

    function objectBody(f: OpenFile | null) {
      if (!f || f.loading) return loading('the object', 4);
      if (f.error) {
        return f.error.status === 404
          ? message({ kind: 'find', title: 'This object no longer exists', note: 'It was removed after its folder was listed.', action: html`<a class="button" href=${folderPath(folderOf(s.key))}>Back to its folder</a>` })
          : couldNotLoad({ title: 'This object could not be read', error: f.error.status === 403 ? null : f.error, note: refused(f.error), retry: on.reread });
      }
      if (f.kind === 'large') return message({ kind: 'info', title: 'Too large to show here', note: `It is ${fmtBytes(f.size)}. Read it from the bucket itself.` });
      if (f.kind === 'binary') return message({ kind: 'info', title: 'Binary content', note: 'It is not text, so it is not shown.' });
      if (!f.content) return none('This object is empty.');
      return html`<pre class="output mono as-written" tabindex="0" aria-label="The content of the object">${f.content}</pre>`;
    }

    function objectView() {
      const folder = folderOf(s.key);
      return html`${pageHead({ title: lastName(s.key) || s.key, note: code(s.key), back: { href: folderPath(folder), label: folder ? `The folder ${lastName(folder)}` : 'Stored state' } })}
        ${objectBody(s.file)}`;
    }

    function vectorsView() {
      const v = s.vectors;
      if (!v) return loading('the vectors', 5);
      if (v.error) {
        return v.error.status === 503
          ? message({ kind: 'info', title: 'No vector index is configured', note: 'Search by meaning is off in this deployment. The stored objects are not affected.' })
          : couldNotLoad({ title: 'The vectors could not be read', error: v.error.status === 403 ? null : v.error, note: refused(v.error) || 'The stored objects are not affected.', retry: loadVectors });
      }
      const all = v.vectors || [];
      const q = query().toLowerCase();
      const rows = all.filter(x => !q || x.key.toLowerCase().includes(q) || JSON.stringify(x.metadata || {}).toLowerCase().includes(q));
      const count = q ? `${fmtInt(rows.length)} of ${plural(all.length, 'vector')}` : v.truncated ? `The first ${plural(all.length, 'vector')}` : plural(all.length, 'vector');
      return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
          ${searchBox({ label: 'Filter the vectors by key or metadata', placeholder: 'Filter vectors', value: s.find, onInput: on.find })}
          <p class="count small dim" aria-live="polite">${count}</p>
        </form>
        ${rows.length ? html`<div class="table-scroll">${table({
          label: 'Vectors of the index',
          rows,
          key: x => x.key,
          columns: [
            { name: 'Key', head: true, width: '36%', cell: x => code(x.key) },
            { name: 'Metadata', cell: x => code(JSON.stringify(x.metadata || {})) },
          ],
        })}</div>` : q ? noMatch({ title: 'No vector matches', note: 'The filter looks at the key and the metadata.', clear: on.clear, clearLabel: 'Clear the filter' }) : none('The index is empty.')}
        ${v.truncated && rows.length ? html`<p class="small dim table-note">The index holds more than the ${fmtInt(all.length)} vectors shown.</p>` : nothing}`;
    }

    function paneView() {
      const sum = s.summary;
      const f = s.key && s.file && !s.file.loading && !s.file.error ? s.file : null;
      return html`
        ${f ? html`<section aria-labelledby="state-object-title">
          ${sectionHead('This object', '', { id: 'state-object-title' })}
          ${facts([
            ['Kind', own(KIND_WORDS, f.kind) || f.kind],
            ['Size', fmtBytes(f.size)],
            ['Changed', hasTime(f.last_modified) ? fmtDateTime(f.last_modified) : null],
          ])}
          <p class="small dim pane-note">Values of fields named like a secret are shown as [redacted].</p>
        </section>` : nothing}
        <section aria-labelledby="state-where-title">
          ${sectionHead('Where it is kept', '', { id: 'state-where-title' })}
          ${sum ? facts([
            ['Bucket', code(sum.state.bucket)],
            ['Prefix', sum.state.prefix ? code(sum.state.prefix) : null],
            ['Region', sum.state.region],
          ]) : loading('where the state is kept', 2)}
        </section>
        ${sum ? html`<section aria-labelledby="state-index-title">
          ${sectionHead('Vector index', '', { id: 'state-index-title' })}
          ${sum.vectors ? facts([
            ['Bucket', code(sum.vectors.bucket || sum.vectors.arn)],
            ['Index', sum.vectors.name ? code(sum.vectors.name) : null],
            ['Distance', sum.vectors.metric],
            ['Region', sum.vectors.region],
          ]) : html`<p class="small dim pane-note">Not configured.</p>`}
        </section>` : nothing}`;
    }

    function draw() {
      const body = s.key
        ? objectView()
        : html`${pageHead({ title: 'Stored state', note: ABOUT })}
          ${tabs('Views of the stored state', [{ href: PATH, name: 'Objects' }, { href: VECTORS, name: 'Vectors' }], s.tab === 'vectors' ? VECTORS : PATH)}
          ${s.tab === 'vectors' ? vectorsView() : objectsView()}`;
      ctx.render(html`<main class="page">${body}</main><aside class="pane" aria-label="Where the state is kept">${paneView()}</aside>`);
    }

    function route() {
      const tab = ctx.query.get('tab') === 'vectors' ? 'vectors' : 'objects';
      const key = tab === 'objects' ? ctx.query.get('key') || '' : '';
      if (tab !== s.tab) {
        s.tab = tab;
        s.find = '';
      }
      if (tab === 'vectors') {
        s.key = '';
        s.file = null;
        ctx.title('Stored state, vectors');
        if (!s.vectors || s.vectors.error) return loadVectors();
        draw();
        return undefined;
      }
      if (key) {
        ctx.title(lastName(key) || key);
        if (key === s.key) { draw(); return undefined }
        s.key = key;
        return openObject(key);
      }
      s.key = '';
      s.file = null;
      const path = asFolder(ctx.query.get('path'));
      ctx.title(path ? `Stored state, ${lastName(path)}` : 'Stored state');
      if (path !== s.path || s.listed !== path || s.prefix !== path) return openFolder(path);
      draw();
      loadTotals();
      return undefined;
    }

    ctx.onRoute(route);
    ctx.every(COUNT_POLL_MS, loadTotals);
    api.swr('/api/backend', r => {
      if (!ctx.alive() || !r.data) return;
      s.summary = r.data;
      draw();
    });
    return route();
  },
};
