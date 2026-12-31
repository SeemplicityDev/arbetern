import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { EverySubscriptionAnswer, SubscriptionsHeld as Held } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { hasRole } from '../state.js';
import { capital, fmtInt, hasTime, pct, plural, sentence, tok } from '../format.js';
import { STATES, allTokens, moment, sumOf, windowName } from '../lib/subscriptions.js';
import { toast } from '../lib/toast.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { pageHead, sectionHead } from '../parts/layout.js';
import { status } from '../parts/marks.js';
import { ago, person } from '../parts/people.js';
import { couldNotLoad, loading, message, none } from '../parts/states.js';
import { nextSort, sortRows, table } from '../parts/table.js';
import type { Sort } from '../parts/table.js';

const PATH = '/api/subscriptions/people';
const TITLE = 'All subscriptions';
const EVERY = 30000;

interface State {
  data: EverySubscriptionAnswer | null;
  error: ApiError | null;
  sort: Sort | null;
}

interface Handlers {
  sort: (key: string) => void;
  remove: (s: Held) => void;
  retry: () => void;
}

const keyOf = (s: Held) => `${s.person}.${s.provider}`;

function stateCell(s: Held) {
  const [kind, word] = STATES[s.state];
  let more: unknown = hasTime(s.answered_at) ? html`Last answer ${ago(s.answered_at)}` : '';
  if (s.state === 'limited' && s.hold) more = `Until ${moment(s.hold.until)}`;
  else if (s.state === 'down' && s.detail) more = sentence(capital(s.detail));
  return html`${status(kind, word)}
    ${more ? html`<div class="small dim">${more}</div>` : nothing}
    ${(s.models || []).map(m => html`<div class="small dim">Without ${m.model} until ${moment(m.until)}</div>`)}`;
}

function limitsCell(s: Held) {
  const windows = s.windows || [];
  return windows.length
    ? windows.map(w => html`<div>${windowName(w.id)} <span class=${w.used >= 1 ? 'spent' : 'dim'}>${pct(w.used * 100)}</span></div>`)
    : html`<span class="dim">Not reported yet</span>`;
}

function listView(s: State, on: Handlers, confirm: Confirmer) {
  const data = s.data;
  if (!data) {
    return s.error
      ? couldNotLoad({ title: 'The subscriptions could not be read', error: s.error, note: 'Every session goes on as before.', retry: on.retry })
      : loading('everyone’s subscriptions', 4);
  }
  const all = data.subscriptions || [];
  const providers = data.providers || [];
  const at = (sub: Held) => (providers.length > 1 ? `${providers.find(p => p.id === sub.provider)?.name || sub.provider}, connected` : 'Connected');
  const rows = sortRows(all.map(sub => ({ ...sub, took: sumOf(sub.days) })), s.sort, {
    calls: r => r.took.requests || 0,
    tokens: r => allTokens(r.took),
  });
  const head = sectionHead(`${fmtInt(all.length)} of ${plural(data.max, 'subscription')} connected`, 'usage of the last 30 days, in UTC');
  if (!rows.length) return html`${head}${none('Nobody has connected a subscription.')}`;
  return html`${head}
    <div class="table-scroll">${table({
      label: TITLE, rows, key: keyOf, sort: s.sort, onSort: on.sort,
      across: r => confirm.view(keyOf(r)),
      columns: [
        { name: 'Person', head: true, width: '20%', cell: r => html`${person(r.person)}<div class="since small dim">${at(r)} ${ago(r.connected_at)}</div>` },
        { name: 'State', width: '24%', cell: stateCell },
        { name: 'Plan limits', width: '21%', cell: limitsCell },
        { name: 'Model calls', num: true, sort: 'calls', cell: r => html`${fmtInt(r.took.requests)}${r.took.fell_back ? html`<div class="small dim">${fmtInt(r.took.fell_back)} fell back</div>` : nothing}` },
        { name: 'Tokens', num: true, sort: 'tokens', cell: r => tok(allTokens(r.took)) },
        hasRole('access_admin') && { name: 'Remove', quiet: true, num: true, cell: r => html`<button type="button" class="button small danger" @click=${() => on.remove(r)}>Remove</button>` },
      ],
    })}</div>
    <p class="small dim note">Calls that fell back went to the standard API key, because the subscription could not take them.</p>`;
}

export default {
  mount(ctx: PageContext) {
    if (!hasRole('state_viewer')) {
      ctx.render(html`<main class="page">
        ${pageHead({ title: TITLE })}
        ${message({
          kind: 'lock',
          title: 'This page is for state viewers',
          note: html`You do not hold that role, so nothing was asked of the server. An access admin grants roles in the access policy; yours are listed on your <a href="/ui/profile">profile</a>. Your own subscription is under <a href="/ui/subscriptions">Subscriptions</a>.`,
        })}
      </main>`);
      return undefined;
    }

    const s: State = { data: null, error: null, sort: null };
    let removed = 0;
    const draw = () => ctx.render(html`<main class="page">
      ${pageHead({ title: TITLE, note: 'The plans people connected here and how far each one is used. A plan serves the sessions of its owner only, and its token is never shown.' })}
      ${listView(s, on, confirm)}
    </main>`);
    const confirm = confirmer(draw);

    const load = (revalidate = false) => api.swr(PATH, r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) s.data = r.data;
      draw();
    }, { revalidate });

    const on: Handlers = {
      sort: key => { s.sort = nextSort(s.sort, key); draw() },
      remove(sub) {
        confirm.ask(keyOf(sub), {
          title: 'Remove this subscription?',
          note: html`The pod, the token and the usage of ${person(sub.person)} are deleted. Their sessions go on with the standard API key, and they can connect a token again.`,
          yes: 'Remove',
          failed: 'The subscription was not removed.',
          run: async () => {
            await api.del(to('/api/subscriptions/people/{person}/{provider}', { person: sub.person, provider: sub.provider }));
            removed = Date.now();
            if (s.data) s.data = { ...s.data, subscriptions: (s.data.subscriptions || []).filter(o => keyOf(o) !== keyOf(sub)) };
            draw();
            toast('The subscription was removed');
          },
        });
      },
      retry: () => load(true),
    };

    // A read soon after a removal may come from a replica that has not seen it yet.
    ctx.every(EVERY, () => { if (Date.now() - removed >= EVERY) load(true) });
    draw();
    return load();
  },
};
