import type {
  ProjectsCandidate as Candidate, ProjectsDay as Day, ProjectsDependency as Dependency, ProjectsGroup as Group, ProjectsIssue as Issue, ProjectsMergeState as MergeState,
  ProjectsPR as PR, ProjectsProject as Project, ProjectsProjectView as ProjectView, ProjectsReviewState as ReviewState, ProjectsRound as Round, ProjectsSample as Sample,
  ProjectsSignalType as SignalType, ProjectsStats as Stats, ProjectsStatus as Status, ProjectsTaskView as Task, ProjectsTrigger as Trigger,
} from '../../api.gen.js';
import { own } from '../../data.js';
import { html, nothing, repeat } from '../../view.js';
import { fmtInt, fmtDateTime, pct, plural, hasTime, fillDays, safeExternalUrl, sessionPath } from '../../format.js';
import { OPENED, MERGED, CLOSED, pullTitle } from '../../lib/pulls.js';
import type { PullSeries } from '../../lib/pulls.js';
import { icon } from '../../parts/icons.js';
import { mark, statusBlock } from '../../parts/marks.js';
import { sectionHead, tag, outLink, fold } from '../../parts/layout.js';
import { none, message } from '../../parts/states.js';
import { table } from '../../parts/table.js';
import { plot } from '../../parts/figures.js';
import { ago } from '../../parts/people.js';
import { slackThreads } from '../../parts/slack.js';
import { SIGNALS, signalOf, groupKind, limitOf, isFinished, checksWord, outcomeWord, taskStanding, pullStanding, pullOf, pullsOf, taskPulls, pullLabel, ownRounds, capacity } from './model.js';
import type { Pulled, TaskPull } from './model.js';

/** What the work views read of the page: the rows that are open, and whether the finished tasks show. */
export interface WorkState {
  open: Set<string>;
  finished: boolean;
}

/** What a person can do in the work views. */
export interface WorkHandlers {
  toggleRow: (key: string) => void;
  toggleFinished: () => void;
}

const WINDOW_DAYS = 30;
const MORE_MOST = 96;

const when = (iso: string | undefined) => (hasTime(iso) ? fmtDateTime(iso) : '');
const upper = (text: string | undefined) => String(text || '').toUpperCase();
const code = (text: unknown) => (text ? html`<span class="code wrap">${text}</span>` : '');
const plain = (n: number) => String(Number(n) || 0);
const dayStart = (d: { key: string }) => Date.parse(`${d.key}T00:00:00Z`) / 1000;
const dailyOf = <B extends { key: string }>(p: Project, blank: (key: string) => B) => fillDays<B | Day & { key: string }>((p.stats?.daily || []).map(d => ({ ...d, key: d.date })), WINDOW_DAYS, blank);

// The line under a status holds one or two lines; the whole text is in the row's details.
function short(text: string | undefined) {
  const t = String(text || '');
  return t.length > MORE_MOST ? `${t.slice(0, MORE_MOST - 1).trimEnd()}…` : t;
}

/** Names with their values next to them, for an area too wide for the facts of a pane. */
export function leftFacts(rows: [unknown, unknown][]) {
  const shown = rows.filter(([, value]) => value != null && value !== '' && value !== nothing);
  return shown.length ? html`<dl class="facts lead">${shown.map(([name, value]) => html`<dt>${name}</dt><dd>${value}</dd>`)}</dl>` : nothing;
}

const block = (title: unknown, text: unknown) => html`<h4 class="type-row">${title}</h4><pre class="output mono">${text}</pre>`;

const tagValue = (t: string) => t.slice(t.indexOf(':') + 1);
const REASONS: Record<string, string> = { share: 'Its share is over the threshold', threshold: 'Its sum is over the threshold', fill: 'Spare capacity' };
const sampleTitle = (x: Sample) => (hasTime(x.at) ? `Sample, ${fmtDateTime(x.at)}` : 'Sample');

// For each kind: its name, its tags, the line under it, its amount, and the line that also says the amount.
const GROUPS: Record<SignalType, (g: Partial<Group>) => { name: string; tags: unknown[]; line: string; amount: string; said: string }> = {
  datadog(g) {
    const line = g.pattern || g.fingerprint || '';
    return { name: g.kind || 'Error', tags: [g.service], line, amount: fmtInt(g.count), said: [g.count ? `${fmtInt(g.count)} ×` : '', line].filter(Boolean).join(' ') };
  },
  datadog_metrics(g) {
    const line = g.cause || own(REASONS, g.reason) || '';
    return { name: (g.tags || []).map(tagValue).join(', '), tags: [upper(g.site)], line, amount: fmtInt(g.count), said: [`Sum ${fmtInt(g.count)}.`, line].filter(Boolean).join(' ') };
  },
  dependabot(g) {
    const d: Partial<Dependency> = g.dependency || {};
    return { name: d.package || 'Package', tags: [d.ecosystem, d.repo], line: d.severity || '', amount: fmtInt(g.count), said: [plural(g.count || 0, 'open alert'), d.severity].filter(Boolean).join(', ') };
  },
  jira(g) {
    const is: Partial<Issue> = g.issue || {};
    return { name: is.key || 'Issue', tags: [is.type], line: is.summary || '', amount: is.priority || '—', said: [is.priority ? `${is.priority}:` : '', is.summary].filter(Boolean).join(' ') };
  },
};

const DETAILS: Record<SignalType, (g: Partial<Group>, owner?: string) => unknown> = {
  datadog: g => html`${leftFacts([
      ['Fingerprint', code(g.fingerprint)], ['Datadog site', upper(g.site)], ['Service', g.service], ['Kind', g.kind], ['Top frame', code(g.frame)],
      ['Count', fmtInt(g.count)], ['First seen', when(g.first_seen)], ['Last seen', when(g.last_seen)],
    ])}
    ${g.pattern ? block('Message pattern', g.pattern) : nothing}
    ${(g.samples || []).map(x => block(sampleTitle(x), [x.message, x.stack].filter(Boolean).join('\n\n')))}`,

  datadog_metrics(g) {
    const tags = (g.tags || []).map((t): [string, string] => (t.includes(':') ? [t.slice(0, t.indexOf(':')), tagValue(t)] : ['Tag', t]));
    const causes = g.causes || [];
    return html`${leftFacts([
        ['Datadog site', upper(g.site)], ...tags,
        ['Sum', fmtInt(Math.round(g.value || 0))], ['Kept', g.kept ? fmtInt(Math.round(g.kept)) : ''], ['Share', g.share ? pct(g.share * 100) : ''],
        ['Picked because', own(REASONS, g.reason)], ['First seen', when(g.first_seen)], ['Last seen', when(g.last_seen)],
      ])}
      ${causes.length ? html`<h4 class="type-row">Most frequent causes, in log lines</h4>
        <ul class="lines small">${causes.map(c => html`<li>${fmtInt(c.count)} × <span class="code wrap">${c.value}</span></li>`)}</ul>` : nothing}
      ${g.evidence_query ? block('Evidence query', g.evidence_query) : nothing}
      ${(g.samples || []).map(x => block(sampleTitle(x), [x.message, x.fields].filter(Boolean).join('\n\n')))}`;
  },

  dependabot(g, owner) {
    const d: Partial<Dependency> = g.dependency || {};
    const base = owner && d.repo ? `https://github.com/${encodeURIComponent(owner)}/${encodeURIComponent(d.repo)}/security/dependabot` : '';
    const alert = (n: number) => (base ? outLink(safeExternalUrl(`${base}/${encodeURIComponent(n)}`), `#${plain(n)}`) : `#${plain(n)}`);
    const all = base ? safeExternalUrl(`${base}?q=${encodeURIComponent(`is:open package:${d.package || ''}`)}`) : '';
    const advisories = d.advisories || [], manifests = d.manifests || [];
    return html`${leftFacts([
        ['Repository', d.repo], ['Package', code(d.package)], ['Ecosystem', d.ecosystem], ['Severity', d.severity], ['Open alerts', fmtInt(g.count)],
        ['First opened', when(g.first_seen)], ['Last seen', when(g.last_seen)],
      ])}
      ${advisories.length ? html`<h4 class="type-row">${plural(advisories.length, 'advisory', 'advisories')}</h4>
        <ul class="lines small">${advisories.map(a => html`<li><span class="code">${a.id}</span>${a.cve ? html` <span class="code">${a.cve}</span>` : nothing} ${tag(a.severity)} ${a.summary || ''}
          <div class="dim">Vulnerable ${a.vulnerable || 'in a range that was not recorded'}; ${a.patched ? `patched in ${a.patched}` : 'no patched release yet'}</div></li>`)}</ul>` : nothing}
      ${manifests.length ? html`<h4 class="type-row">${plural(manifests.length, 'manifest')}</h4>
        <ul class="lines small">${manifests.map(m => {
          const more = (m.count || 0) - (m.alerts || []).length;
          return html`<li><span class="code wrap">${m.path || ''}</span> <span class="dim">${[m.relationship, m.scope].filter(Boolean).join(', ')}</span>
            <div class="alerts">${(m.alerts || []).map(alert)}${more > 0 ? html`<span class="dim">and ${fmtInt(more)} more</span>` : nothing}</div></li>`;
        })}</ul>
        ${all ? html`<p>${outLink(all, 'All open alerts of this package')}</p>` : nothing}` : nothing}`;
  },

  jira(g) {
    const is: Partial<Issue> = g.issue || {};
    return html`${leftFacts([
        ['Issue', outLink(safeExternalUrl(is.url), is.key || 'Issue')], ['Type', is.type], ['Status', is.status], ['Priority', is.priority], ['Labels', (is.labels || []).join(', ')],
        ['Reporter', is.reporter], ['Assignee', is.assignee], ['Created', when(is.created)], ['Updated', when(is.updated)], ['Last seen', when(g.last_seen)],
      ])}
      ${is.summary ? block('Summary', is.summary) : nothing}
      ${is.description ? block('Description, as read for the session', is.description) : nothing}
      ${(is.comments || []).map(c => block([c.author || 'Comment', when(c.created)].filter(Boolean).join(', '), c.body || ''))}`;
  },
};

const groupDetail = (g: Partial<Group>, owner?: string) => DETAILS[groupKind(g)](g, owner);

// amount puts the amount into the line under the name, for a table without a column for it.
function groupCell(g: Partial<Group>, { key, open, on, id = '', amount = false }: { key: string; open: boolean; on: WorkHandlers; id?: string; amount?: boolean }) {
  const v = GROUPS[groupKind(g)](g);
  const line = amount ? v.said : v.line;
  return html`<div class="what"><button type="button" class="toggle" id=${id || nothing} aria-expanded=${open ? 'true' : 'false'} @click=${() => on.toggleRow(key)}>${icon('opens', { size: 16 })}<span>${v.name}</span></button>${v.tags.filter(Boolean).map(tag)}</div>
    ${line ? html`<div class="small dim under">${line}</div>` : nothing}`;
}

const TRIGGERS: Record<Trigger, string> = { checks: 'failing checks', feedback: 'review comments', conflict: 'a conflict with the base branch' };
const ROUND_WORDS: Record<string, string> = { dispatching: 'Starting', running: 'Working', done: 'Done', failed: 'Failed' };
const isLive = (status: Status) => status === 'running' || status === 'dispatching';

function sessionLinks(t: Task) {
  const list = (t.sessions || []).filter(x => sessionPath(x.session_id));
  if (!list.length) return html`<span class="dim">None yet</span>`;
  return html`<ul class="session-list">${list.map(x => html`<li>${isLive(x.status) ? mark('working', 14) : nothing}<a href=${sessionPath(x.session_id)}>${x.round ? `Round ${fmtInt(x.round)}` : 'First run'}</a>${isLive(x.status) ? html`<span class="visually-hidden">, working now</span>` : nothing}</li>`)}</ul>`;
}

function pullCell(t: Task) {
  const pulls = pullsOf(t);
  const ticket = t.ticket ? outLink(safeExternalUrl(t.ticket_url), t.ticket) : nothing;
  if (!pulls.length) return t.ticket ? ticket : html`<span class="dim">None</span>`;
  return html`${pulls.map(c => html`<div>${outLink(safeExternalUrl(c.pr.url), pullLabel(c))}</div>`)}${t.ticket ? html`<div>${ticket}</div>` : nothing}`;
}

function mergeLabel(am: MergeState) {
  if (am.merged_at) return html`Merged by arbetern ${ago(am.merged_at)}`;
  if (am.held) return am.held_by ? `Turned off by ${am.held_by}` : 'Turned off outside arbetern';
  if (am.withdrawing) return 'Being turned off';
  if (am.on) return hasTime(am.enabled_at) ? `On since ${fmtDateTime(am.enabled_at)}` : 'On';
  return hasTime(am.armed_at) ? html`Its delay started ${ago(am.armed_at)}` : '';
}

function roundRow(rd: Round) {
  const o = rd.outcome;
  const why = (rd.trigger || []).map(x => TRIGGERS[x] || x).join(' and ');
  const said = [`for ${why || 'another pull request of its task'}`, rd.replies ? plural(rd.replies, 'answer') : '', rd.turns ? plural(rd.turns, 'turn') : ''].filter(Boolean).join(', ');
  const at = hasTime(rd.finished_at) ? html`ended ${ago(rd.finished_at)}` : hasTime(rd.dispatched_at) ? html`started ${ago(rd.dispatched_at)}` : nothing;
  const href = sessionPath(rd.session_id);
  return html`<li>
    <div class="round-head"><span class="title">${href ? html`<a href=${href}>Round ${fmtInt(rd.n)}</a>` : `Round ${fmtInt(rd.n)}`}</span><span>${o ? outcomeWord(o.status) : own(ROUND_WORDS, rd.status) || rd.status || ''}</span>
      <span class="small dim">${said}${said && at !== nothing ? ', ' : ''}${at}</span></div>
    ${o && o.summary ? html`<p>${o.summary}</p>` : nothing}
    ${rd.error ? html`<pre class="output mono">${rd.error}</pre>` : nothing}
  </li>`;
}

function reviewDetail(rv: ReviewState, title: unknown = 'Follow-through') {
  const am: MergeState = rv.auto_merge || {}, rounds = rv.rounds || [];
  return html`<h4 class="type-row">${title}</h4>
    ${leftFacts([
      ['Checks', checksWord(rv.ci)],
      ['Failing checks', (rv.failed_checks || []).join(', ')],
      ['Review comments to answer', rv.pending ? fmtInt(rv.pending) : ''],
      ['Conflict with the base branch', rv.conflict ? 'Yes' : ''],
      ['Head commit', rv.head ? code(rv.head.slice(0, 7)) : ''],
      ['Marked ready', when(rv.ready_at)],
      ['Ready since', when(rv.done_at)],
      ['Auto-merge', mergeLabel(am)],
      ['Base branch merged in', when(rv.blocker?.aligned_at)],
    ])}
    ${rv.waiting ? html`<h4 class="type-row">${rv.blocker ? 'Why it is blocked' : 'What it waits for'}</h4><p>${rv.waiting}</p>` : nothing}
    ${am.note ? html`<h4 class="type-row">Auto-merge</h4><p>${am.note}</p>` : nothing}
    ${rounds.length ? html`<h4 class="type-row">Follow-up rounds</h4><ul class="rounds">${rounds.map(roundRow)}</ul>` : nothing}`;
}

const linesOf = (pr: Partial<PR>) => (pr.additions || pr.deletions ? `+${fmtInt(pr.additions)} −${fmtInt(pr.deletions)}` : '');

function pullDetail(task: Task, change: Pulled) {
  const st = pullStanding({ task, change });
  return html`<h4 class="type-row">${outLink(safeExternalUrl(change.pr.url), `Pull request ${pullLabel(change)}`)} <span class="small dim">${st.word}</span></h4>
    ${leftFacts([
      ['Title', change.pr.title],
      ['Branch', code(change.branch)],
      ['Base branch', change.base_branch],
      ['Lines changed', linesOf(change.pr)],
    ])}
    ${change.review ? reviewDetail(change.review, `Follow-through of ${pullLabel(change)}`) : nothing}`;
}

function taskDetail(p: Project, t: Task) {
  const o = t.outcome, pr: Partial<PR> = t.pr || {}, g: Partial<Group> = t.group || {};
  const said = o ? [outcomeWord(o.status), when(o.reported_at)].filter(Boolean).join(', ') : '';
  const pulls = pullsOf(t), several = pulls.length > 1;
  return html`<div class="detail">
    ${t.error ? block('Error', t.error) : nothing}
    ${o && (o.title || o.summary) ? html`<h4 class="type-row">Session report${said ? html` <span class="small dim">${said}</span>` : nothing}</h4>
      ${o.title ? html`<p class="title">${o.title}</p>` : nothing}${o.summary ? html`<p>${o.summary}</p>` : nothing}` : nothing}
    ${o && o.testing ? html`<h4 class="type-row">Testing</h4><p>${o.testing}</p>` : nothing}
    ${o && o.question ? html`<h4 class="type-row">Decision asked</h4><p>${o.question}</p>` : nothing}
    ${several ? pulls.map(c => pullDetail(t, c)) : t.review ? reviewDetail(t.review) : nothing}
    <h4 class="type-row">Task</h4>
    ${leftFacts([
      ['Task ID', code(t.id)],
      ['Repository', several ? pulls.map(c => c.repo).filter(Boolean).join(', ') : t.repo],
      ['Base branch', !several && t.repo ? t.base_branch : ''],
      ['Branch', several ? '' : code(t.branch || (o && o.branch))],
      ['Ticket', t.ticket ? outLink(safeExternalUrl(t.ticket_url), t.ticket) : ''],
      ['Notices in Slack', slackThreads(t.posts)],
      ['Attempt', `${fmtInt(t.attempt || 1)} of ${fmtInt(limitOf(p.limits, 'max_attempts'))}`],
      ['First session ended with', t.exit_reason],
      ['Turns', t.turns ? fmtInt(t.turns) : ''],
      ['Started', when(t.dispatched_at)],
      ['Finished', when(t.finished_at)],
      ['Lines changed', several ? '' : linesOf(pr)],
      ['Lessons recorded', t.learnings ? fmtInt(t.learnings) : ''],
    ])}
    <h4 class="type-row">${SIGNALS[groupKind(g)].noun}</h4>
    ${groupDetail(g, p.repo?.owner)}
  </div>`;
}

const columnName = (name: unknown) => html`<th scope="col"><span class="column-name">${name}</span></th>`;

function taskRows(p: Project, t: Task, s: WorkState, on: WorkHandlers) {
  const key = `t:${t.id}`;
  const open = s.open.has(key);
  const st = taskStanding(t);
  return html`<tr class=${open ? 'open' : nothing}>
      <th scope="row">${groupCell(t.group || {}, { key, open, on, id: `task-${t.id}`, amount: true })}${t.attempt > 1 ? html`<div class="small dim under">Attempt ${fmtInt(t.attempt)} of ${fmtInt(limitOf(p.limits, 'max_attempts'))}</div>` : nothing}</th>
      <td>${statusBlock(st.mark, st.word, short(st.more))}</td>
      <td>${sessionLinks(t)}</td>
      <td>${pullCell(t)}</td>
      <td>${ago(t.updated_at, 'Not recorded')}</td>
    </tr>
    ${open ? html`<tr class="more"><td colspan="5">${taskDetail(p, t)}</td></tr>` : nothing}`;
}

function taskTable(p: Project, tasks: Task[], s: WorkState, on: WorkHandlers, label: string) {
  return html`<div class="table-scroll"><table class="table work" aria-label=${label}>
    <colgroup><col><col class="c-status"><col class="c-sessions"><col class="c-pull"><col class="c-when"></colgroup>
    <thead><tr>${[signalOf(p).noun, 'Status', 'Sessions', 'Pull request', 'Updated'].map(columnName)}</tr></thead>
    <tbody>${repeat(tasks, t => t.id, t => taskRows(p, t, s, on))}</tbody>
  </table></div>`;
}

/** The pull requests that need an answer from a person. */
export const waitingPulls = (p: ProjectView) => taskPulls(p.tasks || []).filter(pull => pull.task.status === 'pr_open' && pullStanding(pull).is === 'waiting');

/** The tasks of a project: those still open, and behind a fold those that ended. */
export function workView(p: ProjectView, s: WorkState, on: WorkHandlers) {
  const tasks = p.tasks || [], st: Partial<Stats> = p.stats || {};
  if (!tasks.length) {
    return html`<section aria-labelledby="work-title">${sectionHead('Tasks', null, { id: 'work-title' })}${none(p.state_error ? 'The tasks could not be read.'
      : (st.sessions || 0) + (st.failed_sessions || 0) > 0
        ? `No open or recent tasks. Finished tasks leave this list ${plural(limitOf(p.limits, 'task_retention_days'), 'day')} after they end; the figures still count them.`
        : `No sessions started yet. When ${signalOf(p).finds} and the limits allow, its task shows up here.`)}</section>`;
  }
  const open = tasks.filter(t => !isFinished(t)), finished = tasks.filter(isFinished);
  const working = open.filter(t => taskStanding(t).is === 'working').length;
  const counts = new Map<string, number>();
  finished.forEach(t => { const word = taskStanding(t).word; counts.set(word, (counts.get(word) || 0) + 1) });
  const said = [...counts].map(([word, n]) => `${fmtInt(n)} ${word.toLowerCase()}`).join(', ');
  return html`<section aria-labelledby="work-title">
    ${sectionHead('Open tasks', open.length ? `${plural(open.length, 'task')}${working ? `, ${fmtInt(working)} with a session working` : ''}` : null, { id: 'work-title' })}
    ${open.length ? taskTable(p, open, s, on, 'Open tasks') : none('No task is open right now.')}
    ${finished.length ? html`<div class="finished">
      <div class="fold-line">${fold({ open: s.finished, text: plural(finished.length, 'finished task'), onToggle: on.toggleFinished })}<span class="small dim">${said}</span></div>
      ${s.finished ? taskTable(p, finished, s, on, 'Finished tasks') : nothing}
    </div>` : nothing}
  </section>`;
}

function roundsCell(c: Pulled, p: Project) {
  const used = ownRounds(c.review).length;
  return used ? `${fmtInt(used)} of ${fmtInt(p.review?.max_rounds || 5)}` : html`<span class="dim">None</span>`;
}

/** The pull requests of a project's tasks, with how many it opened and merged each day. */
export function pullsView(p: ProjectView) {
  const days = dailyOf(p, key => ({ key, opened: 0, merged: 0, closed: 0 }));
  const sum = (series: PullSeries) => days.reduce((n, d) => n + series.of(d), 0);
  const series = [OPENED, MERGED, CLOSED].filter(x => x !== CLOSED || sum(CLOSED) > 0);
  const rows: TaskPull[] = taskPulls(p.tasks || [])
    .sort((a, b) => Number(isFinished(a.task)) - Number(isFinished(b.task)) || (Date.parse(b.change.pr.created_at) || 0) - (Date.parse(a.change.pr.created_at) || 0));
  return html`<section aria-labelledby="pulls-chart-title">
      ${sectionHead('Pull requests each day', `Last ${WINDOW_DAYS} days (UTC): ${fmtInt(sum(OPENED))} opened, ${fmtInt(sum(MERGED))} merged`, { id: 'pulls-chart-title' })}
      ${sum(OPENED) + sum(MERGED) + sum(CLOSED) > 0 ? plot({
        kind: 'bars', label: 'Pull requests each day', xAs: 'day', xName: 'Day (UTC)', height: 220, x: days.map(dayStart),
        series: series.map(x => ({ name: x.name, slot: x.slot, values: days.map(x.of) })),
      }) : none(`No pull request was opened, merged or closed in the last ${WINDOW_DAYS} days.`)}
    </section>
    <section aria-labelledby="pulls-title">
      ${sectionHead('Pull requests of its tasks', 'Opened for this project by its sessions', { id: 'pulls-title', end: html`<a class="link" href="/ui/pulls">Every open pull request</a>` })}
      ${rows.length ? html`<div class="table-scroll">${table({
        label: 'Pull requests of this project', rows, key: row => `${row.task.id}:${row.change.repo || ''}`,
        columns: [
          { name: 'Pull request', head: true, cell: row => pullTitle(pullOf(row.change, p)) },
          { name: 'Status', width: '30%', cell: row => { const st = pullStanding(row); return statusBlock(st.mark, st.word, short(st.more)) } },
          { name: 'Rounds', width: '11%', cell: row => roundsCell(row.change, p) },
          { name: 'Lines', width: '13%', num: true, cell: row => linesOf(row.change.pr) || html`<span class="dim">Not counted</span>` },
          { name: 'Opened', width: '14%', cell: row => ago(row.change.pr.created_at, 'Not recorded') },
        ],
      })}</div>` : none(p.state_error ? 'The pull requests could not be read.' : 'None of its open or recent tasks has a pull request.')}
    </section>`;
}

function heldBy(cap: ReturnType<typeof capacity>) {
  const out: string[] = [];
  if (cap.open.used >= cap.open.most) out.push(`${fmtInt(cap.open.used)} of ${plural(cap.open.most, 'pull request')} ${cap.open.most === 1 ? 'is' : 'are'} open or starting.`);
  if (cap.active.used >= cap.active.most) out.push(`${fmtInt(cap.active.used)} of ${plural(cap.active.most, 'session')} ${cap.active.most === 1 ? 'is' : 'are'} working.`);
  if (cap.day.used >= cap.day.most) out.push(`Today’s ${plural(cap.day.used, 'session')}, follow-up rounds included, reached the daily cap of ${fmtInt(cap.day.most)}; new work starts again at 00:00 UTC.`);
  return out;
}

function backlogRows(c: Candidate, p: Project, s: WorkState, on: WorkHandlers) {
  const g: Partial<Group> = (c && c.group) || {};
  const key = `g:${g.fingerprint || ''}`;
  const open = s.open.has(key);
  return html`<tr class=${open ? 'open' : nothing}>
      <th scope="row">${groupCell(g, { key, open, on })}</th>
      <td class="num">${GROUPS[groupKind(g)](g).amount}</td>
      <td>${ago(g.first_seen, 'Not recorded')}</td>
      <td>${ago(g.last_seen, 'Not recorded')}</td>
    </tr>
    ${open ? html`<tr class="more"><td colspan="4"><div class="detail">${groupDetail(g, p.repo?.owner)}</div></td></tr>` : nothing}`;
}

/** What waits for a session, what holds new work back, and the sessions of each day against the daily cap. */
export function backlogView(p: ProjectView, s: WorkState, on: WorkHandlers) {
  const backlog = p.backlog || [], kind = signalOf(p);
  const cap = capacity(p, p.tasks || []);
  const held = p.enabled ? heldBy(cap) : ['The project is paused.'];
  const total = Math.max(p.stats?.backlog || 0, backlog.length);
  const days = dailyOf(p, key => ({ key, sessions: 0 }));
  return html`<section aria-labelledby="backlog-title">
      ${sectionHead('Waiting for a session', backlog.length ? (total > backlog.length ? `The first ${fmtInt(backlog.length)} of ${fmtInt(total)}` : plural(backlog.length, 'finding')) : null, { id: 'backlog-title' })}
      ${backlog.length && held.length ? message({ kind: 'clock', title: 'New work is held back', note: held.join(' ') }) : nothing}
      ${backlog.length ? html`<div class="table-scroll"><table class="table backlog" aria-label="Backlog">
        <colgroup><col><col class="c-count"><col class="c-when"><col class="c-when"></colgroup>
        <thead><tr>${columnName(kind.noun)}<th scope="col" class="num"><span class="column-name">${kind.count}</span></th>${['First seen', 'Last seen'].map(columnName)}</tr></thead>
        <tbody>${repeat(backlog, c => c?.group?.fingerprint, c => backlogRows(c, p, s, on))}</tbody>
      </table></div>` : none(p.state_error ? 'The backlog could not be read.' : 'Nothing is waiting for a session.')}
    </section>
    <section aria-labelledby="capacity-title">
      ${sectionHead('Room for new work', 'As of the last run', { id: 'capacity-title' })}
      ${leftFacts([
        ['Pull requests open or starting', `${fmtInt(cap.open.used)} of ${fmtInt(cap.open.most)}`],
        ['Sessions working', `${fmtInt(cap.active.used)} of ${fmtInt(cap.active.most)}`],
        ['Sessions today (UTC)', `${fmtInt(cap.day.used)} of ${fmtInt(cap.day.most)}`],
      ])}
    </section>
    <section aria-labelledby="sessions-chart-title">
      ${sectionHead('Sessions each day', `Last ${WINDOW_DAYS} days (UTC), follow-up rounds included`, { id: 'sessions-chart-title' })}
      ${days.some(d => d.sessions > 0) ? plot({
        kind: 'bars', label: 'Sessions each day', xAs: 'day', xName: 'Day (UTC)', height: 200, x: days.map(dayStart),
        series: [{ name: 'Sessions', tone: 'now', values: days.map(d => d.sessions || 0) }],
        limit: { name: 'Daily cap', value: cap.day.most },
      }) : none(`No session started in the last ${WINDOW_DAYS} days.`)}
    </section>`;
}
