import { html, nothing } from '../js/view.js';
import { fold } from '../js/parts/layout.js';

/** The short version of a section, at its top. */
export const inShort = (text: unknown) => html`<p class="guide-lead">${text}</p>`;

/** Names with what each one means, a pair a row. */
export const terms = (rows: [name: unknown, meaning: unknown][]) => html`<dl class="part-list">${rows.map(([name, meaning]) => html`<dt>${name}</dt><dd>${meaning}</dd>`)}</dl>`;

/** Steps that follow each other, numbered. */
export const steps = (rows: [name: string, text: unknown][]) => html`<ol class="step-list">${rows.map(([name, text]) => html`<li><strong>${name}</strong><span>${text}</span></li>`)}</ol>`;

/** The files of the repository that have the whole of what a section sums up. */
export const readMore = (...files: string[]) => html`<p class="read-more small dim">The whole of it: ${files.map((file, i) => html`${i ? ', ' : nothing}<span class="code">${file}</span>`)}</p>`;

/** A part of a section that stays closed until it is asked for; open holds the ids of the open ones, and redraw draws the section again. */
export function more(open: Set<string>, id: string, title: string, body: () => unknown, redraw: () => void) {
  const shown = open.has(id);
  const toggle = () => {
    if (shown) open.delete(id); else open.add(id);
    redraw();
  };
  return html`<div class="more">
    ${fold({ open: shown, text: title, controls: `more-${id}`, onToggle: toggle })}
    <div class="more-body" id="more-${id}" ?hidden=${!shown}>${shown ? body() : nothing}</div>
  </div>`;
}

export const code = (text: string) => html`<span class="code">${text}</span>`;
