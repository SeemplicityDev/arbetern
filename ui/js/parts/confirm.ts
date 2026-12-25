import { html, nothing, ref } from '../view.js';
import { act } from '../lib/toast.js';

interface Question {
  /** Asks it in full: "Delete Weekly cost report?" */
  title: string;
  /** What happens, and whether it can be undone. */
  note?: unknown;
  /** The button that goes ahead, named by what it does. */
  yes: string;
  no?: string;
  /** The step removes or stops something. */
  danger?: boolean;
  run: () => unknown;
  /** Starts the sentence of a failure: "The workflow was not deleted." */
  failed?: string;
}

// One function for every render: ref calls a new function again, which would take the focus back on each redraw.
// The element is not in the document yet when ref runs, so the focus moves a moment later.
const focusOnce = (el?: Element) => { if (el instanceof HTMLElement) queueMicrotask(() => el.focus()) };

export type Confirmer = ReturnType<typeof confirmer>;

/** Asks before a step that cannot be undone, in the place of the button that was pressed. */
export function confirmer(draw: (key: string) => void = () => {}) {
  let open: (Question & { key: string }) | null = null;
  const close = () => {
    const key = open && open.key;
    open = null;
    if (key) draw(key);
  };
  return {
    /** @param key Names the place of the question on the page. */
    ask(key: string, question: Question) {
      open = { key, ...question };
      draw(key);
    },
    isOpen: (key: string) => !!open && open.key === key,
    close,
    /** The question, when it is the one asked at this place. */
    view(key: string) {
      if (!open || open.key !== key) return nothing;
      const q = open;
      // A step that fails is told in a toast, and the question goes: the button that asked it is there to try again.
      const yes = act(async () => {
        try {
          await q.run();
        } finally {
          if (open === q) close();
        }
      }, q.failed);
      return html`<div class="confirm-delete ${q.danger === false ? 'plain' : ''}" role="group" aria-label=${q.title}>
        <h3 class="type-row">${q.title}</h3>
        ${q.note ? html`<p class="small">${q.note}</p>` : nothing}
        <div class="actions">
          <button type="button" class="button" ${ref(focusOnce)} @click=${close}>${q.no || 'Keep it'}</button>
          <button type="button" class="button ${q.danger === false ? 'primary' : 'danger'}" @click=${yes}>${q.yes}</button>
        </div>
      </div>`;
    },
  };
}
