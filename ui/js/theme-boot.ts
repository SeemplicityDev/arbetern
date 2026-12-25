// A classic script loaded in the head, before the page is drawn, so a stored theme never flashes in over the default.
(() => {
  'use strict';

  type ThemeName = import('./theme.js').ThemeName;
  type ModeName = import('./theme.js').ModeName;

  const THEMES: readonly ThemeName[] = ['petrol', 'chalk', 'workwear', 'copper', 'canary'];
  const MODES: readonly ModeName[] = ['light', 'dark', 'system'];
  const KEYS = { theme: 'arbetern-theme', mode: 'arbetern-mode' };
  const root = document.documentElement;
  const system = window.matchMedia('(prefers-color-scheme: dark)');
  const listeners: (() => void)[] = [];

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
  const named = <N extends string>(allowed: readonly N[], value: string | null) => allowed.find(name => name === value);
  const stored = <N extends string>(key: string, allowed: readonly N[], fallback: N) => named(allowed, read(key)) ?? fallback;

  // Before there were themes, this key held "light" or "dark".
  const before = read(KEYS.theme);
  if ((before === 'light' || before === 'dark') && !read(KEYS.mode)) {
    store(KEYS.mode, before);
    store(KEYS.theme, 'petrol');
  }

  let theme = stored(KEYS.theme, THEMES, 'petrol');
  let mode = stored(KEYS.mode, MODES, 'system');

  const apply = () => {
    root.dataset.theme = theme;
    root.dataset.mode = mode === 'system' ? (system.matches ? 'dark' : 'light') : mode;
    listeners.forEach(listener => listener());
  };

  window.arbeternTheme = {
    themes: THEMES,
    modes: MODES,
    get theme() { return theme },
    get mode() { return mode },
    get shown() { return root.dataset.mode === 'dark' ? 'dark' : 'light' },
    setTheme(value) {
      const picked = named(THEMES, value);
      if (!picked) return;
      theme = picked;
      store(KEYS.theme, picked);
      apply();
    },
    setMode(value) {
      const picked = named(MODES, value);
      if (!picked) return;
      mode = picked;
      store(KEYS.mode, picked);
      apply();
    },
    onChange(listener) { listeners.push(listener) },
  };

  system.addEventListener('change', apply);
  window.addEventListener('storage', () => {
    theme = stored(KEYS.theme, THEMES, 'petrol');
    mode = stored(KEYS.mode, MODES, 'system');
    apply();
  });
  apply();
})();
