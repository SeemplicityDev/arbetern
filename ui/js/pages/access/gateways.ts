import * as api from '../../api.js';
import type { ApiError } from '../../api.js';
import type { EveryGatewayAnswer, McpgatewayPerson as Person } from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { fmtInt, plural } from '../../format.js';
import { DAYS, inUse, problems, sourceName, sumOf } from '../../lib/gateway.js';
import { reachCatalog } from '../../lib/integrations.js';
import type { ReachCatalog } from '../../lib/integrations.js';
import { sectionHead } from '../../parts/layout.js';
import { status } from '../../parts/marks.js';
import { ago, person } from '../../parts/people.js';
import { couldNotLoad, loading, none } from '../../parts/states.js';
import { nextSort, sortRows, table } from '../../parts/table.js';
import type { Sort } from '../../parts/table.js';
import type { PageContext } from '../../router.js';

const PATH = '/api/gateway/people';
const MOST_READ = 3;

interface State {
  data: EveryGatewayAnswer | null;
  error: ApiError | null;
  catalog: ReachCatalog;
  sort: Sort | null;
}

const clientsCell = (p: Person) => (p.clients || []).map(c => html`<div>${c.name}${c.version ? html` <span class="dim">${c.version}</span>` : nothing}</div>`);

function lastCell(p: Person) {
  const last = p.clients?.[0];
  if (!last) return nothing;
  return inUse(last) ? status('done', 'In use') : html`Used ${ago(last.last_seen)}`;
}

/** Everyone who connected an MCP client of their own: which one, when it was last used and what it read. */
export function gatewaysTab(ctx: PageContext, draw: () => void) {
  const s: State = { data: null, error: null, catalog: new Map(), sort: null };

  const load = (revalidate = false) => api.swr(PATH, r => {
    if (!ctx.alive()) return;
    s.error = r.error || null;
    if (!r.error) s.data = r.data;
    draw();
  }, { revalidate });

  const sort = (key: string) => { s.sort = nextSort(s.sort, key); draw() };

  function readCell(p: Person) {
    const sources = p.sources || [];
    if (!sources.length) return html`<span class="dim">Nothing yet</span>`;
    const rest = sources.length - MOST_READ;
    return html`${sources.slice(0, MOST_READ).map(r => html`<div>${sourceName(s.catalog, r.id)} <span class="dim">${fmtInt(r.calls)}</span></div>`)}${rest > 0 ? html`<div class="small dim">and ${fmtInt(rest)} more</div>` : nothing}`;
  }

  function list() {
    if (!s.data) {
      return s.error
        ? couldNotLoad({ title: 'The connected clients could not be read', error: s.error, retry: () => load(true) })
        : loading('the connected clients', 4);
    }
    const people = s.data.people || [];
    const head = sectionHead(people.length === 1 ? '1 person connected a client' : `${fmtInt(people.length)} people connected a client`, `calls of the last ${DAYS} days, in UTC`);
    if (!people.length) return html`${head}${none('Nobody has connected a client.')}`;
    const rows = sortRows(people.map(p => ({ ...p, sum: sumOf(p.days) })), s.sort, { calls: r => r.sum.calls });
    return html`${head}
      <div class="table-scroll">${table({
        label: 'Connected clients', rows, key: r => r.person, sort: s.sort, onSort: sort,
        columns: [
          { name: 'Person', head: true, width: '18%', cell: r => person(r.person) },
          { name: 'Clients', width: '22%', cell: clientsCell },
          { name: 'State', width: '16%', cell: lastCell },
          { name: 'Read most', width: '24%', cell: readCell },
          { name: 'Calls', num: true, sort: 'calls', cell: r => html`${fmtInt(r.sum.calls)}${problems(r.sum) ? html`<div class="small dim">${problems(r.sum)}</div>` : nothing}` },
        ],
      })}</div>
      <p class="small dim table-note">Each call is in the <a href="/ui/access?tab=audit">audit log</a>. A client is listed for ${plural(DAYS, 'day')} after its last request.</p>`;
  }

  return {
    load() {
      api.swr(['/api/integrations', '/api/mcp'], ([cards, connectors]) => {
        if (!ctx.alive()) return;
        s.catalog = reachCatalog(cards.data, connectors.data);
        draw();
      });
      return load();
    },
    view: () => html`<p class="tab-text">The AI clients people connected to read through arbetern. A client reads with the access of its person and changes nothing.</p>${list()}`,
  };
}
