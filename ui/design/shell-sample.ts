import { html, render } from '../js/view.js';
import { valueOf } from '../js/dom.js';
import { menu } from '../js/shell/menu.js';
import type { MenuHandlers, ShellState } from '../js/shell/menu.js';
import { findPanel, hitsFor, loadPlaces } from '../js/shell/find.js';
import type { FindHandlers, FindState } from '../js/shell/find.js';
import { startSession, startError } from '../js/lib/sessions.js';
import { isGuide } from '../js/format.js';

/** Draws the console's menu, profile menu and Ask or find in host; open gets the address of what was pressed, and the answer marks the page on screen. */
export function showShellSample(host: HTMLElement, open: (address: string) => void) {
  const shell: ShellState = { current: 'overview', profileOpen: false, findOpen: false, waiting: 0, gated: false };
  const find: FindState = { query: '', hits: [], starting: false, error: '', places: [] };
  const within = (id: string) => host.querySelector<HTMLElement>('#' + id);

  const showFind = (shown: boolean) => {
    shell.findOpen = shown;
    if (shown) {
      shell.profileOpen = false;
      find.error = '';
      loadPlaces(places => {
        find.places = places;
        find.hits = hitsFor(places, find.query);
        draw();
      });
    }
    draw();
    within(shown ? 'find-input' : 'find-toggle')?.focus();
  };

  const on: MenuHandlers & FindHandlers = {
    toggleProfile() { shell.profileOpen = !shell.profileOpen; if (shell.profileOpen) shell.findOpen = false; draw() },
    closeProfile() { shell.profileOpen = false; draw() },
    profileKey(event) {
      if (event.key !== 'Escape' || !shell.profileOpen) return;
      on.closeProfile();
      within('profile-toggle')?.focus();
    },
    profileFocusOut(event) {
      const next = event.relatedTarget;
      if (shell.profileOpen && !(next instanceof Node && within('profile')?.contains(next))) on.closeProfile();
    },
    toggleFind: () => showFind(!shell.findOpen),
    closeFind: () => showFind(false),
    findInput(event) {
      find.query = valueOf(event);
      find.error = '';
      find.hits = hitsFor(find.places, find.query);
      draw();
    },
    async findStart(event) {
      event.preventDefault();
      if (!find.query.trim() || find.starting) return;
      find.starting = true;
      draw();
      try {
        open(await startSession(find.query.trim()));
      } catch (err) {
        find.error = startError(err);
      } finally {
        find.starting = false;
        draw();
      }
    },
    findKey(event) {
      if (event.key === 'Escape') on.closeFind();
      else if (event.key === 'Enter' && event.target === within('find-input') && !event.isComposing) on.findStart(event);
    },
  };

  // In the console these links are addresses. Here the page they name is shown further down, in Pages.
  const follow = (event: MouseEvent) => {
    const link = event.target instanceof Element ? event.target.closest<HTMLAnchorElement>('a[href]') : null;
    if (!link || link.id === 'find-start' || event.defaultPrevented || isGuide(link.pathname)) return;
    event.preventDefault();
    shell.profileOpen = false;
    shell.findOpen = false;
    draw();
    open(link.pathname + link.search);
  };

  function draw() {
    render(html`<div class="shell-sample sample-window" @click=${follow}>
      <nav class="menu" aria-label="The console’s menu">${menu(shell, on)}</nav>
      <section class="find" aria-label="Ask or find" ?hidden=${!shell.findOpen}>${findPanel(find, on)}</section>
      <p class="shell-sample-note dim">It works. A page you open is shown under Pages. The profile button at its foot has the themes, and Ask or find opens over this space.</p>
    </div>`, host);
  }

  host.replaceChildren();
  draw();
  return {
    show(current: string, waiting: number) {
      shell.current = current;
      shell.waiting = waiting;
      draw();
    },
  };
}
