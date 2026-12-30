import { html, nothing } from '../view.js';
import { fmtInt } from '../format.js';

/** How many rows of a long list are on screen at a time. */
export const PAGE_ROWS = 100;

/** The rows of a list that are on screen. */
export interface ListPage<T> {
  rows: T[];
  /** The page they are, counted from 0. */
  at: number;
  size: number;
  /** The rows of the whole list. */
  total: number;
}

/** One page of a list. A page past the end is the last one, as after a filter that leaves fewer rows. */
export function pageOf<T>(rows: T[], at = 0, size = PAGE_ROWS): ListPage<T> {
  const last = Math.max(0, Math.ceil(rows.length / size) - 1);
  const shown = Math.min(at, last);
  return { rows: rows.slice(shown * size, (shown + 1) * size), at: shown, size, total: rows.length };
}

// A press under the list changes the rows above it, so the heading comes back into view and reading starts at the first.
function backTo(headId: string, pressed: EventTarget | null) {
  const head = document.getElementById(headId);
  if (head && Math.round(head.getBoundingClientRect().top) < 0) {
    head.tabIndex = -1;
    head.scrollIntoView();
    head.focus({ preventScroll: true });
  } else if (pressed instanceof HTMLButtonElement && pressed.disabled) {
    pressed.parentElement?.querySelector<HTMLButtonElement>('button:enabled')?.focus();
  }
}

/** Which rows of a list are on screen, with the buttons to those before and after; nothing when one page holds them all. headId is the id of the list's heading. */
export function pager(page: ListPage<unknown>, { label, headId, onPage }: { label: string; headId: string; onPage: (at: number) => void }) {
  const { at, size, total } = page;
  if (total <= size) return nothing;
  const first = at * size + 1;
  const last = Math.min(total, first + size - 1);
  const move = (by: number) => (event: Event) => {
    const pressed = event.currentTarget;
    onPage(at + by);
    backTo(headId, pressed);
  };
  return html`<div class="pager" role="group" aria-label=${label}>
    <span class="small dim">${first === last ? fmtInt(first) : `${fmtInt(first)} to ${fmtInt(last)}`} of ${fmtInt(total)}</span>
    <button type="button" class="button small" ?disabled=${at === 0} @click=${move(-1)}>Previous</button>
    <button type="button" class="button small" ?disabled=${last === total} @click=${move(1)}>Next</button>
  </div>`;
}
