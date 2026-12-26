import { html, render, nothing } from '../view.js';
import { errorText } from '../format.js';
import { icon } from '../parts/icons.js';
import { fieldError } from '../parts/states.js';
import { formValues } from '../parts/fields.js';
import type { FormValues } from '../parts/fields.js';
import { byId, formOf } from '../dom.js';

interface SheetOptions {
  title: string;
  /** One line under the title. */
  note?: unknown;
  /** The fields; called again by redraw(). */
  view: () => unknown;
  /** Names what saving does: "Create workflow". */
  saveLabel?: string;
  /** May throw to keep the sheet open with the reason shown, or return a function to run once the sheet has closed. Without it the sheet only shows. */
  save?: (values: FormValues, form: HTMLFormElement) => unknown;
  onClose?: () => void;
  wide?: boolean;
  /** The page whose stylesheet styles the fields. */
  page?: string;
}

let open: { options: SheetOptions; error: string; saving: boolean; opener: Element | null } | null = null;

const dialog = () => byId('sheet', HTMLDialogElement);

function draw() {
  if (!open) return;
  const { options, error, saving } = open;
  render(html`<form class="sheet-form" novalidate autocomplete="off" @submit=${submit}>
    <header class="sheet-head">
      <div><h2 class="type-details" id="sheet-title">${options.title}</h2>${options.note ? html`<p class="small dim">${options.note}</p>` : nothing}</div>
      <button type="button" class="button sheet-close" aria-label="Close" @click=${() => closeSheet()}>${icon('close', { size: 18 })}</button>
    </header>
    <div class="sheet-body" data-page=${options.page || nothing}>${options.view()}</div>
    <footer class="sheet-foot">
      ${fieldError(error, 'sheet-error')}
      <div class="actions">
        <button type="button" class="button" @click=${() => closeSheet()}>${options.save ? 'Cancel' : 'Close'}</button>
        ${options.save ? html`<button type="submit" class="button primary" aria-busy=${saving ? 'true' : nothing}>${options.saveLabel || 'Save'}</button>` : nothing}
      </div>
    </footer>
  </form>`, dialog());
}

async function submit(event: SubmitEvent) {
  event.preventDefault();
  if (!open || !open.options.save || open.saving) return;
  const mine = open;
  const save = open.options.save;
  const form = formOf(event);
  mine.saving = true;
  mine.error = '';
  draw();
  try {
    const after = await save(formValues(form), form);
    if (open !== mine) return;
    closeSheet();
    if (typeof after === 'function') after();
  } catch (err) {
    if (open !== mine) return;
    mine.saving = false;
    mine.error = errorText(err);
    draw();
  }
}

/** Opens the sheet that holds a form, or a longer text to read, over the page. */
export function openSheet(options: SheetOptions): { redraw: () => void; close: () => void } {
  const el = dialog();
  if (open) closeSheet();
  open = { options, error: '', saving: false, opener: document.activeElement };
  el.classList.toggle('wide', !!options.wide);
  draw();
  el.showModal();
  const first = el.querySelector<HTMLElement>('.sheet-body input:not([type="hidden"]):not(:disabled), .sheet-body textarea:not(:disabled), .sheet-body select:not(:disabled)');
  if (first && options.save) first.focus();
  return { redraw: draw, close: closeSheet };
}

export function closeSheet() {
  const mine = open;
  if (!mine) return;
  open = null;
  const el = dialog();
  if (el.open) el.close();
  render(nothing, el);
  if (mine.opener instanceof HTMLElement && mine.opener.isConnected) mine.opener.focus();
  if (mine.options.onClose) mine.options.onClose();
}

export const sheetOpen = () => !!open;

/** Wires the dialog element once. Escape closes the sheet; a press outside it only does when there is nothing typed to lose. */
export function initSheet() {
  const el = dialog();
  // WebKit cancels the dialog on the same Escape that closes a dropdown's open list, so that press leaves the sheet open.
  let listEscape = false;
  el.addEventListener('keydown', event => {
    listEscape = event.key === 'Escape' && event.target instanceof HTMLOptionElement;
  }, true);
  el.addEventListener('cancel', event => {
    event.preventDefault();
    if (!listEscape) closeSheet();
    listEscape = false;
  });
  el.addEventListener('pointerdown', event => {
    if (event.target === el && open && !open.options.save) closeSheet();
  });
}
