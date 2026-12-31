import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { SubscriptionsAnswer, SubscriptionsDay, SubscriptionsInfo as Provider, SubscriptionsState, SubscriptionsView as Subscription, SubscriptionsWindow } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { capital, fillDays, fmtInt, hasTime, millisOf, pct, sentence, tok } from '../format.js';
import { openSheet } from '../lib/sheet.js';
import { DAYS, STATES, allTokens, isToday, moment, readTokens, sumOf, windowName } from '../lib/subscriptions.js';
import { toast } from '../lib/toast.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { selectField, textField, textOf } from '../parts/fields.js';
import { plot, rankBars } from '../parts/figures.js';
import { facts, outLink, pageHead, sectionHead } from '../parts/layout.js';
import { statusBlock } from '../parts/marks.js';
import { ago } from '../parts/people.js';
import { couldNotLoad, firstUse, loading, message, none } from '../parts/states.js';
import { table } from '../parts/table.js';

const PATH = '/api/subscriptions';
const EVERY = 30000;
const EVERY_STARTING = 5000;

interface State {
  data: SubscriptionsAnswer | null;
  error: ApiError | null;
}

interface Handlers {
  connect: () => void;
  replace: (s: Subscription) => void;
  disconnect: (s: Subscription) => void;
  retry: () => void;
}

const INSTEAD = 'your sessions run on the standard API key';

function said(s: Subscription, name: string): Record<SubscriptionsState, string> {
  const until = s.hold ? moment(s.hold.until) : '';
  const limit = s.hold?.window ? `The ${windowName(s.hold.window).toLowerCase()} is used up.` : 'A limit of the plan is used up.';
  return {
    starting: `Its pod is starting and makes one small call to check the token. This takes about a minute. Until then ${INSTEAD}.`,
    active: 'Your sessions run on it. Nobody else’s do.',
    limited: `${limit} Until ${until} ${INSTEAD}.`,
    refused: `${name} does not accept the token any more. Replace it with a new one. Until then ${INSTEAD}.`,
    down: `${s.detail ? sentence(capital(s.detail)) : 'Its pod does not run.'} Until it does, ${INSTEAD}.`,
    gone: `Its pod was removed from the cluster, and the token with it. Replace the token to set it up again. Until then ${INSTEAD}.`,
  };
}

function risk(p: Provider) {
  return message({
    kind: 'alert',
    title: `Connecting a subscription may violate ${p.name}’s terms of service`,
    note: html`${p.terms} ${outLink(p.terms_url, 'Read the terms')}<br><br>What your sessions read, your organization’s data included, then goes to ${p.name} on the terms of your plan and not on those of this deployment.`,
  });
}

function limitsView(s: Subscription) {
  const windows: SubscriptionsWindow[] = s.windows || [];
  return html`<section aria-labelledby="limits-${s.provider}">
    ${sectionHead('Plan limits', hasTime(s.reported_at) ? html`reported ${ago(s.reported_at)}` : null, { id: `limits-${s.provider}`, sub: true })}
    ${windows.length
      ? rankBars({
        label: 'How far each limit of the plan is used', rows: windows, most: 1, format: v => pct(v * 100),
        name: w => windowName(w.id), value: w => w.used, tone: w => (w.used >= 1 ? 'failure' : 'now'),
        note: w => (millisOf(w.resets_at) > Date.now() ? `Resets ${isToday(w.resets_at || '') ? 'at' : 'on'} ${moment(w.resets_at || '')}` : 'Has reset since'),
      })
      : none('The provider reports these with its first answer.')}
    ${windows.length ? html`<p class="small dim note">The limits count everything you do with the plan, also outside arbetern.</p>` : nothing}
  </section>`;
}

interface Span extends SubscriptionsDay {
  name: string;
}

const spans = (days: SubscriptionsDay[]): Span[] =>
  ([['Today', 1], ['Last 7 days', 7], [`Last ${DAYS} days`, DAYS]] as const).map(([name, count]) => ({ name, ...sumOf(days, count) }));

function usageView(s: Subscription, provider: Provider) {
  const id = `usage-${s.provider}`;
  const days = fillDays<SubscriptionsDay & { key: string }>((s.days || []).map(d => ({ ...d, key: d.day })), DAYS, key => ({ key, day: key }));
  const head = sectionHead('Usage', `by your sessions, last ${DAYS} days, in UTC`, { id, sub: true });
  if (!days.some(d => d.requests || d.fell_back)) return html`<section aria-labelledby=${id}>${head}${none('Your sessions have not used it yet.')}</section>`;
  return html`<section aria-labelledby=${id}>${head}
    ${plot({ kind: 'bars', label: 'Tokens a day', x: days.map(d => millisOf(d.day) / 1000), xAs: 'day', xName: 'Day', format: tok, height: 200, series: [{ name: 'Tokens', values: days.map(allTokens), tone: 'now' }] })}
    <div class="table-scroll">${table({
      label: 'Usage of the subscription',
      rows: spans(s.days || []),
      key: r => r.name,
      columns: [
        { name: 'Period', head: true, cell: r => r.name },
        { name: 'Model calls', num: true, cell: r => fmtInt(r.requests) },
        { name: 'Tokens read', num: true, cell: r => tok(readTokens(r)) },
        { name: 'Read from cache', num: true, cell: r => tok(r.cache_read) },
        { name: 'Tokens written', num: true, cell: r => tok(r.output) },
        { name: 'Fell back', num: true, cell: r => fmtInt(r.fell_back) },
      ],
    })}</div>
    <p class="small dim note">Fell back counts the calls that went to the standard API key because the subscription could not take them. A session that has read a sensitive integration always runs on the standard API key, and so do later ones of its Slack thread. ${provider.except}</p>
  </section>`;
}

function subscriptionView(s: Subscription, provider: Provider, on: Handlers, confirm: Confirmer) {
  const [kind, word] = STATES[s.state];
  const id = `subscription-${s.provider}`;
  return html`<section class="subscription" aria-labelledby=${id}>
    ${sectionHead(provider.name, null, {
      id,
      end: html`<button type="button" class="button small" @click=${() => on.replace(s)}>Replace token</button>
        <button type="button" class="button small danger" @click=${() => on.disconnect(s)}>Disconnect</button>`,
    })}
    ${confirm.view(s.provider)}
    <div class="split-columns state">
      <div class="wide" role="status">${statusBlock(kind, word, said(s, provider.name)[s.state])}</div>
      <div>${facts([
        ['Connected', ago(s.connected_at)],
        ['Last answer', ago(s.answered_at, 'None yet')],
        ['Models left out', s.models?.length ? html`${s.models.map(m => html`<div>${m.model} <span class="dim">until ${moment(m.until)}</span></div>`)}<div class="small dim">The plan does not include them or has no more room for them.</div>` : null],
        ['Last problem', s.problem ? html`${sentence(capital(s.problem.detail))} <span class="dim">${ago(s.problem.at)}</span>` : null],
      ])}</div>
    </div>
    ${limitsView(s)}
    ${usageView(s, provider)}
  </section>`;
}

function body(s: State, on: Handlers, confirm: Confirmer) {
  if (!s.data) {
    return s.error
      ? couldNotLoad({ title: 'Your subscriptions could not be read', error: s.error, note: 'Your sessions go on as before.', retry: on.retry })
      : loading('your subscriptions', 3);
  }
  const providers = s.data.providers || [];
  const connected = s.data.subscriptions || [];
  const risks = html`<div class="risks">${providers.map(risk)}</div>`;
  if (!connected.length) {
    return html`${risks}
      ${firstUse({
        title: 'No subscription is connected',
        note: `Your sessions run on the standard API key. Connect your plan and they run on it until one of its limits is reached. Then they go on with the standard key by themselves.`,
        action: html`<button type="button" class="button primary" @click=${on.connect}>Connect a subscription</button>`,
      })}`;
  }
  return html`${connected.map(sub => {
    const provider = providers.find(p => p.id === sub.provider);
    return provider ? subscriptionView(sub, provider, on, confirm) : nothing;
  })}${risks}`;
}

function pageView(s: State, on: Handlers, confirm: Confirmer) {
  const rest = (s.data?.providers || []).length > (s.data?.subscriptions || []).length && (s.data?.subscriptions || []).length > 0;
  return html`<main class="page">
    ${pageHead({
      title: 'Subscriptions',
      note: 'Your own plans at AI providers, which your sessions can run on. Only your sessions use what you connect. Administrators see that you connected it and how far it is used, never the token.',
      actions: rest ? html`<button type="button" class="button" @click=${on.connect}>Connect another</button>` : null,
    })}
    ${body(s, on, confirm)}
  </main>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { data: null, error: null };
    let asked = 0;
    const draw = () => ctx.render(pageView(s, on, confirm));
    const confirm = confirmer(draw);

    const load = (revalidate = false) => {
      asked = Date.now();
      return api.swr(PATH, r => {
        if (!ctx.alive()) return;
        s.error = r.error || null;
        if (!r.error) s.data = r.data;
        draw();
      }, { revalidate });
    };

    // What a write answers is shown as it is: a read right after it may come from a server that has not seen it yet.
    function keep(provider: string, sub: Subscription | null) {
      if (!s.data) return;
      const others = (s.data.subscriptions || []).filter(o => o.provider !== provider);
      s.data = { ...s.data, subscriptions: sub ? [...others, sub] : others };
      asked = Date.now();
      draw();
    }

    function tokenSheet(providers: Provider[], replaces: boolean) {
      const first = providers[0];
      if (!first) return;
      let picked = first;
      const sheet = openSheet({
        title: replaces ? 'Replace the token' : 'Connect a subscription',
        note: replaces ? 'The new token takes over as soon as it is checked. The old one is deleted.' : 'Your sessions run on your plan until one of its limits is reached.',
        page: 'subscriptions',
        saveLabel: replaces ? 'Replace token' : 'Connect',
        view: () => html`
          ${selectField({ name: 'provider', label: 'Provider', value: picked.id, options: providers.map(p => [p.id, p.name]), onChange: id => { picked = providers.find(p => p.id === id) || picked; sheet.redraw() } })}
          ${textField({
            name: 'token', label: 'Token', type: 'password', required: true, code: true, maxlength: 2000, placeholder: `${picked.token_start}…`,
            hint: html`Run <code>${picked.token_command}</code> in a terminal, sign in to your plan in the browser it opens, and paste the token it prints. It is stored only in the pod it runs in, and is never shown again.`,
          })}
          ${risk(picked)}`,
        async save(values) {
          const token = textOf(values, 'token');
          if (!token) throw new Error('Paste a token first.');
          const provider = picked;
          const sub = await api.put(to('/api/subscriptions/{provider}', { provider: provider.id }), { token });
          return () => {
            if (!ctx.alive()) return;
            keep(provider.id, sub);
            toast(replaces ? 'The token was replaced. Its first check is under way.' : `${provider.name} is connected. Its first check is under way.`);
          };
        },
      });
    }

    const providerOf = (sub: Subscription) => (s.data?.providers || []).filter(p => p.id === sub.provider);

    const on: Handlers = {
      connect() {
        const taken = (s.data?.subscriptions || []).map(o => o.provider);
        tokenSheet((s.data?.providers || []).filter(p => !taken.includes(p.id)), false);
      },
      replace(sub) { tokenSheet(providerOf(sub), true) },
      disconnect(sub) {
        const name = providerOf(sub)[0]?.name || sub.provider;
        confirm.ask(sub.provider, {
          title: `Disconnect ${name}?`,
          note: 'Its pod, its token and the usage shown here are deleted. Your sessions go on with the standard API key. To make the token useless everywhere, revoke it in your account at the provider.',
          yes: 'Disconnect',
          failed: 'The subscription was not disconnected.',
          run: async () => {
            await api.del(to('/api/subscriptions/{provider}', { provider: sub.provider }));
            keep(sub.provider, null);
            toast(`${name} was disconnected`);
          },
        });
      },
      retry: () => load(true),
    };

    ctx.every(EVERY_STARTING, () => {
      const starting = (s.data?.subscriptions || []).some(o => o.state === 'starting');
      if (starting || Date.now() - asked >= EVERY) load(true);
    });
    draw();
    return load();
  },
};
