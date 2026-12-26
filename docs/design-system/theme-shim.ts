import type { ModeName, ThemeName, ThemeStore } from '../../ui/js/theme.js';

// Stands in for ui/js/theme-boot.ts in a preview. The artifact's page names the theme, so only the mode is kept here.
const THEMES = Object.keys({ petrol: 1, chalk: 1, workwear: 1, copper: 1, canary: 1, house: 1 } satisfies Record<ThemeName, 1>) as ThemeName[];
const MODES: readonly ModeName[] = ['light', 'dark', 'system'];
const KEY = 'arbetern-design-mode';

const root = document.documentElement;
const system = window.matchMedia('(prefers-color-scheme: dark)');
const listeners: (() => void)[] = [];
const others = typeof BroadcastChannel === 'function' ? new BroadcastChannel(KEY) : null;
const named = <N extends string>(allowed: readonly N[], value: unknown) => allowed.find(name => name === value);

const kept = () => {
  try {
    return sessionStorage.getItem(KEY);
  } catch {
    return null;
  }
};

let mode: ModeName = named(MODES, kept()) ?? (root.dataset.mode === 'dark' ? 'dark' : 'light');
let shownTheme = root.dataset.theme;

/** Tells everything that draws with the theme to draw again. */
export function announce() {
  listeners.forEach(listener => listener());
}

const apply = () => {
  root.dataset.mode = mode === 'system' ? (system.matches ? 'dark' : 'light') : mode;
  announce();
};

const store: ThemeStore = {
  themes: THEMES,
  modes: MODES,
  defaults: { theme: 'petrol', mode: 'light' },
  get theme() { return named(THEMES, root.dataset.theme) ?? 'petrol' },
  get mode() { return mode },
  get shown() { return root.dataset.mode === 'dark' ? 'dark' : 'light' },
  unsent: [],
  setTheme(value) {
    const next = named(THEMES, value);
    if (!next) return;
    shownTheme = next;
    root.dataset.theme = next;
    announce();
  },
  setMode(value) {
    const next = named(MODES, value);
    if (!next) return;
    mode = next;
    try {
      sessionStorage.setItem(KEY, next);
    } catch {
      // Storage can be blocked. The pick then lasts until the preview is drawn again.
    }
    others?.postMessage(next);
    apply();
  },
  adopt() {},
  sent() {},
  onChange(listener) { listeners.push(listener) },
  onPick() {},
};

window.arbeternTheme = store;

others?.addEventListener('message', event => {
  const next = named(MODES, event.data);
  if (!next || next === mode) return;
  mode = next;
  apply();
});
system.addEventListener('change', apply);
new MutationObserver(() => {
  if (root.dataset.theme === shownTheme) return;
  shownTheme = root.dataset.theme;
  announce();
}).observe(root, { attributes: true, attributeFilter: ['data-theme'] });
apply();
