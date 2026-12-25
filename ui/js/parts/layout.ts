import { html, nothing } from '../view.js';
import { icon } from './icons.js';

/** The button that opens and closes what follows it; after puts its arrow behind the text. */
export function fold({ open, text, onToggle, controls = '', after = false, cls = '' }: { open: boolean; text: unknown; onToggle: (event: Event) => void; controls?: string; after?: boolean; cls?: string }) {
  const arrow = icon('opens', { size: 16 });
  return html`<button type="button" class="fold ${cls}" aria-expanded=${open ? 'true' : 'false'} aria-controls=${controls || nothing} @click=${onToggle}>${after ? text : arrow}${after ? arrow : text}</button>`;
}

const GLUED_MOST = 24;

/** The top of a page: its name, one line about it and the page's main buttons. */
export function pageHead({ title, note, actions, back }: { title: unknown; note?: unknown; actions?: unknown; back?: { href: string; label: string } }) {
  return html`${back ? html`<a class="back-link" href=${back.href}>${icon('back', { size: 16 })}${back.label}</a>` : nothing}
    <header class="page-head">
      <div class="page-head-text"><h1>${title}</h1>${note ? html`<p class="dim">${note}</p>` : nothing}</div>
      ${actions ? html`<div class="actions">${actions}</div>` : nothing}
    </header>`;
}

/** The ruled heading of a section, with a short note beside it and controls at its end; sub draws the heading of a part inside a section. */
export function sectionHead(title: unknown, note?: unknown, { id, sub = false, end }: { id?: string; sub?: boolean; end?: unknown } = {}) {
  return html`<div class="section-head">${sub ? html`<h3 id=${id || nothing}>${title}</h3>` : html`<h2 id=${id || nothing}>${title}</h2>`}${note ? html`<span class="dim small">${note}</span>` : nothing}${end ? html`<span class="section-tools">${end}</span>` : nothing}</div>`;
}

/** Names and their values, one pair a line; a row whose value is null, undefined or '' is left out. */
export function facts(rows: [unknown, unknown][]) {
  const shown = rows.filter(([, value]) => value != null && value !== '' && value !== nothing);
  return shown.length ? html`<dl class="facts">${shown.map(([name, value]) => html`<dt>${name}</dt><dd>${value}</dd>`)}</dl>` : nothing;
}

/** Views of one page that each have an address; current is the href of the view on screen. */
export function tabs(label: string, items: { href: string; name: string; count?: unknown }[], current: string) {
  return html`<nav class="tabs" aria-label=${label}>${items.map(t => html`<a href=${t.href} aria-current=${t.href === current ? 'page' : nothing}>${t.name}${t.count != null ? html` <span class="dim">${t.count}</span>` : nothing}</a>`)}</nav>`;
}

/** A short word that sorts a row into a kind: a team, a source, a role. */
export const tag = (text: unknown) => (text ? html`<span class="tag">${text}</span>` : nothing);

/** A link that leaves the console; it says so with its icon. */
export function outLink(href: string | null | undefined, text: unknown) {
  if (!href) return html`${text}`;
  const leaves = icon('external', { size: 14, label: 'Leaves the console' });
  // The icon stays on the line of the last word. A last word as long as an address may break, so it is left alone.
  const cut = typeof text === 'string' ? text.lastIndexOf(' ') + 1 : -1;
  const glued = typeof text === 'string' && cut >= 0 && text.length - cut <= GLUED_MOST;
  return html`<a class="out-link" href=${href} target="_blank" rel="noopener noreferrer">${glued
    ? html`${text.slice(0, cut)}<span class="glue">${text.slice(cut)}${leaves}</span>` : html`${text}${leaves}`}</a>`;
}
