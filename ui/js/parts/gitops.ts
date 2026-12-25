import { html, nothing } from '../view.js';
import { plural, hasTime } from '../format.js';
import { mayManage } from '../state.js';
import type { Managed } from '../state.js';
import type { GitOpsAnswer, GitopssyncStatus } from '../api.gen.js';
import { sourceUrl, sourcePath, gitopsWarningFor, gitopsFailureFor } from '../lib/automation.js';
import { act } from '../lib/toast.js';
import { message } from './states.js';
import { outLink, facts } from './layout.js';
import { ago } from './people.js';

type Git = GitOpsAnswer | null | undefined;

const byKey = (map: Record<string, string> | null | undefined) => Object.entries(map || {}).sort(([a], [b]) => a.localeCompare(b));
const keyList = (entries: [string, string][]) => html`<ul class="key-list small">${entries.map(([key, text]) => html`<li><span class="code">${key}</span> ${text}</li>`)}</ul>`;

/** Where a kind is kept in git, when it was last read from there, and the button that reads it again. */
export function gitopsFacts(plural_: Managed, g: Git, { syncing, onSync }: { syncing: boolean; onSync: () => unknown }) {
  if (!g || !g.enabled || !g.status) return nothing;
  const s = g.status;
  const running = syncing || s.running;
  return html`${facts([
    ['Kept in git', html`<span class="wrap">${s.owner}/${s.repo}, branch ${s.branch}</span>`],
    ['From git', plural(s.managed || 0, 'item')],
    ['Last read', running ? 'Reading now' : hasTime(s.last_sync) ? ago(s.last_sync) : 'Not read yet'],
  ])}
  ${mayManage(plural_) ? html`<div class="actions"><button type="button" class="button" aria-busy=${running ? 'true' : nothing} @click=${act(onSync, 'The sync did not start.')}>Read from git now</button></div>` : nothing}`;
}

/** Why the last read from git failed, or the files it could not apply, and the warnings it left. */
export function gitopsProblems(g: Git) {
  const s: Partial<GitopssyncStatus> = (g && g.status) || {};
  const failed = byKey(s.failed);
  const warnings = byKey(s.warnings);
  return html`
    ${failed.length ? message({ kind: 'alert', title: `The last read from git could not apply ${plural(failed.length, 'file')}`, note: html`What was read from there before is unchanged.${keyList(failed)}` })
      : s.last_error ? message({ kind: 'alert', title: 'The last read from git failed', note: s.last_error }) : nothing}
    ${warnings.length ? message({ kind: 'info', title: `The last read from git left ${plural(warnings.length, 'warning')}`, note: keyList(warnings) }) : nothing}`;
}

/** The file an item is kept in, as a link to it when it is on GitHub. */
export function sourceFile(ref: string | undefined) {
  const url = sourceUrl(ref);
  return url ? outLink(url, sourcePath(ref)) : html`<span class="wrap">${ref}</span>`;
}

/** What to know about one item that is kept in git: where to change it, and what the last read said about it. */
export function managedNote(plural_: Managed, g: Git, item: { id: string; label?: string; source_ref?: string }) {
  const failure = gitopsFailureFor(g, item.source_ref);
  const warning = gitopsWarningFor(g, item.label || plural_, item.id);
  return html`${message({
    kind: 'git', title: 'Kept in git',
    note: sourceUrl(item.source_ref) ? html`Change it in its file, ${sourceFile(item.source_ref)}. A change made here would be overwritten.` : 'A change made here would be overwritten the next time git is read.',
  })}
  ${failure ? message({ kind: 'alert', title: 'The last read from git could not apply this file', note: `This shows what was read before. ${failure}` }) : nothing}
  ${warning ? message({ kind: 'info', title: 'The last read from git warned about this item', note: warning }) : nothing}`;
}
