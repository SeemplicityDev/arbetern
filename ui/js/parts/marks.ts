import { svg, html, nothing } from '../view.js';

const SHAPES = {
  working: svg`<circle cx="9" cy="9" r="6.5"></circle><path d="M9 2.5A6.5 6.5 0 0 1 15.5 9"></path>`,
  waiting: svg`<rect width="18" height="18" rx="4"></rect><path d="M6.7 6.9A2.4 2.4 0 1 1 9 9.4v1.1M9 13.2h.01"></path>`,
  asks: svg`<rect width="18" height="18" rx="4"></rect><path d="M6.7 6.9A2.4 2.4 0 1 1 9 9.4v1.1M9 13.2h.01"></path>`,
  done: svg`<path d="M4 9.5 7.5 13 14 5.5"></path>`,
  failed: svg`<circle cx="9" cy="9" r="8.5"></circle><path d="M6.2 6.2l5.6 5.6M11.8 6.2l-5.6 5.6"></path>`,
  paused: svg`<path d="M6.5 5v8M11.5 5v8"></path>`,
  stopped: svg`<circle cx="9" cy="9" r="7.5"></circle><path d="M7 6.6v4.8M11 6.6v4.8"></path>`,
  review: svg`<circle cx="4.6" cy="4.2" r="1.9"></circle><circle cx="4.6" cy="13.8" r="1.9"></circle><circle cx="13.4" cy="13.8" r="1.9"></circle><path d="M4.6 6.1v5.8M13.4 11.9V7.6A2.4 2.4 0 0 0 11 5.2H8.6"></path>`,
};

export type MarkKind = keyof typeof SHAPES;

/** The shape of a status. It never stands alone: a word goes next to it. */
export function mark(kind: MarkKind, size = 18) {
  return html`<svg class="mark mark-${kind}" width=${size} height=${size} viewBox="0 0 18 18" aria-hidden="true">${SHAPES[kind]}</svg>`;
}

/** A status as a shape and a word on one line. */
export function status(kind: MarkKind, word: unknown) {
  return html`<span class="status">${mark(kind)}<span>${word}</span></span>`;
}

/** A status with a second line under its word. */
export function statusBlock(kind: MarkKind, word: unknown, more?: unknown) {
  return html`<div class="status-block">${mark(kind)}<div><span>${word}</span>${more ? html`<div class="dim">${more}</div>` : nothing}</div></div>`;
}
