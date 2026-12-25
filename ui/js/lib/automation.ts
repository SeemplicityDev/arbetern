import * as api from '../api.js';
import { to } from '../api.js';
import type { GitOpsAnswer } from '../api.gen.js';
import type { Managed } from '../state.js';
import { safeId } from '../format.js';

type Git = GitOpsAnswer | null | undefined;

const GITOPS_POLL_MS = 3000;
const GITOPS_POLL_LIMIT = 100;

/** The service a project runs as when it names none. */
export const PROJECT_RUN_AS = 'projects';

/** Console path of a workflow or dashboard; '' when label or id is not a valid segment. */
export function itemPath(kind: 'workflow' | 'dashboard', label: unknown, id: unknown) {
  return safeId(label) && safeId(id) ? `/ui/${label}/${kind}/${id}` : '';
}

/** The address on GitHub of the file a source reference names ("owner/repo@branch:path"), or ''. */
export function sourceUrl(ref: unknown) {
  const m = typeof ref === 'string' ? ref.match(/^([^/\s]+)\/([^@\s]+)@([^:\s]+):(.+)$/) : null;
  if (!m) return '';
  const [, owner = '', repo = '', branch = '', path = ''] = m;
  return 'https://github.com/' + encodeURIComponent(owner) + '/' + encodeURIComponent(repo) +
    '/blob/' + encodeURIComponent(branch) + '/' + path.split('/').map(encodeURIComponent).join('/');
}

/** The path inside the repository that a source reference names. */
export const sourcePath = (ref: unknown) => String(ref || '').replace(/^[^:]*:/, '');

/** The path of a kind's GitOps status, as a path of the API. */
export const gitopsApi = <K extends Managed>(plural_: K) => `/api/${plural_}/_gitops` as const;

export function loadGitops(plural_: Managed, revalidate = false) {
  return api.settle(api.get(gitopsApi(plural_), { revalidate })).then(r => r.data || null);
}

export function gitopsWarningFor(g: Git, label: string, id: string) {
  const w: Record<string, string> = (g && g.status && g.status.warnings) || {};
  return w[label + '/' + id] || '';
}

export function gitopsFailureFor(g: Git, ref: unknown) {
  const failed: Record<string, string> = (g && g.status && g.status.failed) || {};
  return failed[sourcePath(ref)] || '';
}

/** Starts a reconcile and follows it through the shared status, which changes only once the reconcile has written it; throws when the sync did not start. */
export async function syncGitops(plural_: Managed, alive: () => boolean) {
  const first = await loadGitops(plural_, true);
  const before = (first && first.status && first.status.last_sync) || '';
  await api.post(`/api/${plural_}/_gitops/sync`);
  for (let i = 0; i < GITOPS_POLL_LIMIT && alive(); i++) {
    await new Promise(done => setTimeout(done, GITOPS_POLL_MS));
    const g = await loadGitops(plural_, true);
    const s = g && g.status;
    if (!s || (!s.running && (s.last_sync || '') !== before)) break;
  }
  api.invalidate(plural_);
}

/** The words searched for, and the server's ranking by meaning once it has answered. */
export interface Search {
  q: string;
  order: string[] | null;
  semantic: boolean;
}

interface Searched {
  id: string;
  label: string;
  name?: string;
  short_name?: string;
  description?: string;
  prompt?: string;
  cron?: string;
}

export const newSearch = (): Search => ({ q: '', order: null, semantic: false });

/** Ranks items by a semantic search answer when there is one, else filters them by plain text. */
export function searchRank<T extends Searched>(st: Search, items: T[]) {
  if (!st.q) return items;
  if (st.order) {
    const rank = new Map(st.order.map((k, i) => [k, i]));
    const at = (x: T) => rank.get(x.label + '/' + x.id) ?? 0;
    return items.filter(x => rank.has(x.label + '/' + x.id)).sort((a, b) => at(a) - at(b));
  }
  const words = st.q.toLowerCase().split(/\s+/).filter(Boolean);
  return items.filter(x => {
    const hay = [x.name, x.short_name, x.description, x.prompt, x.cron, x.label].join('\n').toLowerCase();
    return words.every(w => hay.includes(w));
  });
}

/** Asks the server to rank the items of a kind by meaning; the plain text match stands until it answers. */
export async function runSearch(plural_: 'workflows' | 'dashboards', st: Search, q: string) {
  st.q = q.trim();
  st.order = null;
  st.semantic = false;
  if (!st.q) return;
  const asked = st.q;
  const r = await api.settle(api.get(to(`/api/${plural_}/_search`, { q: asked })));
  if (st.q !== asked || r.error) return;
  st.order = (r.data.hits || []).map(h => h.label + '/' + h.id);
  st.semantic = true;
}

export const runAsText = (e: { run_as?: string; label?: string }) => e.run_as || e.label || '';

/** The distinct labels of a list, sorted. */
export const labelsOf = (items: { label?: string }[]) => [...new Set(items.map(x => x.label || ''))].sort();
