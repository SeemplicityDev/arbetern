import * as api from '../api.js';
import { byId, escapeHtml, personLabel } from '../dom.js';
import { state } from '../state.js';

const LAPTOP = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="5" width="14" height="10" rx="1.5"/><path d="M3 18.5h18"/></svg>';
const PLATFORMS = { macos: 'macOS', windows: 'Windows', linux: 'Linux' };

let request = null;

// What the app put in the address; the server checks all of it again when the person allows the sign-in.
function readRequest(q) {
  const r = {
    challenge: q.get('challenge') || '', state: q.get('state') || '', port: Number(q.get('port')),
    name: (q.get('name') || '').slice(0, 120), platform: q.get('platform') || '', app_version: q.get('version') || '',
  };
  const ok = /^[A-Za-z0-9_-]{43}$/.test(r.challenge) && /^[A-Za-z0-9_-]{1,128}$/.test(r.state)
    && Number.isInteger(r.port) && r.port >= 1024 && r.port <= 65535;
  return ok ? r : null;
}

function days(hours) {
  const n = Math.round(Number(hours) / 24);
  return n > 0 ? `${n} day${n === 1 ? '' : 's'}` : '';
}

function cardHtml(icon, title, bodyHtml) {
  return `<div class="gate">
      <div class="gate-icon">${icon}</div>
      <h1 class="page-title">${escapeHtml(title)}</h1>
      ${bodyHtml}
    </div>`;
}

function refusedHtml(title, text) {
  return cardHtml(LAPTOP, title, `<p>${escapeHtml(text)}</p><div class="actions"><a class="btn-mini" href="/ui/">Go to the console</a></div>`);
}

function askHtml(r, me, desktop) {
  const app = ['Arbetern', r.app_version, PLATFORMS[r.platform] ? 'for ' + PLATFORMS[r.platform] : ''].filter(Boolean).join(' ');
  const idle = days(desktop.refresh_idle_hours), most = days(desktop.refresh_max_hours);
  return cardHtml(LAPTOP, 'Let the desktop app sign in as you?', `
      <dl class="facts" data-css="margin-top:18px">
        <dt>Device</dt><dd>${escapeHtml(r.name || 'This computer')}<small>${escapeHtml(app)}</small></dd>
        <dt>Signs in as</dt><dd>${escapeHtml(personLabel(me))}<small>${escapeHtml(me.email || '')}</small></dd>
        ${idle ? `<dt>Stays signed in</dt><dd>${escapeHtml(idle)} without use${most ? `<small>${escapeHtml(most)} at most, then you sign in again</small>` : ''}</dd>` : ''}
      </dl>
      <p>The app will do what you can do in this console, and nothing more. You can remove it under Profile at any time.</p>
      <p>You started this from the app on this computer a moment ago. If you did not, cancel.</p>
      <div class="form-error" id="link-error"></div>
      <div class="actions">
        <a class="btn-mini" href="/ui/">Cancel</a>
        <button type="button" class="btn-mini primary" id="link-allow" data-action="link-allow">Allow</button>
      </div>`);
}

export default {
  render(ctx) {
    document.documentElement.dataset.gate = 'link';
    const desktop = state.settings.desktop;
    request = readRequest(ctx.query);
    if (!desktop || desktop.signin !== true) {
      ctx.root.innerHTML = refusedHtml('The desktop app is turned off here', 'This deployment does not accept sign-ins from the desktop app. Whoever runs it can turn that on.');
      return;
    }
    if (!request) {
      ctx.root.innerHTML = refusedHtml('This sign-in link is not valid', 'Start again from the desktop app: it opens this page with what it needs.');
      return;
    }
    ctx.root.innerHTML = askHtml(request, state.me, desktop);
  },

  leave() {
    delete document.documentElement.dataset.gate;
    request = null;
  },

  actions: {
    async 'link-allow'(el) {
      if (!request) return;
      const error = byId('link-error');
      el.disabled = true;
      error.textContent = '';
      try {
        const out = await api.post('/api/desktop/authorizations', request);
        const back = new URL(out.redirect);
        // The server builds the address itself; anything but the app's own listener on this computer is not followed.
        if (back.protocol !== 'http:' || back.hostname !== '127.0.0.1' || back.pathname !== '/callback') throw new Error('The server answered with an address that is not the app on this computer.');
        el.textContent = 'Returning to the app…';
        location.assign(back.href);
      } catch (err) {
        error.textContent = err.message || 'The sign-in could not be started.';
        el.disabled = false;
      }
    },
  },
};
