import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { GatewayAnswer, McpgatewayConnection as Connection, McpgatewayDay as Day, McpgatewayIntegration as Integration, SignInHeader } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { errorSentence, fillDays, fmtInt, millisOf, plural, shellQuote } from '../format.js';
import { browserAddress, inDesktop } from '../lib/desktop.js';
import { DAYS, copyWithSignIn, headerLine, inUse, problems, sourceName, sumOf } from '../lib/gateway.js';
import { reachCatalog } from '../lib/integrations.js';
import type { ReachCatalog } from '../lib/integrations.js';
import { logo } from '../lib/logos.js';
import { toast } from '../lib/toast.js';
import { checkField, select } from '../parts/fields.js';
import { plot, rankBars } from '../parts/figures.js';
import { outLink, pageHead, sectionHead } from '../parts/layout.js';
import { status } from '../parts/marks.js';
import { ago } from '../parts/people.js';
import { couldNotLoad, loading, message, none } from '../parts/states.js';
import { table } from '../parts/table.js';

const PATH = '/api/gateway';
const MCP_PATH = '/api/gateway/mcp';
const ON_REQUEST = '?tools=on-request';
const EVERY = 30000;
// The id the access policy knows arbetern's own tools by.
const PLATFORM = 'arbetern';

const CLIENTS = { claude: 'Claude Code', other: 'Another client' };

type ClientKind = keyof typeof CLIENTS;

interface State {
  data: GatewayAnswer | null;
  error: ApiError | null;
  catalog: ReachCatalog;
  client: ClientKind;
  onRequest: boolean;
  copying: boolean;
}

interface Handlers {
  retry: () => void;
  client: (kind: ClientKind) => void;
  onRequest: (on: boolean) => void;
  copy: (what: string, make: (header: SignInHeader) => string) => void;
}

const addressOf = (s: State) => browserAddress(MCP_PATH) + (s.client === 'other' && s.onRequest ? ON_REQUEST : '');

const claudeCommand = (s: State) => (h: SignInHeader) => `claude mcp remove --scope user arbetern
claude mcp add --scope user --transport http arbetern ${shellQuote(addressOf(s))} --header ${shellQuote(headerLine(h))}`;

const otherConfig = (s: State) => (h: SignInHeader) => JSON.stringify({ mcpServers: { arbetern: { type: 'http', url: addressOf(s), headers: { [h.name]: h.value } } } }, null, 2);

const SHOWN: SignInHeader = { name: 'Cookie', value: 'your OAuth header' };

function connectView(s: State, on: Handlers) {
  const head = sectionHead('Connect a client', null, { id: 'connect-title' });
  if (inDesktop()) {
    return html`<section class="wide" aria-labelledby="connect-title">${head}
      ${message({
        kind: 'info',
        title: 'Connect from your browser',
        note: html`A client signs in with the OAuth header of a browser. This app signs in with a key of its own, which connects no client. ${outLink(browserAddress('/ui/gateway'), 'Open this page in your browser')}`,
      })}
    </section>`;
  }
  const claude = s.client === 'claude';
  const make = claude ? claudeCommand(s) : otherConfig(s);
  const tools = (s.data?.integrations || []).reduce((sum, i) => sum + i.tools, 0);
  return html`<section class="wide" aria-labelledby="connect-title">${head}
    <div class="filters">${select({ label: 'Client', value: s.client, options: Object.entries(CLIENTS), onChange: value => on.client(value === 'claude' ? 'claude' : 'other') })}</div>
    <p>${claude
      ? 'Run this in a terminal. It adds arbetern to all your projects. The first line takes out what you added before, and finds nothing the first time.'
      : 'Put this into the MCP settings of your client. If it asks for each part by itself, it needs the address, the transport HTTP and the header.'}</p>
    <pre class="output mono" tabindex="0" aria-label=${claude ? 'The command' : 'The configuration'}>${make(SHOWN)}</pre>
    ${claude ? nothing : checkField({
      name: 'on-request', label: 'Tools on request', checked: s.onRequest, onChange: on.onRequest,
      hint: `For a small model, or a client that takes few tools. It gets two tools that find and call the others, in place of ${tools ? `all ${fmtInt(tools)}` : 'all of them'} at once.`,
    })}
    <div class="actions">
      <button type="button" class="button primary" aria-busy=${s.copying ? 'true' : nothing} @click=${() => on.copy(claude ? 'The command' : 'The configuration', make)}>${claude ? 'Copy the command' : 'Copy the configuration'}</button>
      <button type="button" class="button" @click=${() => on.copy('Your OAuth header', headerLine)}>Copy only the header</button>
    </div>
    ${message({
      kind: 'lock',
      title: 'What you copy signs in as you',
      note: 'The header is the one this browser is signed in with. Whoever holds it can do in this console what you can, until your sign-in expires; signing out does not end it sooner. Then the client stops, and you copy it again here. Keep it out of shared files and chats.',
    })}
  </section>`;
}

function offerView(s: State, data: GatewayAnswer) {
  const all = data.integrations || [];
  const rows = all.filter(i => i.id !== PLATFORM);
  const withheld = (data.withheld || []).map(id => sourceName(s.catalog, id));
  return html`<section aria-labelledby="offer-title">
    ${sectionHead('What it can read', 'with your access', { id: 'offer-title' })}
    <ul class="offer">
      ${rows.map((i: Integration) => html`<li><span class="with-logo">${logo(i.id)}<span>${sourceName(s.catalog, i.id)}</span></span><span class="dim small">${plural(i.tools, 'tool')}</span></li>`)}
      <li><span>${sourceName(s.catalog, 'skills')}</span><span class="dim small">${fmtInt(data.skills)}</span></li>
      <li><span>${sourceName(s.catalog, 'context')}</span></li>
      ${all.length > rows.length ? html`<li><span>Its sessions, workflows, dashboards and guides</span></li>` : nothing}
    </ul>
    ${rows.length || withheld.length ? nothing : html`<p class="small dim">The access policy grants you no integration.</p>`}
    <p class="small dim">Nothing it reads can be changed through it.${withheld.length ? ` Left out: ${withheld.join(', ')}. ${withheld.length === 1 ? 'Its' : 'Their'} data is marked sensitive, and what a client reads goes to its model provider.` : ''}</p>
  </section>`;
}

function clientsView(clients: Connection[]) {
  return html`<section aria-labelledby="clients-title">
    ${sectionHead('Your clients', `last ${DAYS} days`, { id: 'clients-title' })}
    ${clients.length
      ? html`<div class="table-scroll">${table({
        label: 'Your clients', rows: clients, key: c => c.name,
        columns: [
          { name: 'Client', head: true, width: '34%', cell: c => html`${c.name}${c.version ? html` <span class="dim">${c.version}</span>` : nothing}` },
          { name: 'State', width: '22%', cell: c => (inUse(c) ? status('done', 'In use') : html`Used ${ago(c.last_seen)}`) },
          { name: 'First used', width: '22%', cell: c => ago(c.first_seen) },
          { name: 'Calls', num: true, cell: c => html`${fmtInt(c.calls)}${problems(c) ? html`<div class="small dim">${problems(c)}</div>` : nothing}` },
        ],
      })}</div>`
      : none('No client has connected yet. One shows up here with its first request.')}
  </section>`;
}

function usageView(s: State, data: GatewayAnswer) {
  const sources = data.sources || [];
  if (!sources.length) return nothing;
  const days = fillDays<Day & { key: string }>((data.days || []).map(d => ({ ...d, key: d.day })), DAYS, key => ({ key, day: key, calls: 0 }));
  return html`<section aria-labelledby="usage-title">
    ${sectionHead('What your clients read', `${plural(sumOf(data.days).calls, 'call')} in the last ${DAYS} days, in UTC`, { id: 'usage-title' })}
    <div class="split-columns">
      <div class="wide">${plot({ kind: 'bars', label: 'Calls a day', x: days.map(d => millisOf(d.day) / 1000), xAs: 'day', xName: 'Day', format: fmtInt, height: 200, series: [{ name: 'Calls', values: days.map(d => d.calls), tone: 'now' }] })}</div>
      <div>${rankBars({ label: 'Calls by what was read', rows: sources, name: r => sourceName(s.catalog, r.id), value: r => r.calls, note: r => problems(r) || nothing })}</div>
    </div>
  </section>`;
}

function pageView(s: State, on: Handlers) {
  const head = pageHead({ title: 'Gateway', note: 'Your own AI client, such as Claude Code, can read through arbetern what you may read here: the integrations, the skills and what arbetern remembers.' });
  if (!s.data) {
    return html`<main class="page">${head}${s.error ? couldNotLoad({ title: 'The gateway could not be read', error: s.error, retry: on.retry }) : loading('the gateway', 4)}</main>`;
  }
  return html`<main class="page">${head}
    <div class="split-columns connect">${connectView(s, on)}${offerView(s, s.data)}</div>
    ${clientsView(s.data.clients || [])}
    ${usageView(s, s.data)}
  </main>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { data: null, error: null, catalog: new Map(), client: 'claude', onRequest: false, copying: false };
    const draw = () => ctx.render(pageView(s, on));
    const load = (revalidate = false) => api.swr(PATH, r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) s.data = r.data;
      draw();
    }, { revalidate });

    const on: Handlers = {
      retry: () => load(true),
      client: kind => { s.client = kind; draw() },
      onRequest: value => { s.onRequest = value; draw() },
      async copy(what, make) {
        if (s.copying) return;
        s.copying = true;
        draw();
        try {
          await copyWithSignIn(make);
          toast(`${what} was copied, with your sign-in in it`);
        } catch (err) {
          toast(errorSentence(err), { alert: true });
        } finally {
          s.copying = false;
          if (ctx.alive()) draw();
        }
      },
    };

    api.swr(['/api/integrations', '/api/mcp'], ([cards, connectors]) => {
      if (!ctx.alive()) return;
      s.catalog = reachCatalog(cards.data, connectors.data);
      draw();
    });
    ctx.every(EVERY, () => load(true));
    draw();
    return load();
  },
};
