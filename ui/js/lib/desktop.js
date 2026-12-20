import { theme } from '../theme.js';

/** The bridge the desktop app injects before the console's scripts, or null in a browser. */
export const desktop = (window.arbetern && window.arbetern.desktop) || null;

export function inDesktop() { return !!desktop; }

function copyByCommand(text) {
  const box = document.createElement('textarea');
  box.value = text;
  box.setAttribute('readonly', '');
  box.style.position = 'fixed';
  box.style.opacity = '0';
  document.body.appendChild(box);
  box.select();
  let done = false;
  try { done = document.execCommand('copy'); } catch (e) { /* refused */ }
  box.remove();
  if (!done) throw new Error('The text could not be copied.');
}

/** Copies text through the app when it is there, else through the browser. */
export async function copyText(text) {
  if (desktop) { await desktop.copy(text); return; }
  try {
    await navigator.clipboard.writeText(text);
  } catch (e) {
    copyByCommand(text);
  }
}

/** Wires the console to the desktop app; in a browser it only marks a session window. */
export function initDesktop({ go }) {
  if (new URLSearchParams(location.search).get('window') === 'session') document.documentElement.dataset.window = 'session';
  if (!desktop) return;
  desktop.onNavigate(path => { if (typeof path === 'string' && path.startsWith('/ui/')) go(path); });
  desktop.theme(theme());
  document.addEventListener('themechange', e => desktop.theme(e.detail && e.detail.theme === 'light' ? 'light' : 'dark'));
  document.addEventListener('click', e => {
    const a = e.target.closest('a[href]');
    if (!a || a.dataset.action || a.origin === location.origin) return;
    if (a.protocol !== 'http:' && a.protocol !== 'https:') return;
    e.preventDefault();
    desktop.openExternal(a.href);
  });
}
