// A classic script loaded in the head, before the page is drawn, so a stored theme never flashes in over the default.
(() => {
  'use strict';

  type ThemeName = import('./theme.js').ThemeName;
  type ModeName = import('./theme.js').ModeName;

  type Field = import('./theme.js').PickField;

  const THEMES: readonly ThemeName[] = ['petrol', 'chalk', 'workwear', 'copper', 'canary', 'house'];
  const MODES: readonly ModeName[] = ['light', 'dark', 'system'];
  const FIELDS: readonly Field[] = ['theme', 'mode'];
  const DEFAULTS = { theme: 'petrol', mode: 'system' } as const;
  const KEYS = { theme: 'arbetern-theme', mode: 'arbetern-mode', unsent: 'arbetern-pick-unsent' };
  const root = document.documentElement;
  const system = window.matchMedia('(prefers-color-scheme: dark)');
  const listeners: (() => void)[] = [];
  const pickListeners: (() => void)[] = [];

  const read = (key: string) => {
    try {
      return localStorage.getItem(key);
    } catch {
      return null;
    }
  };
  const store = (key: string, value: string) => {
    try {
      localStorage.setItem(key, value);
    } catch {
      // Storage can be blocked. The pick then lasts until the page is left.
    }
  };
  const forget = (key: string) => {
    try {
      localStorage.removeItem(key);
    } catch {
      // Nothing was stored.
    }
  };
  const named = <N extends string>(allowed: readonly N[], value: string | null | undefined) => allowed.find(name => name === value);
  const stored = <N extends string>(key: string, allowed: readonly N[], fallback: N) => named(allowed, read(key)) ?? fallback;

  // Before there were themes, this key held "light" or "dark".
  const before = read(KEYS.theme);
  if ((before === 'light' || before === 'dark') && !read(KEYS.mode)) {
    store(KEYS.mode, before);
    store(KEYS.theme, 'petrol');
  }

  let theme = stored(KEYS.theme, THEMES, DEFAULTS.theme);
  let mode = stored(KEYS.mode, MODES, DEFAULTS.mode);
  // Kept in memory too, so a pick is still sent where storage is blocked.
  const unsent = new Set(FIELDS.filter(field => (read(KEYS.unsent) || '').split(' ').includes(field)));

  const apply = () => {
    root.dataset.theme = theme;
    root.dataset.mode = mode === 'system' ? (system.matches ? 'dark' : 'light') : mode;
    listeners.forEach(listener => listener());
  };

  const picked = (field: Field) => {
    unsent.add(field);
    store(KEYS.unsent, [...unsent].join(' '));
    apply();
    pickListeners.forEach(listener => listener());
  };

  window.arbeternTheme = {
    themes: THEMES,
    modes: MODES,
    defaults: DEFAULTS,
    get theme() { return theme },
    get mode() { return mode },
    get shown() { return root.dataset.mode === 'dark' ? 'dark' : 'light' },
    get unsent() { return [...unsent] },
    setTheme(value) {
      const next = named(THEMES, value);
      if (!next) return;
      theme = next;
      store(KEYS.theme, next);
      picked('theme');
    },
    setMode(value) {
      const next = named(MODES, value);
      if (!next) return;
      mode = next;
      store(KEYS.mode, next);
      picked('mode');
    },
    adopt(pick) {
      const nextTheme = named(THEMES, pick.theme) ?? theme;
      const nextMode = named(MODES, pick.mode) ?? mode;
      if (nextTheme === theme && nextMode === mode) return;
      if (nextTheme !== theme) store(KEYS.theme, nextTheme);
      if (nextMode !== mode) store(KEYS.mode, nextMode);
      theme = nextTheme;
      mode = nextMode;
      apply();
    },
    sent() {
      unsent.clear();
      forget(KEYS.unsent);
    },
    onChange(listener) { listeners.push(listener) },
    onPick(listener) { pickListeners.push(listener) },
  };

  system.addEventListener('change', apply);
  window.addEventListener('storage', () => {
    theme = stored(KEYS.theme, THEMES, DEFAULTS.theme);
    mode = stored(KEYS.mode, MODES, DEFAULTS.mode);
    apply();
  });
  apply();
})();
