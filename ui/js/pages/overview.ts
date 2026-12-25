import * as api from '../api.js';
import { to } from '../api.js';
import type { Address, Answer, ApiError, PathOf, Settled } from '../api.js';
import type {
  BillingEvent, BillingRow, BillingSummary, BillingTrendRow, GithubAutomatedPR as Pull, GithubCommitSummary as Commit, MetricsTrendRow, ModelOption,
  PerformanceSummary, SessionsSummary as Summary, WorkflowsWorkflow as Workflow,
} from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing, repeat } from '../view.js';
import { state, hasRole, mayManage, mayStart, windowLabel } from '../state.js';
import { fmtInt, money, money4, moneyTick, tok, plural, pct, fmtDay, fmtTime, hasTime, sessionPath, safeExternalUrl, utcDay, fillDays } from '../format.js';
import { itemPath } from '../lib/automation.js';
import { nextRun } from '../lib/schedule.js';
import * as questions from '../lib/questions.js';
import type { Question } from '../lib/questions.js';
import { kindName, endReason } from '../lib/sessions.js';
import { toolNamer } from '../lib/tools.js';
import type { NamedTool } from '../lib/tools.js';
import { sourceName, sourceParts, ms, userNames, eventSubject, periodOf, trendSpec, windowSelect } from '../lib/usage.js';
import { toast } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { mark, status } from '../parts/marks.js';
import type { MarkKind } from '../parts/marks.js';
import { sectionHead, facts, outLink, tag } from '../parts/layout.js';
import { loading, couldNotLoad, none } from '../parts/states.js';
import { asker } from '../parts/ask.js';
import { table } from '../parts/table.js';
import { person, ago } from '../parts/people.js';
import { questionBand } from '../parts/question.js';
import { plot, splitBar, rankBars } from '../parts/figures.js';

const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const NEEDS_SHOWN = 6;
const ROWS_SHOWN = 6;
const NEXT_RUNS = 5;
const TOP_PEOPLE = 8;
const RECENT = 10;
const COST_DAYS = 7;
const WEEK_MS = 7 * 86400000;
const POLL_MS = 30000;
const QUESTIONS_MS = 20000;

/** Where each list of the setup is read from. */
interface FleetPaths {
  integrations: '/api/integrations';
  connectors: '/api/mcp';
  skills: '/api/skills';
  workflows: '/api/workflows';
  dashboards: '/api/dashboards';
  pulls: '/api/pulls';
  tickets: '/api/tickets';
  projects: '/api/projects';
}

/** A list's name with its address, as one pair for each name, so that what the address answers is kept under that name. */
type FleetSource<K extends keyof FleetPaths = keyof FleetPaths> = { [P in K]: [key: P, url: Address<'GET', FleetPaths[P]>] }[K];

/** The lists of the setup read so far. */
type Fleet = { [K in keyof FleetPaths]?: NonNullable<Answer<'GET', FleetPaths[K]>> };

/** What tells that a workflow or a project stopped or failed. A project has no label, no running mark and no last run. */
type Watched = Pick<Workflow, 'id' | 'name' | 'enabled' | 'disabled_reason' | 'last_error'> & Partial<Pick<Workflow, 'label' | 'running' | 'last_run'>>;

/** A pull request of the open list, which never says when one was merged or closed. */
interface OpenPull extends Pull {
  merged_at?: undefined;
  closed_at?: undefined;
}

/** Something the person looks after that stopped or failed, or a pull request that waits for their answer or their review. */
interface Finding {
  key: string;
  mark: MarkKind;
  title: string;
  at?: string;
  note: string;
  link: { href: string; label: string; out?: boolean };
}

interface State {
  models: ModelOption[];
  /** The open sessions; null until they are read. */
  open: Summary[] | null;
  openError: ApiError | null;
  /** The sessions that ended today. */
  ended: Summary[] | null;
  allOpen: boolean;
  allNeeds: boolean;
  /** The id of the question whose answer is on its way. */
  answering: string;
  usage: BillingSummary | null;
  usageError: ApiError | null;
  perf: PerformanceSummary | null;
  perfError: ApiError | null;
  /** A new window was picked and its figures are not here yet. */
  waiting: boolean;
  /** Thirty days of usage, whatever window is picked. */
  cost: BillingSummary | null;
  fleet: Fleet;
  /** Every list of the setup was answered or failed. */
  fleetRead: boolean;
  changes: Commit[] | null;
  changeError: ApiError | null;
  /** When the page last asked, in milliseconds. */
  now: number;
  draw: () => void;
}

interface Handlers {
  reload: () => void;
  allNeeds: () => void;
  window: () => void;
  answer: (q: Question, approve: boolean) => Promise<void>;
}

const FLEET: FleetSource[] = [['integrations', '/api/integrations'], ['connectors', '/api/mcp'], ['skills', '/api/skills'], ['workflows', '/api/workflows'],
  ['dashboards', '/api/dashboards'], ['pulls', '/api/pulls'], ['tickets', '/api/tickets']];

const byPerson = (s: Summary) => s.kind === 'console' || s.kind === 'thread';
const firstLine = (text: string | undefined) => String(text || '').split('\n').map(l => l.trim()).find(Boolean) || '';
const clip = (text: string, most: number) => (text.length > most ? `${text.slice(0, most - 1).trimEnd()}…` : text);
const sessionLink = (s: Summary) => (sessionPath(s.id) ? html`<a href=${sessionPath(s.id)}>${s.title || 'Untitled session'}</a>` : html`${s.title || 'Untitled session'}`);

// Beside the questions that wait for an answer: the pull requests a project needs an answer on, what stopped or failed
// among the things the person looks after, and the pull requests arbetern opened for them.
function findings(s: State) {
  const out: Finding[] = [];
  const stopped = <T extends Watched>(kind: 'workflow' | 'project', list: T[], path: (x: T) => string, manage: (x: T) => boolean) => list.filter(x => !x.enabled && x.disabled_reason && manage(x)).forEach(x => out.push({
    key: `${kind}-stopped:${x.label || ''}/${x.id}`, mark: 'stopped', title: `${x.name || x.id} paused itself`, note: clip(firstLine(x.disabled_reason), 160),
    link: { href: path(x), label: `Open the ${kind}` },
  }));
  const failed = <T extends Watched>(kind: 'workflow' | 'project', list: T[], path: (x: T) => string, manage: (x: T) => boolean) => list.filter(x => x.enabled && x.last_error && !x.running && manage(x)).forEach(x => out.push({
    key: `${kind}-failed:${x.label || ''}/${x.id}`, mark: 'failed', title: `${x.name || x.id} failed on its last run`, at: x.last_run, note: clip(firstLine(x.last_error), 160),
    link: { href: path(x), label: kind === 'workflow' ? 'See the run' : `Open the ${kind}` },
  }));
  const workflows = s.fleet.workflows || [];
  const projects = s.fleet.projects || [];
  const mine = (w: Workflow) => mayManage('workflows') || mayStart('workflows', w);
  if (mayManage('projects')) {
    projects.forEach(p => ((p.stats && p.stats.waiting) || []).forEach(w => out.push({
      key: `project-waits:${p.id}/${w.repo || ''}#${w.number}`, mark: 'waiting', title: `Answer ${w.repo ? `${w.repo} ` : ''}#${w.number}${w.title ? `, ${w.title}` : ''}`,
      note: w.question ? `${p.name || p.id}: ${clip(firstLine(w.question), 160)}` : `${p.name || p.id} needs an answer on the pull request.`,
      link: { href: safeExternalUrl(w.url), label: 'Open on GitHub', out: true },
    })));
  }
  stopped('workflow', workflows, w => itemPath('workflow', w.label, w.id), mine);
  stopped('project', projects, p => `/ui/project/${p.id}`, () => mayManage('projects'));
  failed('workflow', workflows, w => itemPath('workflow', w.label, w.id), mine);
  failed('project', projects, p => `/ui/project/${p.id}`, () => mayManage('projects'));
  const me = state.me;
  if (!me) return out;
  (s.fleet.pulls || []).filter((p: OpenPull) => !p.draft && !p.merged_at && !p.closed_at && p.origin && p.origin.kind === 'user' && p.origin.id === me.id).forEach(p => out.push({
    key: `pull:${p.repo}#${p.number}`, mark: 'review', title: `Review ${p.repo} #${p.number}, ${p.title}`, at: p.created_at || p.updated_at, note: 'arbetern opened it from your session.',
    link: { href: safeExternalUrl(p.url), label: 'Open on GitHub', out: true },
  }));
  return out;
}

// What is asked is shown whole, as the server worded it from the call: an answer is given to exactly that.
function questionRow(q: Question, on: Handlers, busy: boolean, named: NamedTool) {
  return questionBand(q, {
    named, busy, onAnswer: approve => on.answer(q, approve),
    from: q.sessionTitle ? html`<a href=${sessionPath(q.session) || '/ui/sessions'}>${q.sessionTitle}</a>` : undefined,
  });
}

function findingRow(f: Finding) {
  return html`<div class="need">
    <span class="need-mark">${mark(f.mark, 20)}</span>
    <h3>${f.title}</h3>
    <p class="need-note small dim">${hasTime(f.at) ? html`${ago(f.at)}. ` : nothing}${f.note}</p>
    <div class="actions">${f.link.out
      ? html`<a class="button" href=${f.link.href || '#'} target="_blank" rel="noopener noreferrer">${f.link.label}${icon('external', { size: 15 })}</a>`
      : html`<a class="button" href=${f.link.href || '/ui/'}>${f.link.label}</a>`}</div>
  </div>`;
}

function needsView(s: State, on: Handlers) {
  const asked = questions.list();
  const found = findings(s);
  const count = asked.length + found.length;
  const room = Math.max(0, NEEDS_SHOWN - asked.length);
  const shown = s.allNeeds ? found : found.slice(0, room);
  const namer = toolNamer(s.fleet.integrations || []);
  const title = count ? `${plural(count, 'thing')} ${count === 1 ? 'needs' : 'need'} you` : 'Nothing needs you';
  return html`<h1 class="needs-title" aria-live="polite">${title}</h1>
    ${count ? html`<div class="needs">
      ${repeat(asked, q => q.id, q => questionRow(q, on, s.answering === q.id, namer(q.tool)))}
      ${repeat(shown, f => f.key, findingRow)}
    </div>` : html`<p class="dim">No question waits for your answer, and nothing you look after has failed.</p>`}
    ${found.length > shown.length ? html`<p class="needs-more"><button type="button" class="link" @click=${on.allNeeds}>Show ${found.length - shown.length} more</button></p>` : nothing}`;
}

const who = (s: Summary) => (byPerson(s) ? html`${person(s.opener, s.opener_name)}, ${s.kind === 'thread' ? 'in Slack' : 'in this console'}` : html`${kindName(s.kind)}${s.opener_name ? html`, as ${s.opener_name}` : nothing}`);

function workingView(s: State) {
  const all = html`<a class="link" href="/ui/sessions">All sessions</a>`;
  const head = sectionHead('Working now', null, { id: 'working-title', end: all });
  if (s.openError && !s.open) return html`<section aria-labelledby="working-title">${head}${couldNotLoad({ title: 'The open sessions could not be listed', error: s.openError, note: 'Sessions keep running.' })}</section>`;
  if (!s.open) return html`<section aria-labelledby="working-title">${head}${loading('open sessions', 2)}</section>`;
  const everyone = hasRole('state_viewer');
  const list = s.open.slice().sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)));
  const shown = s.allOpen ? list : list.slice(0, ROWS_SHOWN);
  return html`<section aria-labelledby="working-title">
    ${sectionHead('Working now', list.length ? `${fmtInt(list.length)} open${everyone ? ', from everyone' : ''}` : null, { id: 'working-title', end: all })}
    ${list.length ? html`<ul class="log">${repeat(shown, x => x.id, x => html`<li>
      <span class="log-lead">${mark('working')}</span>
      <div><div class="title">${sessionLink(x)}</div><div class="dim small">${who(x)}</div></div>
      <span class="small">${x.state === 'starting' ? 'Waiting for a pod' : ''}</span>
      <span class="small dim num">${ago(x.created_at)}</span>
    </li>`)}</ul>` : none(everyone ? 'No session is open right now.' : 'You have no open session. Ask above, or mention arbetern in Slack.')}
    ${list.length > shown.length ? html`<p class="needs-more"><button type="button" class="link" @click=${() => { s.allOpen = true; s.draw() }}>Show all ${list.length}</button></p>` : nothing}
  </section>`;
}

function finishedView(s: State) {
  if (!s.ended) return nothing;
  const list = s.ended.slice().sort((a, b) => String(b.ended_at).localeCompare(String(a.ended_at)));
  const shown = list.slice(0, ROWS_SHOWN);
  const failed = list.filter(x => x.state === 'failed').length;
  return html`<section aria-labelledby="finished-title">
    ${sectionHead('Finished today', list.length ? `${plural(list.length, 'session')}${failed ? `, ${failed} failed` : ''}, times in UTC` : null,
      { id: 'finished-title', end: list.length > shown.length ? html`<a class="link" href="/ui/sessions">All ${list.length}</a>` : null })}
    ${list.length ? html`<ul class="log">${repeat(shown, x => x.id, x => html`<li>
      <span class="log-lead">${x.state === 'failed' ? mark('failed') : html`<span class="dim small">${fmtTime(x.ended_at)}</span>`}</span>
      <div><div class="title">${sessionLink(x)}</div><div class="dim small">${who(x)}</div></div>
      <span class="small">${x.state === 'failed' ? 'Failed' : ''}${x.state === 'failed' && x.reason ? ': ' : ''}${endReason(x.reason)}</span>
      <span class="small dim num">${x.state === 'failed' ? fmtTime(x.ended_at) : ''}</span>
    </li>`)}</ul>` : none('No session has ended yet today.')}
  </section>`;
}

function requestsView(s: State) {
  const sum = s.usage;
  if (!sum) return nothing;
  const t = sum.totals || {};
  const points = sum.daily || [];
  return html`<div>
    <h3 id="requests-title">Requests</h3>
    <p class="figure">${fmtInt(t.requests)}</p>
    <p class="dim small">${t.requests ? `${tok(t.total_tokens)} tokens, ${money(t.cost_usd)} estimated, ${windowLabel()}` : `No turn was recorded in the ${windowLabel()}.`}</p>
    ${points.length ? plot(trendSpec({ label: `${periodOf(points)} requests`, name: 'Requests', points, value: (d: BillingTrendRow) => d.counts.requests, height: 190 })) : nothing}
  </div>`;
}

function sourcesView(s: State) {
  const sum = s.usage;
  if (!sum) return nothing;
  const parts = sourceParts(sum.by_source, (r: BillingRow) => r.counts.requests);
  return html`<div>
    <h3>Where requests come from</h3>
    ${parts.length ? splitBar({ label: 'Requests by where they came from', parts }) : none('No requests in this window.')}
  </div>`;
}

function peopleView(s: State) {
  const sum = s.usage;
  if (!sum) return nothing;
  const rows = (sum.by_user || []).filter(r => r.counts.requests > 0).sort((a, b) => b.counts.requests - a.counts.requests);
  return html`<div>
    <h3>Who asks most${rows.length > TOP_PEOPLE ? html` <span class="dim small">top ${TOP_PEOPLE} of ${rows.length}</span>` : nothing}</h3>
    ${rows.length ? rankBars({
      label: 'People by requests', rows: rows.slice(0, TOP_PEOPLE), name: r => person(r.key, r.name), value: r => r.counts.requests,
      note: r => `${tok(r.counts.total_tokens)} tokens, ${money4(r.counts.cost_usd)}`,
    }) : none('No request was made by a person in this window.')}
  </div>`;
}

function perfView(s: State) {
  const head = sectionHead('Response time', windowLabel(), { id: 'perf-title', end: html`<a class="link" href="/ui/performance">Performance</a>` });
  if (s.perfError && !s.perf) return html`<section aria-labelledby="perf-title">${head}${none('The performance figures could not be read.')}</section>`;
  if (!s.perf) return html`<section aria-labelledby="perf-title">${head}${loading('response times', 2)}</section>`;
  const t = s.perf.turns || {};
  const l = t.latency || {};
  if (!l.count) return html`<section aria-labelledby="perf-title">${head}${none('No turn was recorded in this window.')}</section>`;
  const answered = 100 - (l.fail_pct || 0);
  const pending = (s.perf.queue || []).reduce((n, q) => n + (q.pending || 0), 0);
  const down = (s.perf.deps || []).filter(d => !d.healthy).length;
  const points = s.perf.daily || [];
  return html`<section aria-labelledby="perf-title">${head}
    <div class="split-columns">
      <div>
        <p class="figure">${ms(l.p50_ms)}</p>
        <p class="dim small">Median over ${plural(l.count, 'turn')}</p>
        ${facts([
          ['95 of 100 turns answer within', ms(l.p95_ms)],
          ['First round', ms((t.first_response || {}).p50_ms)],
          ['Answered', answered < 90 ? status('failed', pct(answered)) : pct(answered)],
          ['Tool calls a turn', (Number(t.avg_tool_calls) || 0).toFixed(1)],
          ['Time in tools', pct(t.tool_pct)],
          ['Time waiting on the model', pct(t.model_pct)],
          ['Queued work', pending ? plural(pending, 'task') : null],
          ['Optional services skipped', down ? status('failed', fmtInt(down)) : null],
        ])}
      </div>
      <div class="wide">${points.length ? plot(trendSpec({ label: `${periodOf(points)} p95 response time`, name: 'p95 response time', points, value: (d: MetricsTrendRow) => (d.latency && d.latency.count ? d.latency.p95_ms : 0), spans: true, height: 230 })) : nothing}</div>
    </div>
  </section>`;
}

function recentView(s: State) {
  const sum = s.usage;
  if (!sum) return nothing;
  const names = userNames(sum);
  const all = sum.recent || [];
  const rows = all.slice(0, RECENT);
  const whoOf = (e: BillingEvent) => {
    const subject = eventSubject(e);
    if (subject) return html`${subject.name}<div class="small dim">${subject.kind}</div>`;
    return e.user_id ? person(e.user_id, names.get(e.user_id)) : html`<span class="dim">Not recorded</span>`;
  };
  return html`<section aria-labelledby="recent-title">
    ${sectionHead('Recent activity', all.length > rows.length ? `${rows.length} of ${all.length}` : null, { id: 'recent-title', end: html`<a class="link" href="/ui/billing">Usage</a>` })}
    ${rows.length ? html`<div class="table-scroll">${table({
      label: 'Recent activity', rows, key: (e, i) => `${e.at}:${i}`,
      columns: [
        { name: 'When', width: '112px', cell: e => ago(e.at) },
        { name: 'Who', head: true, cell: whoOf },
        { name: 'Team', width: '136px', cell: e => (e.label ? tag(e.label) : html`<span class="dim">None</span>`) },
        { name: 'From', width: '176px', cell: e => sourceName(e.source) },
        { name: 'Tokens', width: '88px', num: true, cell: e => tok(e.total_tokens) },
        { name: 'Cost', width: '96px', num: true, cell: e => money4(e.cost_usd) },
      ],
    })}</div>` : none('No turn has been recorded yet.')}
  </section>`;
}

function usageView(s: State, on: Handlers) {
  const head = sectionHead('Usage', null, { id: 'usage-title', end: html`${windowSelect(on.window)}<a class="link" href="/ui/billing">All figures</a>` });
  if (s.usageError && !s.usage) return html`<section aria-labelledby="usage-title">${head}${couldNotLoad({ title: 'The usage figures could not be read', error: s.usageError, note: 'Sessions and workflows are not affected.', retry: on.reload })}</section>`;
  if (!s.usage) return html`<section aria-labelledby="usage-title">${head}${loading('usage', 3)}</section>`;
  return html`<section aria-labelledby="usage-title" class=${s.waiting ? 'held' : nothing}>${head}
    ${s.usage.estimated_through ? html`<p class="small dim estimated">The split by person and by entry path is estimated for the days up to ${fmtDay(`${s.usage.estimated_through}T00:00:00Z`)}.</p>` : nothing}
    <div class="split-columns"><div class="wide stack">${requestsView(s)}${sourcesView(s)}</div>${peopleView(s)}</div>
  </section>
  ${perfView(s)}
  ${recentView(s)}`;
}

function nextRunsView(s: State) {
  const list = s.fleet.workflows;
  if (!list) return nothing;
  const now = new Date(s.now);
  const runs = list.filter(w => w.enabled && w.cron).map(w => ({ w, at: nextRun(w.cron, hasTime(w.last_run) ? w.last_run : null, now) })).filter((r): r is { w: Workflow; at: Date } => !!r.at)
    .sort((a, b) => a.at.getTime() - b.at.getTime()).slice(0, NEXT_RUNS);
  const when = (at: Date) => {
    const day = at.toISOString().slice(0, 10) === now.toISOString().slice(0, 10) ? '' : at.getTime() - now.getTime() < WEEK_MS ? `${(WEEKDAYS[at.getUTCDay()] ?? '').slice(0, 3)} ` : `${fmtDay(at.toISOString())}, `;
    return `${day}${fmtTime(at.toISOString())}`;
  };
  return html`<section aria-labelledby="next-title">
    ${sectionHead('Next runs', 'UTC', { id: 'next-title' })}
    ${runs.length ? html`<ul>${runs.map(r => html`<li class="next-run small"><a href=${itemPath('workflow', r.w.label, r.w.id) || '/ui/workflows'}>${r.w.name || r.w.id}</a><span class="dim num">${when(r.at)}</span></li>`)}</ul>`
      : none(list.length ? 'No workflow is on a schedule.' : 'No workflows yet.')}
  </section>`;
}

function costView(s: State) {
  if (!s.cost) return nothing;
  const days = fillDays(s.cost.daily, 2 * COST_DAYS, key => ({ key, counts: { cost_usd: 0 } }));
  const last = days.slice(-COST_DAYS);
  const before = days.slice(0, COST_DAYS);
  const sum = (list: typeof days) => list.reduce((n, d) => n + (d.counts.cost_usd || 0), 0);
  const total = sum(last);
  const earlier = sum(before);
  const change = earlier > 0 ? Math.round(((total - earlier) / earlier) * 100) : null;
  const today = utcDay();
  return html`<section aria-labelledby="cost-title">
    ${sectionHead('Cost, last 7 days', null, { id: 'cost-title', end: html`<a class="link" href="/ui/billing">Usage</a>` })}
    <p class="figure">${money(total)}</p>
    <p class="dim small">${change == null ? 'Estimated from model prices.' : change === 0 ? 'The same as the 7 days before.' : `${Math.abs(change)}% ${change > 0 ? 'more' : 'less'} than the 7 days before.`}</p>
    ${plot({
      kind: 'bars', stacked: true, label: 'Cost each day', xAs: 'day', xName: 'Day (UTC)', format: money4, tick: moneyTick, height: 150,
      x: last.map(d => Date.parse(`${d.key}T00:00:00Z`) / 1000),
      series: [
        { name: 'Earlier days', tone: 'quiet', values: last.map(d => (d.key === today ? 0 : d.counts.cost_usd || 0)) },
        { name: 'Today', tone: 'now', values: last.map(d => (d.key === today ? d.counts.cost_usd || 0 : 0)) },
      ],
    })}
  </section>`;
}

const fleetRow = (href: string, name: string, value: string, note: string, bad = false) => html`<li class="next-run small"><span><a href=${href}>${name}</a><span class="dim"> ${note}</span></span><span class="num">${bad ? status('failed', value) : value}</span></li>`;

function fleetView(s: State) {
  const d = s.fleet;
  const rows: unknown[] = [];
  const list = (parts: string[]) => parts.filter(Boolean).join(', ');
  if (d.integrations) {
    const ok = d.integrations.filter(i => i.configured).length;
    rows.push(fleetRow('/ui/integrations', 'Integrations', `${ok} of ${d.integrations.length}`, ok === d.integrations.length ? 'all connected' : `${d.integrations.length - ok} not set up`));
  }
  if (d.connectors) {
    const on = d.connectors.filter(c => c.enabled);
    const failing = on.filter(c => c.last_error).length;
    const tools = on.filter(c => !c.last_error).reduce((n, c) => n + (c.tools || []).length, 0);
    rows.push(fleetRow('/ui/mcp', 'Connectors', `${on.length} of ${d.connectors.length}`, d.connectors.length ? list([tools ? plural(tools, 'tool') : '', failing ? `${failing} failing` : '']) || 'no tools found' : 'none yet', failing > 0));
  }
  if (d.skills) {
    const stored = d.skills.filter(k => k.kind !== 'builtin').length;
    rows.push(fleetRow('/ui/skills', 'Skills', fmtInt(d.skills.length), `${d.skills.length - stored} built in, ${stored} added`));
  }
  if (d.workflows) {
    const on = d.workflows.filter(w => w.enabled).length;
    const failing = d.workflows.filter(w => w.last_error).length;
    const running = d.workflows.filter(w => w.running).length;
    const note = d.workflows.length ? list([running ? `${running} working` : '', failing ? `${failing} failing` : '', d.workflows.length - on ? `${d.workflows.length - on} paused` : '']) || 'all healthy' : 'none yet';
    rows.push(fleetRow('/ui/workflows', 'Workflows', `${on} of ${d.workflows.length}`, note, failing > 0));
  }
  if (d.dashboards) {
    const templates = d.dashboards.filter(x => x.kind === 'prompt' && !x.template_id).length;
    const reports = d.dashboards.filter(x => x.template_id).length;
    const failing = d.dashboards.filter(x => x.last_error).length;
    const note = d.dashboards.length ? list([templates ? plural(templates, 'template') : '', reports ? plural(reports, 'report') : '', failing ? `${failing} failing` : '']) || 'from their sources' : 'none yet';
    rows.push(fleetRow('/ui/dashboards', 'Dashboards', fmtInt(d.dashboards.length), note, failing > 0));
  }
  if (d.projects) {
    const on = d.projects.filter(p => p.enabled).length;
    const failing = d.projects.filter(p => p.last_error || (!p.enabled && p.disabled_reason)).length;
    const working = d.projects.filter(p => p.stats && p.stats.active_sessions > 0).length;
    const open = d.projects.reduce((n, p) => n + ((p.stats && p.stats.prs_open) || 0), 0);
    const waits = d.projects.reduce((n, p) => n + ((p.stats && p.stats.prs_waiting) || 0), 0);
    const note = d.projects.length ? list([working ? `${working} working` : '', open ? plural(open, 'open pull request') : '', waits ? `${waits} waiting for a person` : '', failing ? `${failing} failing` : '']) || 'all quiet' : 'none yet';
    rows.push(fleetRow('/ui/projects', 'Projects', `${on} of ${d.projects.length}`, note, failing > 0));
  }
  if (d.pulls) {
    const drafts = d.pulls.filter(p => p.draft).length;
    const idle = d.pulls.filter(p => s.now - new Date(p.updated_at).getTime() > WEEK_MS).length;
    rows.push(fleetRow('/ui/pulls', 'Pull requests', fmtInt(d.pulls.length), d.pulls.length ? list([drafts ? plural(drafts, 'draft') : '', idle ? `${idle} idle over a week` : '']) || 'waiting for review' : 'none open'));
  }
  if (d.tickets) {
    const urgent = d.tickets.filter(i => /^(highest|high|critical|blocker)$/i.test(i.priority || '')).length;
    const note = d.tickets.length ? (urgent ? `${urgent} high priority` : `${d.tickets.filter(i => i.assigned).length} assigned, ${d.tickets.filter(i => i.reported).length} reported`) : 'none open';
    rows.push(fleetRow('/ui/tickets', 'Tickets', fmtInt(d.tickets.length), note));
  }
  return html`<section aria-labelledby="fleet-title">
    ${sectionHead('At a glance', null, { id: 'fleet-title' })}
    ${rows.length ? html`<ul>${rows}</ul>` : s.fleetRead ? none('Nothing could be read.') : loading('the setup', 3)}
  </section>`;
}

function changeView(s: State) {
  const head = sectionHead('Latest change', null, { id: 'change-title', end: html`<a class="link" href="/ui/changelog">What’s new</a>` });
  if (s.changeError) return html`<section aria-labelledby="change-title">${head}${none(s.changeError.status === 503 ? 'GitHub is not connected, so changes cannot be listed.' : 'The changes could not be read right now.')}</section>`;
  const c = s.changes && s.changes[0];
  if (!s.changes) return nothing;
  if (!c) return html`<section aria-labelledby="change-title">${head}${none('No change was found.')}</section>`;
  return html`<section aria-labelledby="change-title">${head}
    <p class="change-text">${firstLine(c.message)}</p>
    <p class="small dim">${c.author}${hasTime(c.date) ? html`, ${ago(c.date)}` : nothing}, ${outLink(safeExternalUrl(c.url), html`<span class="code">${c.sha}</span>`)}</p>
  </section>`;
}

function paneView(s: State) {
  const now = new Date(s.now);
  return html`<p class="small pane-date"><strong>${WEEKDAYS[now.getUTCDay()]} ${now.getUTCDate()} ${MONTHS[now.getUTCMonth()]}</strong><br><span class="dim">${fmtTime(now.toISOString())} UTC</span></p>
    ${nextRunsView(s)}${costView(s)}${fleetView(s)}${changeView(s)}`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      models: [],
      open: null, openError: null, ended: null, allOpen: false, allNeeds: false, answering: '',
      usage: null, usageError: null, perf: null, perfError: null, waiting: false, cost: null,
      fleet: {}, fleetRead: false, changes: null, changeError: null,
      now: Date.now(), draw: () => {},
    };

    const ask = asker({ draw: () => draw(), go: ctx.go, alive: ctx.alive });
    const draw = () => ctx.render(html`<main class="page">${ask.view(s.models)}${needsView(s, on)}${workingView(s)}${finishedView(s)}${usageView(s, on)}</main>
      <aside class="pane" aria-label="Schedule, cost and setup">${paneView(s)}</aside>`);
    s.draw = draw;

    const show = <P extends PathOf<'GET'>>(url: Address<'GET', P>, take: (r: Settled<Answer<'GET', P>>) => void) => api.swr(url, r => { if (ctx.alive()) { take(r); draw() } });

    function loadUsage() {
      const days = state.days;
      const mine = (r: unknown) => ctx.alive() && days === state.days && r;
      return Promise.all([
        api.swr(to('/api/billing/summary', { days }), r => { if (!mine(r)) return; s.usageError = r.error || null; if (!r.error) s.usage = r.data; s.waiting = false; draw() }),
        api.swr(to('/api/metrics/summary', { days }), r => { if (!mine(r)) return; s.perfError = r.error || null; if (!r.error) s.perf = r.data; draw() }),
      ]);
    }

    function load() {
      s.now = Date.now();
      const fleet = FLEET.concat(state.settings.projects ? [['projects', '/api/projects']] : []);
      return Promise.all([
        loadUsage(),
        show('/api/sessions', r => { s.openError = r.error || null; if (!r.error) s.open = r.data.sessions || [] }),
        show(to('/api/sessions', { day: utcDay() }), r => { if (!r.error) s.ended = r.data.sessions || [] }),
        show(to('/api/billing/summary', { days: 30 }), r => { if (!r.error) s.cost = r.data }),
        show('/api/changes', r => { s.changeError = r.error || null; if (!r.error) s.changes = r.data || [] }),
        show('/api/models', r => { if (!r.error) s.models = r.data.models || [] }),
        Promise.all(fleet.map(<K extends keyof FleetPaths>([key, url]: FleetSource<K>) => show(url, r => { if (!r.error && Array.isArray(r.data)) s.fleet[key] = r.data }))).then(() => { s.fleetRead = true; if (ctx.alive()) draw() }),
      ]);
    }

    const on: Handlers = {
      reload: () => load(),
      allNeeds: () => { s.allNeeds = true; draw() },
      window() {
        s.waiting = true;
        draw();
        loadUsage();
      },
      async answer(q, approve) {
        s.answering = q.id;
        draw();
        try {
          const settled = await questions.answer(q, approve);
          toast(questions.settledText(settled, approve), q.sessionTitle ? { action: { label: 'Open session', run: () => ctx.go(sessionPath(q.session) || '/ui/sessions') } } : undefined);
        } finally {
          s.answering = '';
          if (ctx.alive()) draw();
        }
      },
    };

    ctx.onLeave(questions.onChange(() => { if (ctx.alive()) draw() }));
    ctx.every(POLL_MS, load);
    ctx.every(QUESTIONS_MS, () => questions.refresh().catch(() => {}));
    questions.refresh().catch(() => {});
    draw();
    return load();
  },
};
