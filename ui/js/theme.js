const THEME_KEY = 'arbetern-theme';
const SIDEBAR_KEY = 'arbetern-sidebar';
const root = document.documentElement;

function read(key) {
  try { return localStorage.getItem(key); } catch (e) { return null; }
}

function write(key, value) {
  try { localStorage.setItem(key, value); } catch (e) { /* private mode */ }
}

function initialTheme() {
  const stored = read(THEME_KEY);
  if (stored === 'light' || stored === 'dark') return stored;
  return window.matchMedia && matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
}

/** Current theme: "light" or "dark". */
export function theme() { return root.dataset.theme === 'light' ? 'light' : 'dark'; }

function applyTheme(next, persist) {
  if (root.dataset.theme === next) return;
  root.dataset.theme = next;
  if (persist) write(THEME_KEY, next);
  document.dispatchEvent(new CustomEvent('themechange', { detail: { theme: next } }));
}

export function toggleTheme() { applyTheme(theme() === 'light' ? 'dark' : 'light', true); }

export function sidebarCollapsed() { return root.dataset.sidebar === 'collapsed'; }

export function setSidebarCollapsed(collapsed) {
  if (collapsed) root.dataset.sidebar = 'collapsed'; else delete root.dataset.sidebar;
  write(SIDEBAR_KEY, collapsed ? 'collapsed' : 'expanded');
}

// The stylesheet keeps the body hidden until data-theme is set, so nothing paints in the wrong theme.
root.dataset.theme = initialTheme();
if (read(SIDEBAR_KEY) === 'collapsed') root.dataset.sidebar = 'collapsed';

window.addEventListener('storage', e => {
  if (e.key === THEME_KEY && (e.newValue === 'light' || e.newValue === 'dark')) applyTheme(e.newValue, false);
});
