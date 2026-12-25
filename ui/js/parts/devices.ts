import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { DeviceView } from '../api.gen.js';
import { own } from '../data.js';
import { html, nothing } from '../view.js';
import { fmtDay, fmtDateTime, hasTime } from '../format.js';
import { toast } from '../lib/toast.js';
import { table } from './table.js';
import { loading, couldNotLoad, none } from './states.js';
import { confirmer } from './confirm.js';
import { person, ago } from './people.js';
import { tag } from './layout.js';
import type { PageContext } from '../router.js';

const PLATFORMS: Record<string, string> = { macos: 'macOS', windows: 'Windows', linux: 'Linux' };

interface State {
  devices: DeviceView[] | null;
  error: ApiError | null;
}

/** The desktop apps linked to the console: the caller's own, or everyone's for an access admin. */
export function devicesPanel(ctx: PageContext, { all = false, draw }: { all?: boolean; draw: () => void }): { load: () => Promise<unknown>; view: () => unknown } {
  const s: State = { devices: null, error: null };
  const confirm = confirmer(() => draw());
  const url = to('/api/desktop/devices', all ? { all: '1' } : {});

  const load = () => api.swr(url, r => {
    if (!ctx.alive()) return;
    s.error = r.error || null;
    if (!r.error) s.devices = r.data.devices || [];
    draw();
  }, { revalidate: true });

  function remove(d: DeviceView) {
    confirm.ask(d.id, {
      title: `Remove ${d.name || 'this device'}${all && d.email ? `, linked by ${d.email}` : ''}?`,
      note: d.current ? 'This is the device you are using: the app goes back to its sign-in screen.' : 'The app on that device is signed out and asks to sign in again.',
      yes: 'Remove device',
      failed: 'The device was not removed.',
      run: async () => {
        await api.del(to('/api/desktop/devices/{id}', { id: d.id }));
        toast(`${d.name || 'The device'} was removed`);
        await load();
      },
    });
  }

  const ends = (d: DeviceView) => [d.idle_until, d.expires_at].filter(hasTime).sort()[0];

  function view() {
    if (s.error && !s.devices) {
      return couldNotLoad({ title: 'The devices could not be listed', error: s.error.status === 403 ? null : s.error, note: s.error.status === 403 ? 'This list is for access admins.' : '', retry: load });
    }
    if (!s.devices) return loading('devices', 2);
    if (!s.devices.length) return none(all ? 'Nobody has linked the desktop app.' : 'You have not linked the desktop app. It asks you here, in the browser, the first time it signs in.');
    return html`<div class="table-scroll ${all ? 'devices-of-all' : ''}">${table({
      label: all ? 'Linked desktop apps' : 'Your linked desktop apps',
      rows: s.devices,
      key: d => d.id,
      across: d => confirm.view(d.id),
      columns: [
        { name: 'Device', head: true, cell: d => html`<span class="wrap">${d.name || 'Unnamed device'}</span> ${d.current ? tag('This device') : nothing}` },
        all ? { name: 'Person', width: '23%', cell: d => html`${person(d.person, d.email)}${d.email ? html`<div class="small dim wrap">${d.email}</div>` : nothing}` } : null,
        { name: 'App', width: '116px', cell: d => [own(PLATFORMS, d.platform) || d.platform, d.app_version].filter(Boolean).join(', ') || html`<span class="dim">Not reported</span>` },
        { name: 'Linked', width: '108px', cell: d => ago(d.created_at, 'Not recorded') },
        { name: 'Last used', width: '108px', cell: d => ago(d.last_used_at, 'Not yet') },
        { name: 'Signed in until (UTC)', width: '132px', cell: d => (ends(d) ? html`<span title=${fmtDateTime(ends(d))}>${fmtDay(ends(d))}</span>` : html`<span class="dim">No end</span>`) },
        { name: 'Remove', quiet: true, width: '96px', cell: d => html`<button type="button" class="button small danger" @click=${() => remove(d)}>Remove</button>` },
      ],
    })}</div>
    <p class="small dim">${all
      ? 'Each device signs in as the person who linked it, with that person’s access. Removing one signs it out.'
      : 'A device signs in as you, with your access. Removing one signs it out; the app then asks you to sign in again.'}</p>`;
  }

  return { load, view };
}
