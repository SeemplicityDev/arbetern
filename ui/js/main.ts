import * as api from './api.js';
import type { MeAnswer, SettingsAnswer } from './api.gen.js';
import { byId } from './dom.js';
import { html, render } from './view.js';
import { state, hasRole } from './state.js';
import * as router from './router.js';
import { initShell, redrawShell, setCurrent, setGated, setWaiting } from './shell/shell.js';
import { gate } from './shell/gate.js';
import { initSheet } from './lib/sheet.js';
import { initDesktop } from './lib/desktop.js';
import * as keptTheme from './lib/kept-theme.js';
import * as questions from './lib/questions.js';
import { couldNotLoad } from './parts/states.js';

function showGate(kind: 'anonymous' | 'forbidden', reason?: string) {
  setGated(true);
  router.hold(gate(kind, reason), kind === 'anonymous' ? 'Sign in' : 'No access');
}

function adoptMe(me: MeAnswer) {
  state.me = me;
  redrawShell();
  if (me.anonymous) { showGate('anonymous'); return false }
  if (me.may_use === false && !hasRole('access_admin')) { showGate('forbidden', me.reason); return false }
  return true;
}

function adoptSettings(settings: SettingsAnswer | undefined) {
  if (!settings) return;
  if (settings.header) state.settings.header = String(settings.header);
  state.settings.projects = settings.projects === true;
  state.settings.subscriptions = settings.subscriptions === true;
  state.settings.gateway = settings.gateway === true;
  state.settings.desktop = settings.desktop || null;
  state.settings.version = settings.version || '';
  redrawShell();
}

// Roles and grants change while a tab stays open. The page is mounted again only when they did: mounting drops what was typed.
function refreshMe() {
  if (router.isHeld()) return;
  api.get('/api/me').then(me => { if (JSON.stringify(me) !== JSON.stringify(state.me) && adoptMe(me)) router.refresh() }).catch(() => {});
}

let recheck: Promise<unknown> | null = null;
// A 403 is either "you may not do this one thing" (the page shows it) or "you may not use the assistant at all",
// which only /api/me can tell apart.
function onForbidden() {
  if (router.isHeld() || recheck) return;
  recheck = api.get('/api/me', { revalidate: true }).then(adoptMe).catch(() => {}).finally(() => { setTimeout(() => { recheck = null }, 5000) });
}

async function boot() {
  initShell();
  initSheet();
  initDesktop({ go: router.go });
  router.onRoute(menuKey => {
    setCurrent(menuKey);
    refreshMe();
  });
  api.onStatus('unauthorized', () => showGate('anonymous'));
  api.onStatus('forbidden', onForbidden);
  router.preload(location.pathname);
  const [settings, me] = await Promise.all([api.settle(api.get('/api/settings')), api.settle(api.get('/api/me'))]);
  adoptSettings(settings.data);
  if (me.error) {
    if (router.isHeld()) return;
    render(html`<main class="page">${couldNotLoad({
      title: 'The console could not find out who you are', error: me.error, retry: () => location.reload(),
    })}</main>`, byId('view', HTMLElement));
    return;
  }
  if (!adoptMe(me.data)) return;
  if (me.data.kind === 'person') {
    keptTheme.start();
    questions.onChange(() => setWaiting(questions.list().length));
    questions.start();
  }
  await router.start();
}

boot();
