import * as api from '../api.js';
import type { AuthorizationRequest as LinkRequest } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { state } from '../state.js';
import { own } from '../data.js';
import { plural, personLabel, errorSentence } from '../format.js';
import type { Numeric } from '../format.js';
import { pageHead, facts } from '../parts/layout.js';
import { message, fieldError } from '../parts/states.js';
import { mark } from '../parts/marks.js';
import { person } from '../parts/people.js';

const PLATFORMS: Record<string, string> = { macos: 'macOS', windows: 'Windows', linux: 'Linux' };

interface State {
  request: LinkRequest | null;
  busy: boolean;
  returning: boolean;
  error: string;
}

interface Handlers {
  allow: () => unknown;
}

/** What the app put in the address; the server checks all of it again when the person allows the sign-in. */
function readRequest(q: URLSearchParams): LinkRequest | null {
  const r = {
    challenge: q.get('challenge') || '', state: q.get('state') || '', port: Number(q.get('port')),
    name: (q.get('name') || '').slice(0, 120), platform: q.get('platform') || '', app_version: q.get('version') || '',
  };
  const ok = /^[A-Za-z0-9_-]{43}$/.test(r.challenge) && /^[A-Za-z0-9_-]{1,128}$/.test(r.state)
    && Number.isInteger(r.port) && r.port >= 1024 && r.port <= 65535;
  return ok ? r : null;
}

function days(hours: Numeric) {
  const n = Math.round(Number(hours) / 24);
  return n > 0 ? plural(n, 'day') : '';
}

const toConsole = html`<a class="button" href="/ui/">Go to the console</a>`;

function refusedView(kind: 'lock' | 'alert', title: string, note: string) {
  return html`<main class="page">${pageHead({ title: 'Link the desktop app' })}${message({ kind, title, note, action: toConsole })}</main>`;
}

function askView(s: State, on: Handlers, r: LinkRequest) {
  const me = state.me;
  const desktop = state.settings.desktop;
  const platform = own(PLATFORMS, r.platform);
  const app = ['Arbetern', r.app_version, platform ? `for ${platform}` : ''].filter(Boolean).join(' ');
  const idle = days(desktop?.refresh_idle_hours);
  const most = days(desktop?.refresh_max_hours);
  return html`<main class="page">
    ${pageHead({ title: 'Link the desktop app', note: 'The desktop app opened this page so that you can let it sign in.' })}
    <section class="ask band bleed" aria-labelledby="ask-title">
      <span class="ask-mark">${mark('asks', 22)}</span>
      <div>
        <h2 class="type-details" id="ask-title">Let the desktop app sign in as you?</h2>
        <p>The app will do what you can do in this console, and nothing more. You can remove it under Profile at any time.</p>
        ${facts([
          ['Device', html`${r.name || 'This computer'}<span class="more">${app}</span>`],
          ['Signs in as', html`${person(me?.id, personLabel(me))}${me?.email ? html`<span class="more">${me.email}</span>` : nothing}`],
          ['Stays signed in', idle ? html`${idle} without use${most ? html`<span class="more">${most} at most, then you sign in again</span>` : nothing}` : null],
        ])}
        <p>You started this from the app on this computer a moment ago. If you did not, cancel.</p>
        <div class="actions">
          <a class="button" href="/ui/">Cancel</a>
          <button type="button" class="button primary" ?disabled=${s.busy} aria-busy=${s.busy && !s.returning ? 'true' : nothing} aria-describedby=${s.error ? 'link-error' : nothing} @click=${on.allow}>${s.returning ? 'Returning to the app…' : 'Allow'}</button>
        </div>
      </div>
    </section>
    ${fieldError(s.error, 'link-error')}
  </main>`;
}

function pageView(s: State, on: Handlers) {
  const desktop = state.settings.desktop;
  if (!desktop || desktop.signin !== true) {
    return refusedView('lock', 'The desktop app is turned off here', 'This deployment does not accept sign-ins from the desktop app. Whoever runs it can turn that on. The console in this browser works as before.');
  }
  if (!s.request) {
    return refusedView('alert', 'This sign-in link is not valid', 'Start again from the desktop app: it opens this page with what it needs.');
  }
  return askView(s, on, s.request);
}

export default {
  mount(ctx: PageContext) {
    const s: State = { request: readRequest(ctx.query), busy: false, returning: false, error: '' };
    const draw = () => ctx.render(pageView(s, on));
    const on: Handlers = {
      async allow() {
        if (!s.request || s.busy) return;
        s.busy = true;
        s.error = '';
        draw();
        try {
          const out = await api.post('/api/desktop/authorizations', s.request);
          let back: URL | null = null;
          try { back = new URL(out && out.redirect) } catch { /* refused below */ }
          // The server builds the address itself; anything but the app's own listener on this computer is not followed.
          if (!back || back.protocol !== 'http:' || back.hostname !== '127.0.0.1' || back.pathname !== '/callback') throw new Error('The server answered with an address that is not the app on this computer.');
          if (!ctx.alive()) return;
          s.returning = true;
          draw();
          location.assign(back.href);
        } catch (err) {
          if (!ctx.alive()) return;
          s.error = errorSentence(err);
          s.busy = false;
          draw();
        }
      },
    };
    ctx.onRoute(() => { s.request = readRequest(ctx.query); s.busy = false; s.returning = false; s.error = ''; draw() });
    draw();
  },
};
