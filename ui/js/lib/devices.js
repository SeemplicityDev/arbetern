import * as api from '../api.js';
import { byId, escapeHtml, errorHtml, emptyHtml, dataTable, fmtDateTime, timeAgo, hasTime, tagHtml } from '../dom.js';
import { uiConfirm, uiError } from './dialog.js';
import { personHtml } from './people.js';

const PLATFORMS = { macos: 'macOS', windows: 'Windows', linux: 'Linux' };

const view = { ctx: null, all: false, devices: [] };

const urlOf = all => '/api/desktop/devices' + (all ? '?all=1' : '');

function whenCell(iso, never) {
  return hasTime(iso) ? `<td class="muted" title="${escapeHtml(fmtDateTime(iso))}">${escapeHtml(timeAgo(iso))}</td>` : `<td class="muted">${escapeHtml(never)}</td>`;
}

function rowHtml(d) {
  const app = [PLATFORMS[d.platform] || d.platform, d.app_version].filter(Boolean).join(' · ');
  const ends = [d.idle_until, d.expires_at].filter(hasTime).sort()[0];
  return `<td><strong>${escapeHtml(d.name || 'Unnamed device')}</strong> ${d.current ? tagHtml('this device', 'console') : ''}<span class="sub mono">${escapeHtml(d.id)}</span></td>
    ${view.all ? `<td>${personHtml(d.person, d.email)}${d.email ? `<span class="sub">${escapeHtml(d.email)}</span>` : ''}</td>` : ''}
    <td class="muted">${escapeHtml(app || '—')}</td>
    ${whenCell(d.created_at, '—')}
    ${whenCell(d.last_used_at, 'not yet')}
    <td class="muted" title="${escapeHtml(ends ? fmtDateTime(ends) : '')}">${ends ? escapeHtml(new Date(ends).toLocaleDateString()) : '—'}</td>
    <td><div class="actions"><button type="button" class="btn-mini danger" data-action="device-remove" data-id="${escapeHtml(d.id)}">Remove</button></div></td>`;
}

function paint() {
  const el = byId('devices-body');
  if (!el) return;
  const headers = ['Device', ...(view.all ? ['Person'] : []), 'App', 'Linked', 'Last used', 'Signed in until', ''];
  const none = view.all ? 'Nobody has linked the desktop app.' : 'You have not linked the desktop app. It asks you here, in the browser, the first time it signs in.';
  dataTable(el, none, headers, view.devices, rowHtml);
}

/** The body of a devices panel; loadDevices fills it. */
export function devicesHtml(all) {
  return `<div id="devices-body" class="scroll-x">${emptyHtml('Loading…')}</div>
    <div class="rows-note">${all
    ? 'Each device signs in as the person who linked it, with that person\'s access. Removing one signs it out.'
    : 'A device signs in as you, with your access. Removing one signs it out; the app then asks you to sign in again.'}</div>`;
}

/** Reads the caller's devices, or everyone's for an access admin, into the panel. */
export function loadDevices(ctx, all) {
  view.ctx = ctx;
  view.all = !!all;
  return api.swr(urlOf(all), r => {
    const el = ctx.alive() && byId('devices-body');
    if (!el) return;
    if (r.error) {
      el.innerHTML = errorHtml(r.error, r.error.status === 403 ? 'The server refused: this list is for access admins.' : 'The devices could not be listed.');
      return;
    }
    view.devices = r.data.devices || [];
    paint();
  }, { revalidate: true });
}

export const deviceActions = {
  async 'device-remove'(el) {
    const d = view.devices.find(x => x.id === el.dataset.id);
    if (!d) return;
    const whose = view.all && d.email ? ` of ${d.email}` : '';
    const what = d.current
      ? 'This is the device you are using: the app goes back to its sign-in screen.'
      : 'The app on that device is signed out and asks to sign in again.';
    if (!(await uiConfirm(what, { title: `Remove “${d.name || d.id}”${whose}?`, tone: 'danger', okLabel: 'Remove' }))) return;
    try {
      await api.del('/api/desktop/devices/' + encodeURIComponent(d.id));
    } catch (err) {
      await uiError('The device was not removed', err);
    }
    if (view.ctx && view.ctx.alive()) await loadDevices(view.ctx, view.all);
  },
};
