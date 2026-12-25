import { html, nothing } from '../view.js';
import { startSession, startError } from '../lib/sessions.js';
import { select } from './fields.js';
import { find, formOf } from '../dom.js';
import { fieldError } from './states.js';

const TALLEST_PX = 240;

/** Makes a text box as tall as its text, up to the height after which it scrolls. */
export function grow(box: HTMLElement, most = TALLEST_PX) {
  box.style.height = 'auto';
  box.style.height = `${Math.min(box.scrollHeight, most)}px`;
}

/** Enter sends the form of a text box; Shift+Enter, or Enter while a character is being composed, adds a line. */
export function sendOnEnter(event: KeyboardEvent) {
  if (event.key !== 'Enter' || event.shiftKey || event.isComposing) return;
  event.preventDefault();
  if (event.target instanceof HTMLTextAreaElement && event.target.form) event.target.form.requestSubmit();
}

/** The box that starts a session with what a person types. What was typed stays in the box when the start fails. */
export function asker({ draw, go, alive, onFail }: { draw: () => void; go: (path: string) => void; alive: () => boolean; onFail?: () => void }) {
  const s = { model: '', sending: false, error: '' };

  async function start(event: SubmitEvent) {
    event.preventDefault();
    const box = find(formOf(event), 'textarea', HTMLTextAreaElement);
    const text = box.value.trim();
    if (!text) { box.focus(); return }
    if (s.sending) return;
    s.sending = true;
    s.error = '';
    draw();
    try {
      const path = await startSession(text, s.model);
      if (alive()) go(path);
    } catch (err) {
      if (!alive()) return;
      s.sending = false;
      s.error = startError(err);
      draw();
      if (onFail) onFail();
    }
  }

  function typing(event: Event) {
    if (event.target instanceof HTMLElement) grow(event.target);
    if (s.error) { s.error = ''; draw() }
  }

  return {
    /** @param options hint is the line under the box while nothing has gone wrong. */
    view(models: { id: string; name?: string }[], { hint = '' }: { hint?: string } = {}) {
      const told = s.error ? 'composer-error' : hint ? 'composer-hint' : nothing;
      return html`<div class="ask-start">
        <form class="ask-box bleed ${s.error ? 'invalid' : ''}" @submit=${start}>
          <label class="visually-hidden" for="composer-text">What should arbetern do?</label>
          <textarea id="composer-text" rows="1" maxlength="60000" placeholder="What should arbetern do?" autocomplete="off"
            aria-invalid=${s.error ? 'true' : nothing} aria-describedby=${told} @input=${typing} @keydown=${sendOnEnter}></textarea>
          ${select({ label: 'Model', value: s.model, options: [['', 'Auto model'], ...models.map(m => [m.id, m.name || m.id])], onChange: value => { s.model = value } })}
          <button type="submit" class="button primary" aria-busy=${s.sending ? 'true' : nothing}>Start session</button>
        </form>
        ${s.error ? fieldError(s.error, 'composer-error') : hint ? html`<p class="ask-hint small dim" id="composer-hint">${hint}</p>` : nothing}
      </div>`;
    },
  };
}
