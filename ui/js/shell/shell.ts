import { render } from '../view.js';
import { theme } from '../theme.js';
import { go } from '../router.js';
import * as dom from '../dom.js';
import { menu } from './menu.js';
import type { MenuHandlers, ShellState } from './menu.js';
import { startSession, startError } from '../lib/sessions.js';
import { findPanel, loadPlaces, hitsFor } from './find.js';
import type { FindHandlers, FindState } from './find.js';

const shell: ShellState = { current: '', profileOpen: false, findOpen: false, waiting: 0, gated: false };
const find: FindState = { query: '', hits: [], starting: false, error: '', places: [] };

const byId = (id: string) => dom.byId(id, HTMLElement);

function showProfile(open: boolean) {
  if (shell.profileOpen === open) return;
  shell.profileOpen = open;
  if (open) showFind(false);
  draw();
}

function showFind(open: boolean) {
  if (shell.findOpen === open) return;
  shell.findOpen = open;
  byId('find').hidden = !open;
  if (open) {
    shell.profileOpen = false;
    find.error = '';
    loadPlaces(places => {
      find.places = places;
      find.hits = hitsFor(places, find.query);
      if (shell.findOpen) draw();
    });
  }
  draw();
  if (open) byId('find-input').focus();
}

function closeFind() {
  const hadFocus = byId('find').contains(document.activeElement);
  showFind(false);
  if (hadFocus) byId('find-toggle').focus();
}

async function start(event?: Event) {
  const text = find.query.trim();
  if (!text) {
    closeFind();
    return;
  }
  if (event) event.preventDefault();
  if (find.starting) return;
  find.starting = true;
  find.error = '';
  draw();
  try {
    const path = await startSession(text);
    find.query = '';
    closeFind();
    go(path);
  } catch (err) {
    find.error = startError(err);
  } finally {
    find.starting = false;
    draw();
  }
}

function moveHit(event: KeyboardEvent, by: number) {
  const stops = [byId('find-input'), byId('find-start'), ...byId('find-hits').querySelectorAll('a')];
  const at = stops.findIndex(stop => stop === document.activeElement);
  const next = stops[Math.max(0, Math.min(stops.length - 1, at + by))];
  if (next && next !== document.activeElement) {
    event.preventDefault();
    next.focus();
  }
}

const on: MenuHandlers & FindHandlers = {
  toggleProfile: () => showProfile(!shell.profileOpen),
  closeProfile: () => showProfile(false),
  profileKey(event) {
    if (event.key !== 'Escape' || !shell.profileOpen) return;
    showProfile(false);
    byId('profile-toggle').focus();
  },
  profileFocusOut(event) {
    const next = event.relatedTarget;
    if (!(next instanceof Node && byId('profile').contains(next))) showProfile(false);
  },
  toggleFind: () => (shell.findOpen ? closeFind() : showFind(true)),
  closeFind,
  findInput(event) {
    find.query = dom.valueOf(event);
    find.error = '';
    find.hits = hitsFor(find.places, find.query);
    draw();
  },
  findStart: start,
  findKey(event) {
    if (event.key === 'Escape') closeFind();
    else if (event.key === 'ArrowDown') moveHit(event, 1);
    else if (event.key === 'ArrowUp') moveHit(event, -1);
    else if (event.key === 'Enter' && event.target === byId('find-input') && !event.isComposing) start(event);
  },
};

function draw() {
  render(menu(shell, on), byId('menu'));
  render(findPanel(find, on), byId('find'));
}

/** Redraws the menu, as after the person's name or roles arrived. */
export const redrawShell = draw;

/** Marks the menu item the open page belongs to and closes what was open over the page. */
export function setCurrent(key: string) {
  shell.current = key;
  shell.profileOpen = false;
  if (shell.findOpen) showFind(false);
  draw();
}

/** How many things wait for the person's answer; the menu shows it next to Overview. */
export function setWaiting(count: number) {
  if (shell.waiting === count) return;
  shell.waiting = count;
  draw();
}

/** Leaves only the brand and the theme in the menu, for someone who may not use the console. */
export function setGated(gated: boolean) {
  shell.gated = gated;
  draw();
}

export function initShell() {
  // Safari does not focus a button on click, so leaving the profile menu by pointer is watched as well.
  document.addEventListener('pointerdown', event => {
    if (shell.profileOpen && !(event.target instanceof Node && byId('profile').contains(event.target))) showProfile(false);
  });
  document.addEventListener('keydown', event => {
    if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k' || shell.gated) return;
    event.preventDefault();
    on.toggleFind();
  });
  theme.onChange(draw);
  draw();
}
