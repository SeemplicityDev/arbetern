import { html, nothing } from '../view.js';
import { errorSentence } from '../format.js';
import { icon } from './icons.js';

const WIDTHS = [['w-60', 'w-80', 'w-80'], ['w-50', 'w-60', 'w-60'], ['w-70', 'w-70', 'w-80'], ['w-50', 'w-70', 'w-60']];

/** Rows that hold the shape of a list while it loads; what names the list for a screen reader. */
export function loading(what: string, rows = 4) {
  return html`<div role="status" aria-label="Loading ${what}">${Array.from({ length: rows }, (_, i) => {
    const [a, b, c] = WIDTHS[i % WIDTHS.length] ?? [];
    return html`<div class="placeholder" aria-hidden="true"><div><i class=${a}></i><i></i></div><div><i class=${b}></i></div><div><i class=${c}></i></div></div>`;
  })}</div>`;
}

/** A message in the flow of the page: an icon, a title, a line under it and at most one button. */
export function message({ title, note, action, kind = 'info', alert = false }: { title: unknown; note?: unknown; action?: unknown; kind?: 'alert' | 'info' | 'lock' | 'clock' | 'find' | 'git'; alert?: boolean }) {
  return html`<div class="message" role=${alert ? 'alert' : nothing}>
    ${icon(kind, { size: 20 })}
    <div><h3 class="type-row">${title}</h3>${note ? html`<p class="small dim">${note}</p>` : nothing}</div>
    ${action || nothing}
  </div>`;
}

/** What a list or a page shows when its data did not arrive. */
export function couldNotLoad({ title, error, note, retry }: { title: string; error?: unknown; note?: string; retry?: () => void }) {
  const said = [error ? errorSentence(error) : '', note || ''].filter(Boolean).join(' ');
  return message({
    kind: 'alert',
    alert: true,
    title,
    note: said,
    action: retry ? html`<button type="button" class="button" @click=${retry}>Try again</button>` : nothing,
  });
}

/** Shown when a search or a filter leaves nothing; one button undoes them all. */
export function noMatch({ title, note, clear, clearLabel = 'Clear search and filters' }: { title: string; note?: string; clear?: () => void; clearLabel?: string }) {
  return html`<div class="no-match">
    <h2>${title}</h2>
    ${note ? html`<p class="dim">${note}</p>` : nothing}
    ${clear ? html`<button type="button" class="button" @click=${clear}>${clearLabel}</button>` : nothing}
  </div>`;
}

/** An empty list offers a first step. */
export function firstUse({ title, note, action, startersLabel = 'Or start from one of these', starters = [] }: { title: string; note?: unknown; action?: unknown; startersLabel?: string; starters?: { label: string; run: () => void }[] }) {
  return html`<div class="first-use">
    <h2 class="type-details">${title}</h2>
    ${note ? html`<p>${note}</p>` : nothing}
    ${action ? html`<div class="actions">${action}</div>` : nothing}
    ${starters.length ? html`<p class="starter-label">${startersLabel}</p>
      <ul class="starter-list">${starters.map(s => html`<li><a href="#" @click=${(e: Event) => { e.preventDefault(); s.run() }}>${s.label} ${icon('opens', { size: 16 })}</a></li>`)}</ul>` : nothing}
  </div>`;
}

/** A line saying there is nothing here, where a first step would be too much. */
export const none = (text: unknown) => html`<p class="none dim small">${text}</p>`;

/** A strip above the page for something that changes how to read it; what is on screen stays. */
export function notice({ text, action, kind = 'info' }: { text: unknown; action?: unknown; kind?: 'alert' | 'info' | 'clock' | 'lock' }) {
  return html`<div class="notice" role="status">${icon(kind, { size: 20 })}<p class="small">${text}</p>${action || nothing}</div>`;
}

/** The reason under a field or a box that was not accepted. */
export function fieldError(text: unknown, id?: string) {
  return text ? html`<p class="field-error" id=${id || nothing} role="alert">${icon('alert', { size: 18 })}<span>${text}</span></p>` : nothing;
}
