import { html, render, nothing, repeat } from '../view.js';
import { errorSentence } from '../format.js';
import { icon } from '../parts/icons.js';
import { ApiError } from '../api.js';

const STAY_MS = 7000;
const MOST = 4;

let shown: { id: number; text: string; alert: boolean; action?: { label: string; run: () => void } }[] = [];
let next = 1;

function draw() {
  const host = document.getElementById('toasts');
  if (!host) return;
  render(repeat(shown, t => t.id, ({ id, text, alert, action }) => html`<div class="toast" role=${alert ? 'alert' : 'status'}>
    <span>${text}</span>
    ${action ? html`<button type="button" @click=${() => { close(id); action.run() }}>${action.label}</button>` : nothing}
    <button type="button" class="toast-close" aria-label="Close" @click=${() => close(id)}>${icon('close', { size: 16 })}</button>
  </div>`), host);
}

function close(id: number) {
  shown = shown.filter(t => t.id !== id);
  draw();
}

/** Says what an action did, with the next step. A failure stays until it is closed. */
export function toast(text: string, { alert = false, action }: { alert?: boolean; action?: { label: string; run: () => void } } = {}) {
  const id = next++;
  shown = [...shown.filter(t => t.text !== text), { id, text, alert, action }].slice(-MOST);
  draw();
  if (!alert) setTimeout(() => close(id), STAY_MS);
}

/** Says that something a person asked for did not work. A lost sign-in is told by the sign-in page instead. */
export function toastError(err: unknown, what = '') {
  if (err instanceof ApiError && err.status === 401) return;
  console.error(err);
  const said = errorSentence(err);
  toast(what ? `${what} ${said}` : said, { alert: true });
}

/** Wraps a button's handler so that it cannot be pressed twice while it runs, and a failure is told in a toast that starts with what. */
export function act<E extends Event>(run: (event: E) => unknown, what = ''): (event: E) => Promise<void> {
  return async event => {
    const el = event && event.currentTarget instanceof HTMLButtonElement ? event.currentTarget : null;
    if (el && el.getAttribute('aria-busy') === 'true') return;
    if (el) el.setAttribute('aria-busy', 'true');
    try {
      await run(event);
    } catch (err) {
      toastError(err, what);
    } finally {
      if (el) el.removeAttribute('aria-busy');
    }
  };
}
