import { theme } from '../theme.js';

/** One frame of a live stream as the app hands it on: a server event with its data parsed, or the app's own word on the stream, "status". */
export interface BridgeFrame {
  event: string;
  id: string | null;
  data: unknown;
}

/** What the desktop app puts on window.arbetern.desktop before the console's scripts run; desktop/shell/src/bridge.js makes it. */
export interface DesktopBridge {
  version: number;
  info: () => Promise<unknown>;
  /** Follows a topic, "me" or "session:<id>", from after; returns the function that stops it. */
  subscribe: (topic: string, after: number, onFrame: (frame: BridgeFrame) => void) => () => unknown;
  viewing: (session: string | null) => void;
  theme: (name: 'light' | 'dark') => void;
  openWindow: (path: string) => void;
  openExternal: (url: string) => void;
  copy: (text: string) => Promise<void>;
  onNavigate: (fn: (path: string) => void) => void;
}

declare global {
  interface Window {
    arbetern?: { desktop?: DesktopBridge };
  }
}

/** The bridge the desktop app injects before the console's scripts, or null in a browser. */
export const desktop: DesktopBridge | null = (window.arbetern && window.arbetern.desktop) || null;

export const inDesktop = () => !!desktop;

/** The address a browser reaches a path of the console at; in the app a page has the app's own scheme, which no browser opens. */
export const browserAddress = (path: string) => (desktop ? 'https://' + location.host : location.origin) + path;

/** Whether this window shows one session without the menu, as the desktop app opens them. */
export const sessionWindow = () => document.documentElement.dataset.window === 'session';

function copyByCommand(text: string) {
  const box = document.createElement('textarea');
  box.value = text;
  box.setAttribute('readonly', '');
  box.className = 'visually-hidden';
  document.body.appendChild(box);
  box.select();
  let done = false;
  try { done = document.execCommand('copy') } catch { /* refused */ }
  box.remove();
  if (!done) throw new Error('The text could not be copied.');
}

/** Copies text through the app when it is there, else through the browser. Text that has yet to arrive is handed over as a promise: a browser lets a page copy only as the answer to a press. */
export async function copyText(text: string | Promise<string>) {
  if (desktop) { await desktop.copy(await text); return }
  if (typeof text !== 'string') {
    await navigator.clipboard.write([new ClipboardItem({ 'text/plain': text.then(t => new Blob([t], { type: 'text/plain' })) })]);
    return;
  }
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    copyByCommand(text);
  }
}

/** Wires the console to the desktop app; in a browser it only marks a session window. */
export function initDesktop({ go }: { go: (path: string) => void }) {
  if (new URLSearchParams(location.search).get('window') === 'session') document.documentElement.dataset.window = 'session';
  const app = desktop;
  if (!app) return;
  app.onNavigate(path => { if (typeof path === 'string' && path.startsWith('/ui/')) go(path) });
  app.theme(theme.shown);
  theme.onChange(() => app.theme(theme.shown));
  document.addEventListener('click', event => {
    const a = event.target instanceof Element ? event.target.closest<HTMLAnchorElement>('a[href]') : null;
    if (!a || a.origin === location.origin) return;
    if (a.protocol !== 'http:' && a.protocol !== 'https:') return;
    event.preventDefault();
    app.openExternal(a.href);
  });
}
