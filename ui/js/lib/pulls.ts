import { html, nothing } from '../view.js';
import { fmtInt, plural, safeExternalUrl, safeId } from '../format.js';
import { itemPath } from './automation.js';
import { person } from '../parts/people.js';
import { outLink } from '../parts/layout.js';
import type { MarkKind } from '../parts/marks.js';
import type { GithubOrigin, GithubOriginKind } from '../api.gen.js';

/** The counts a series reads: a row of figures, or one day of them. */
export interface PullCounts {
  opened?: number;
  merged?: number;
  closed?: number;
}

export interface PullSeries {
  name: string;
  slot: number;
  /** Its count in a row. */
  of: (row: PullCounts) => number;
}

/** The series of a pull request chart, each with the colour that stays with it. */
export const OPENED: PullSeries = { name: 'Opened', slot: 1, of: p => p.opened || 0 };
export const MERGED: PullSeries = { name: 'Merged', slot: 3, of: p => p.merged || 0 };
export const CLOSED: PullSeries = { name: 'Closed without a merge', slot: 2, of: p => p.closed || 0 };

const named = (o: GithubOrigin, href: string, what: string) => (o.name ? (href ? html`<a href=${href}>${o.name}</a>` : html`${o.name}`) : html`<span class="dim">${what}</span>`);

const ORIGINS: Record<GithubOriginKind, (o: GithubOrigin, p: { label?: string }) => { who: unknown; kind: string } | null> = {
  user: o => (o.name || o.id ? { who: person(o.id, o.name), kind: 'A person’s session' } : null),
  workflow: (o, p) => ({ who: named(o, itemPath('workflow', p.label, o.id), 'A workflow'), kind: 'Workflow' }),
  dashboard: (o, p) => ({ who: named(o, itemPath('dashboard', p.label, o.id), 'A dashboard'), kind: 'Dashboard' }),
  project: o => ({ who: named(o, safeId(o.id) ? `/ui/project/${o.id}` : '', 'A project'), kind: 'Project' }),
};

/** Whom or what a pull request, or a row of figures about several, was opened for. */
export function origin(p: { origin?: GithubOrigin; label?: string }) {
  const o = p.origin;
  const found = o && Object.hasOwn(ORIGINS, o.kind) ? ORIGINS[o.kind](o, p) : null;
  return found ? html`${found.who}<div class="small dim">${found.kind}</div>` : html`<span class="dim">Not recorded</span>`;
}

/** The title of a pull request as a link to it, over its repository and number. */
export function pullTitle(p: { url: string; title: string; number: number; repo: string; comments?: number }) {
  const number = fmtInt(p.number).replace(/,/g, '');
  return html`${outLink(safeExternalUrl(p.url), p.title)}
    <div class="small dim">${p.repo} #${number}${p.comments ? html`, ${plural(p.comments, 'comment')}` : nothing}</div>`;
}

/** Where a pull request stands: the mark and the word for it. */
export function pullStanding(p: { merged_at?: string; closed_at?: string; draft?: boolean }): { is: string; mark: MarkKind; word: string } {
  if (p.merged_at) return { is: 'merged', mark: 'done', word: 'Merged' };
  if (p.closed_at) return { is: 'closed', mark: 'stopped', word: 'Closed without a merge' };
  return p.draft ? { is: 'draft', mark: 'paused', word: 'Draft' } : { is: 'open', mark: 'review', word: 'Open' };
}
