import { html, nothing, live } from '../view.js';
import { keysOf } from '../data.js';
import { valueOf, checkedOf } from '../dom.js';
import { icon } from './icons.js';
import { fieldError } from './states.js';

const idOf = (name: string) => `field-${name}`;

// A field with a handler shows what the page holds, so a redraw may correct it. One without is read when its form is
// saved, and a redraw must leave what was typed alone.
const held = (value: unknown, handler: unknown) => (handler ? live(value) : value);

function frame({ name, label, hint, error }: { name: string; label: unknown; hint?: unknown; error?: string }, control: unknown) {
  return html`<div class="form-row">
    <label class="field-label" for=${idOf(name)}>${label}</label>
    ${control}
    ${hint ? html`<p class="field-hint small dim" id="${idOf(name)}-hint">${hint}</p>` : nothing}
    ${fieldError(error, `${idOf(name)}-error`)}
  </div>`;
}

const describedBy = ({ name, hint, error }: { name: string; hint?: unknown; error?: string }) => [hint ? `${idOf(name)}-hint` : '', error ? `${idOf(name)}-error` : ''].filter(Boolean).join(' ') || nothing;

interface FieldOptions {
  /** The key the value is read by when the form is saved. */
  name: string;
  label: string;
  value?: string;
  /** One line under the field on what to write. */
  hint?: unknown;
  /** Why the value was not accepted. */
  error?: string;
  placeholder?: string;
  required?: boolean;
  disabled?: boolean;
  /** Set in the code typeface. */
  code?: boolean;
  onInput?: (value: string, event: Event) => void;
}

export function textField(options: FieldOptions & { type?: string; maxlength?: number }) {
  const { name, value = '', placeholder, required, disabled, code, type = 'text', maxlength, error, onInput } = options;
  return frame(options, html`<input class="field ${code ? 'mono' : ''} ${error ? 'invalid' : ''}" id=${idOf(name)} name=${name} type=${type} .value=${held(value, onInput)}
    placeholder=${placeholder || nothing} maxlength=${maxlength || nothing} ?required=${required} ?disabled=${disabled} autocomplete="off" spellcheck="false"
    aria-invalid=${error ? 'true' : nothing} aria-describedby=${describedBy(options)} @input=${onInput ? (e: Event) => onInput(valueOf(e), e) : nothing}>`);
}

export function textArea(options: FieldOptions & { rows?: number; maxlength?: number }) {
  const { name, value = '', placeholder, required, disabled, code, rows = 4, maxlength, error, onInput } = options;
  return frame(options, html`<textarea class="field ${code ? 'mono' : ''} ${error ? 'invalid' : ''}" id=${idOf(name)} name=${name} rows=${rows} .value=${held(value, onInput)}
    placeholder=${placeholder || nothing} maxlength=${maxlength || nothing} ?required=${required} ?disabled=${disabled} spellcheck=${code ? 'false' : 'true'}
    aria-invalid=${error ? 'true' : nothing} aria-describedby=${describedBy(options)} @input=${onInput ? (e: Event) => onInput(valueOf(e), e) : nothing}></textarea>`);
}

/** A dropdown without its label and frame, for a row of filters. An option is a value, or a value and the text shown for it. */
export function select({ label, value, options, onChange, name, id, disabled, wide }: { label: string; value: string; options: (string[] | string)[]; onChange?: (value: string) => void; name?: string; id?: string; disabled?: boolean; wide?: boolean }) {
  const choices = options.map(o => (Array.isArray(o) ? o : [o, o]));
  // The sizer holds every choice, so the control stays as wide as the longest one; a wide control fills its row instead.
  const sizer = wide ? nothing : html`<span class="select-sizer" aria-hidden="true">${choices.map(([, text]) => html`<span>${text}</span>`)}</span>`;
  return html`<span class="select ${wide ? 'wide' : ''}"><select class="field" id=${id || nothing} name=${name || nothing} aria-label=${id ? nothing : label} ?disabled=${disabled}
    @change=${onChange ? (e: Event) => onChange(valueOf(e)) : nothing}>${choices.map(([v, text]) => {
      const on = String(v) === String(value);
      return onChange ? html`<option value=${v} .selected=${live(on)}>${text}</option>` : html`<option value=${v} ?selected=${on}>${text}</option>`;
    })}</select>${sizer}${icon('down', { size: 16 })}</span>`;
}

export function selectField(options: { name: string; label: string; value: string; options: (string[] | string)[]; hint?: unknown; error?: string; disabled?: boolean; onChange?: (value: string) => void }) {
  const { name, label, value, options: list, disabled, onChange } = options;
  return frame(options, select({ label, value, options: list, onChange, name, id: idOf(name), disabled, wide: true }));
}

export function checkField({ name, label, checked = false, hint, disabled, onChange }: { name: string; label: unknown; checked?: boolean; hint?: unknown; disabled?: boolean; onChange?: (checked: boolean) => void }) {
  return html`<div class="form-row"><label class="check"><input type="checkbox" name=${name} .checked=${held(checked, onChange)} ?disabled=${disabled}
    @change=${onChange ? (e: Event) => onChange(checkedOf(e)) : nothing}><span>${label}</span></label>${hint ? html`<p class="field-hint small dim">${hint}</p>` : nothing}</div>`;
}

/** The search box of a list. */
export function search({ label, value, onInput, placeholder }: { label: string; value: string; onInput: (value: string) => void; placeholder?: string }) {
  return html`<input class="field search" type="search" aria-label=${label} placeholder=${placeholder || label} autocomplete="off" spellcheck="false" .value=${live(value)} @input=${(e: Event) => onInput(valueOf(e))}>`;
}

/** What a form holds, by the names of its fields: text trimmed, a checkbox as a boolean. A name the form lacks reads as undefined. */
export type FormValues = Record<string, string | boolean>;

const isField = (el: Element) => el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement || el instanceof HTMLButtonElement;

export function formValues(form: HTMLFormElement) {
  const out: FormValues = {};
  for (const el of form.elements) {
    if (!isField(el) || !el.name || el.disabled) continue;
    if (el instanceof HTMLInputElement && el.type === 'checkbox') out[el.name] = el.checked;
    else if (el instanceof HTMLInputElement && el.type === 'radio') { if (el.checked) out[el.name] = el.value }
    else out[el.name] = el.value.trim();
  }
  return out;
}

/** The text of a form's field; '' when the form has no text field of that name. */
export function textOf(values: FormValues, name: string) {
  const value = values[name];
  return typeof value === 'string' ? value : '';
}

/** Whether a form's checkbox is ticked. */
export const tickOf = (values: FormValues, name: string) => values[name] === true;

/** One value a line, or comma-separated, without blanks. */
export const listOf = (text: unknown) => String(text || '').split(/[\n,]/).map(v => v.trim()).filter(Boolean);

/** What differs in after, or null; a save that sends only this undoes nothing someone else changed meanwhile. */
export function changedFields<T extends object>(before: Partial<T>, after: T): Partial<T> | null {
  const changed = keysOf(after).filter(k => JSON.stringify(after[k]) !== JSON.stringify(before[k]));
  if (!changed.length) return null;
  const out: Partial<T> = {};
  for (const k of changed) out[k] = after[k];
  return out;
}
