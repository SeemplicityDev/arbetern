import type {
  GitOpsAnswer, McpConnector as Connector, ProjectsConventions as Conventions, ProjectsEvidence as Evidence, ProjectsNote as Note, ProjectsProjectView as ProjectView,
  ProjectsRepo as Repo, ProjectsReview as Review, ProjectsSession as Session, ProjectsSignal as Signal, ProjectsSignalType as SignalType, ProjectsStats as Stats,
  ProjectsTaskView as Task, SkillsSkill as Skill,
} from '../../api.gen.js';
import { html, nothing, repeat, trusted } from '../../view.js';
import { mayManage } from '../../state.js';
import { fmtInt, fmtDateTime, fmtHours, pct, plural, sharePct, hasTime, safeExternalUrl, safeId } from '../../format.js';
import { PROJECT_RUN_AS } from '../../lib/automation.js';
import { renderMarkdownDoc } from '../../lib/markdown.js';
import { icon } from '../../parts/icons.js';
import { sectionHead, facts, outLink } from '../../parts/layout.js';
import { none } from '../../parts/states.js';
import { table } from '../../parts/table.js';
import type { Confirmer } from '../../parts/confirm.js';
import { gitopsFacts, sourceFile } from '../../parts/gitops.js';
import { person, ago } from '../../parts/people.js';
import { slackChannel } from '../../parts/slack.js';
import { LIMITS, limitOf, signalOf, signalKey, sitesOf, repoLabel, repoUrl, spanText, runsEvery } from './model.js';
import { leftFacts } from './work.js';

/** What the pane reads of the page. */
export interface AboutState {
  gitops: GitOpsAnswer | null;
  syncing: boolean;
}

/** What a person can do in the memory and in the pane. */
export interface AboutHandlers {
  showTask: (t: Task) => void;
  addNote: () => void;
  deleteNote: (n: Note) => void;
  sync: () => Promise<void>;
  remove: () => void;
}

const codeText = (text: unknown) => (text ? html`<span class="code wrap">${text}</span>` : '');
const two = (main: unknown, more: unknown) => html`${main}${more ? html`<div class="small dim">${more}</div>` : nothing}`;
const sitesText = (sig: Partial<Signal>) => sitesOf(sig).map(x => String(x).toUpperCase()).join(' and ') || 'None';

const SIGNAL_FACTS: Record<SignalType, (sig: Partial<Signal>) => [string, unknown][]> = {
  datadog: sig => [
    ['Datadog sites', sitesText(sig)],
    ['Query', codeText(sig.query)],
    ['Pattern', sig.pattern ? codeText(sig.pattern) : 'None'],
    ['Group pattern', codeText(sig.group_pattern)],
    ['First scan', `The last ${spanText(sig.lookback || '24h')}`],
  ],
  datadog_metrics(sig) {
    const ev: Partial<Evidence> = sig.evidence || {};
    const over = [sig.threshold ? `a sum over ${fmtInt(sig.threshold)}` : '', sig.share_threshold ? `a share over ${pct(sig.share_threshold * 100)}` : ''].filter(Boolean).join(' or ');
    return [
      ['Datadog sites', sitesText(sig)],
      ['Metric query', codeText(sig.query)],
      ['Kept query', codeText(sig.kept_query)],
      ['Window', `The last ${spanText(sig.window || '48h')}`],
      ['Takes a series with', over || 'No threshold'],
      ['Spare capacity', sig.fill ? 'Goes to the largest series under every threshold' : 'Not used'],
      ['Pattern', codeText(sig.pattern)],
      ['Evidence query', codeText(ev.query)],
      ['Evidence attributes', codeText(Object.entries(ev.attributes || {}).map(([k, v]) => `${k} = ${v}`).join(', '))],
      ['Cause facet', codeText(ev.group_by)],
      ['Sample fields', codeText((ev.fields || []).join(', '))],
    ];
  },
  dependabot: sig => [
    ['Severities', sig.severities && sig.severities.length ? sig.severities.join(', ') : 'All'],
    ['Ecosystems', sig.ecosystems && sig.ecosystems.length ? sig.ecosystems.join(', ') : 'All'],
    ['Pattern', sig.pattern ? codeText(sig.pattern) : 'None'],
  ],
  jira: sig => [
    ['JQL', codeText(sig.query)],
    ['When its pull request merges', sig.done_on_merge ? 'The issue moves to Done' : 'The issue stays as it is'],
  ],
};

// A list that was not read leaves the ids as they are; one that was tells a deleted or turned-off entry apart.
function named(list: readonly { id: string; name?: string; enabled?: boolean }[] | null, ids: string[] | undefined, href?: (id: string) => string) {
  if (!ids || !ids.length) return 'None';
  return html`<span class="tags">${ids.map(id => {
    const found = list ? list.find(x => x.id === id) : null;
    const text = found ? found.name || id : id;
    const more = list && !found ? ' (deleted)' : found && found.enabled === false ? ' (turned off)' : '';
    return html`<span class="tag">${found && href && safeId(id) ? html`<a href=${href(id)}>${text}</a>` : text}${more}</span>`;
  })}</span>`;
}

function conventionRows(c: Conventions | undefined): [string, unknown][] {
  if (!c) return [];
  return [
    ['Tickets', c.ticket ? `${c.ticket.project}, issue type ${c.ticket.issue_type || 'Task'}` : ''],
    ['Branch names', codeText(c.branch)],
    ['Titles', codeText(c.title)],
    ['Titles must match', codeText(c.title_pattern)],
    ['Description', c.description === 'session' ? 'Written by the session' : ''],
    ['Description keeps', codeText((c.description_markers || []).join(', '))],
    ['Labels', (c.labels || []).join(', ')],
  ];
}

/** What a project is set up to do: its goal, its signal, its sessions, its pull requests and its limits. */
export function setupView(p: ProjectView, names: { skills: Skill[] | null; connectors: Connector[] | null }) {
  const sig: Partial<Signal> = p.signal || {}, se: Session = p.session || {}, rv: Partial<Review> = p.review || {};
  const follow = !!rv.follow_up;
  return html`<section aria-labelledby="goal-title">
      ${sectionHead('Goal', 'Every work order starts with it', { id: 'goal-title' })}
      <div class="prose">${trusted(renderMarkdownDoc(p.goal || ''))}</div>
    </section>
    ${p.instructions ? html`<section aria-labelledby="instructions-title">
      ${sectionHead('Instructions', null, { id: 'instructions-title' })}
      <div class="prose">${trusted(renderMarkdownDoc(p.instructions))}</div>
    </section>` : nothing}
    <section aria-labelledby="signal-title">
      ${sectionHead('What it looks for', signalOf(p).option, { id: 'signal-title' })}
      ${leftFacts([...SIGNAL_FACTS[signalKey(sig.type)](sig), ['Runs', runsEvery(p.interval)]])}
    </section>
    <section aria-labelledby="sessions-title">
      ${sectionHead('Sessions', null, { id: 'sessions-title' })}
      ${leftFacts([
        ['Run as', html`${p.run_as || PROJECT_RUN_AS}${p.run_as ? nothing : html` <span class="dim">(the default)</span>`}`],
        ['Model', se.model || 'The cheapest model for standard code work'],
        ['Most turns for one prompt', fmtInt(se.max_turns || 200)],
        ['Skills', named(names.skills, p.skills, id => `/ui/skill/${id}`)],
        ['Connectors', named(names.connectors, p.connectors)],
      ])}
    </section>
    <section aria-labelledby="follow-title">
      ${sectionHead('Pull requests', null, { id: 'follow-title' })}
      ${leftFacts([
        ['After one opens', follow ? 'It is followed: failing checks and review comments get follow-up rounds until it is ready' : 'It is left as the session opened it'],
        ['Opened as', follow ? (rv.draft ? 'A draft, marked ready once nothing is left' : 'Ready for review') : ''],
        ['Follow-up rounds', follow ? `Up to ${fmtInt(rv.max_rounds || 5)} for one pull request` : ''],
        ['Counts as ready after', follow ? `${fmtInt(rv.settle_minutes || 15)} min without anything new` : ''],
        ['Description check', follow ? codeText(rv.description_check) : ''],
        ['Auto-merge', rv.auto_merge ? `Turned on once a ready pull request stays unchanged for ${fmtInt(rv.auto_merge_delay_minutes || 30)} min; merges by ${rv.merge_method || 'squash'}` : 'Off'],
        ['Stands in for code owners', rv.auto_merge ? codeText(rv.code_owner_stand_in) : ''],
        ['Slack channel', p.notify?.slack_channel ? outLink(slackChannel(p.notify.slack_channel), codeText(p.notify.slack_channel)) : 'None'],
        ...conventionRows(p.conventions),
      ])}
    </section>
    <section aria-labelledby="limits-title">
      ${sectionHead('Limits', null, { id: 'limits-title' })}
      ${table({
        label: 'Limits', rows: LIMITS, key: ([key]) => key,
        columns: [
          { name: 'Limit', head: true, cell: ([, label, , , , hint]) => html`${label}<div class="small dim">${hint}</div>` },
          { name: 'In effect', width: '120px', num: true, cell: ([key]) => two(fmtInt(limitOf(p.limits, key)), p.limits?.[key] ? '' : 'The default') },
        ],
      })}
    </section>`;
}

function noteSource(n: Note, p: ProjectView, on: AboutHandlers) {
  const task = n.task ? (p.tasks || []).find(t => t.id === n.task) : null;
  const from = n.source === 'admin' ? (n.by ? html`Written by ${person(n.by)}` : 'Written by an admin') : n.source === 'review' ? 'From the review of a pull request' : 'Learned in a session';
  return html`${from}${hasTime(n.at) ? html`, ${ago(n.at)}` : nothing}${task ? html`. <button type="button" class="link" @click=${() => on.showTask(task)}>Show its task</button>` : nothing}`;
}

/** The notes every work order of a project includes; an admin adds and deletes them. */
export function memoryView(p: ProjectView, on: AboutHandlers, confirm: Confirmer) {
  const notes = p.memory || [];
  const manage = mayManage('projects');
  const add = manage ? html`<button type="button" class="button small" @click=${on.addNote}>${icon('plus', { size: 14, weight: 'bold' })}Add a note</button>` : undefined;
  return html`<section aria-labelledby="memory-title">
    ${sectionHead('Project memory', notes.length ? plural(notes.length, 'note') : null, { id: 'memory-title', end: add })}
    <p class="lead-text small dim">What admins wrote, what sessions learned and what reviewers said when they closed a pull request. Every work order includes these notes, the admins’ first.</p>
    ${notes.length ? html`<ul class="notes">${repeat(notes, n => n.id, n => {
      const key = `note:${n.id}`;
      return html`<li>
        <div class="note-text"><p class="wrap">${n.text}</p><p class="small dim">${noteSource(n, p, on)}</p></div>
        ${manage && n.id ? (confirm.isOpen(key) ? confirm.view(key) : html`<button type="button" class="button small" @click=${() => on.deleteNote(n)}>Delete<span class="visually-hidden"> this note</span></button>`) : nothing}
      </li>`;
    })}</ul>` : none(p.state_error ? 'The notes could not be read.' : 'No notes yet.')}
  </section>`;
}

/** What a project is and what it has done so far, with the steps that end it. */
export function paneView(p: ProjectView, s: AboutState, on: AboutHandlers, confirm: Confirmer) {
  const r: Partial<Repo> = p.repo || {}, st: Partial<Stats> = p.stats || {};
  const managed = p.source === 'gitops';
  const decided = (st.prs_merged || 0) + (st.prs_closed || 0), settled = (st.resolved || 0) + (st.recurred || 0);
  return html`<section aria-labelledby="about-title">
      ${sectionHead('About', null, { id: 'about-title' })}
      ${facts([
        [r.name ? 'Repository' : 'Repositories', r.owner ? outLink(safeExternalUrl(repoUrl(r)), repoLabel(r)) : null],
        ['Base branch', r.name ? r.base_branch || 'Not set' : 'The default of each repository'],
        ['Looks for', signalOf(p).option],
        ['Runs', runsEvery(p.interval)],
        ['Last run', hasTime(p.last_tick) ? ago(p.last_tick) : 'Not yet'],
        ['Runs as', p.run_as || PROJECT_RUN_AS],
        ['Kept in', managed && p.source_ref ? sourceFile(p.source_ref) : null],
        ['Made by', p.created_by ? person(p.created_by) : null],
        ['Created', hasTime(p.created_at) ? fmtDateTime(p.created_at) : null],
        ['Project ID', html`<span class="code wrap">${p.id}</span>`],
      ])}
    </section>
    <section aria-labelledby="sofar-title">
      ${sectionHead('So far', null, { id: 'sofar-title' })}
      ${facts([
        ['Sessions', fmtInt(st.sessions)],
        ['Working now', fmtInt(st.active_sessions)],
        ['Sessions that failed', fmtInt(st.failed_sessions)],
        ['Sessions without a fix', fmtInt(st.no_fix)],
        ['Follow-up rounds', fmtInt(st.rounds)],
        ['Pull requests opened', fmtInt(st.prs_opened)],
        ['Open now', fmtInt(st.prs_open)],
        ['Ready to merge', fmtInt(st.prs_done)],
        ['Merged', fmtInt(st.prs_merged)],
        ['Lines changed', fmtInt(st.lines_changed)],
        ['Closed without a merge', fmtInt(st.prs_closed)],
        [decided ? `Merge rate, ${fmtInt(decided)} decided` : 'Merge rate', sharePct(st.merge_rate, decided)],
        ['Median time to merge', fmtHours(st.median_merge_hours)],
        ['Median session', st.median_session_minutes ? fmtHours(st.median_session_minutes / 60) : null],
        ['Fixes that stayed quiet', fmtInt(st.resolved)],
        ['Fixes that came back', fmtInt(st.recurred)],
        [settled ? `Resolution rate, ${fmtInt(settled)} settled` : 'Resolution rate', sharePct(st.resolution_rate, settled)],
        ['Findings tracked', fmtInt(st.error_groups)],
        ['Waiting in the backlog', fmtInt(st.backlog)],
      ])}
    </section>
    ${managed && s.gitops && s.gitops.enabled ? html`<section aria-labelledby="git-title">
      ${sectionHead('Read from git', null, { id: 'git-title' })}
      ${gitopsFacts('projects', s.gitops, { syncing: s.syncing, onSync: on.sync })}
    </section>` : nothing}
    ${mayManage('projects') && !managed ? (confirm.isOpen('delete') ? confirm.view('delete') : html`<div class="actions end"><button type="button" class="button danger" @click=${on.remove}>Delete project</button></div>`) : nothing}`;
}
