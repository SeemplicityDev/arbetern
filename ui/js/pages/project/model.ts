import type {
  ProjectsChange as Change, ProjectsCiStatus as CiStatus, ProjectsGroup as Group, ProjectsLimits as Limits, ProjectsMergeState as MergeState, ProjectsNotify as Notify,
  ProjectsOutcome as Outcome, ProjectsOutcomeStatus as OutcomeStatus, ProjectsPR as PR, ProjectsProject as Project, ProjectsRepo as Repo,
  ProjectsReview as Review, ProjectsReviewState as ReviewState, ProjectsSession as Session, ProjectsSignal as Signal, ProjectsSignalType as SignalType, ProjectsStats as Stats,
  ProjectsStatus as Status, ProjectsTaskView as Task,
} from '../../api.gen.js';
import { keysOf, own } from '../../data.js';
import { plural, hasTime } from '../../format.js';
import { spanSeconds, secondsText, everyText } from '../../lib/schedule.js';
import type { MarkKind } from '../../parts/marks.js';

interface SignalKind {
  option: string;
  noun: string;
  /** Heads the column of a finding's amount. */
  count: string;
  finds: string;
  reads: string;
  /** Whether it reads Datadog sites. */
  datadog: boolean;
  /** What its query is called; a kind without one takes no query. */
  query?: string;
}

/** What each kind of signal is called, and what a project of that kind does on a run. */
export const SIGNALS: Record<SignalType, SignalKind> = {
  datadog: { option: 'Errors in Datadog logs', noun: 'Error group', count: 'Count', finds: 'the query finds an error group', reads: 'scans Datadog', datadog: true, query: 'Datadog query' },
  datadog_metrics: { option: 'Datadog metric series over a threshold', noun: 'Series', count: 'Sum', finds: 'the query finds a series over its threshold', reads: 'scans Datadog', datadog: true, query: 'Datadog query' },
  dependabot: { option: 'Open Dependabot alerts', noun: 'Vulnerable dependency', count: 'Alerts', finds: 'Dependabot reports an open alert', reads: 'reads the open Dependabot alerts', datadog: false },
  jira: { option: 'Jira issues a query finds', noun: 'Jira issue', count: 'Priority', finds: 'the query finds an issue', reads: 'runs the Jira query', datadog: false, query: 'JQL query' },
};

// As on the server: an unknown or missing type is Datadog logs, and a group's kind follows its own shape.
const isSignalType = (type: string | undefined): type is SignalType => Object.hasOwn(SIGNALS, type || '');
export const signalKey = (type: string | undefined): SignalType => (isSignalType(type) ? type : 'datadog');
export const signalOf = (p: Pick<Project, 'signal'>) => SIGNALS[signalKey(p.signal?.type)];
export const groupKind = (g: Partial<Group>): SignalType => (g.dependency ? 'dependabot' : g.issue ? 'jira' : Array.isArray(g.tags) && g.tags.length > 0 ? 'datadog_metrics' : 'datadog');

export const SEVERITIES = ['critical', 'high', 'medium', 'low'];
export const SITES: [key: string, name: string][] = [['us', 'US'], ['eu', 'EU']];
export const MERGE_METHODS = ['squash', 'rebase', 'merge'];

export type Limit = [key: keyof Limits, name: string, least: number, most: number, byDefault: number, means: string];

/** Each limit: its key, its name, the least and the most it takes, its default and what it means. */
export const LIMITS: Limit[] = [
  ['max_open_prs', 'Open pull requests', 1, 20, 3, 'Sessions that are starting or working count too.'],
  ['max_active_sessions', 'Sessions at once', 1, 5, 1, 'Follow-up rounds count too.'],
  ['max_sessions_per_day', 'Sessions a day', 1, 48, 6, 'A UTC day, rounds included. Once it is reached only follow-up rounds start.'],
  ['max_attempts', 'Attempts for one finding', 1, 5, 2, 'A fix whose problem comes back gets a fresh count.'],
  ['cooldown_hours', 'Cooldown, hours', 1, 720, 72, 'The wait after a closed pull request or a session without a fix.'],
  ['session_timeout_minutes', 'Session timeout, minutes', 30, 600, 240, 'The longest one session may run.'],
  ['recurrence_grace_hours', 'Grace after a merge, hours', 0, 168, 24, 'The time a deploy takes: the problem seen in it does not count as back.'],
  ['recurrence_window_hours', 'Quiet hours until resolved', 24, 720, 168, 'A merged fix whose problem stays away this long is resolved.'],
  ['task_retention_days', 'Keep finished tasks, days', 1, 365, 14, 'Then the task leaves the lists; the figures keep counting it.'],
];

/** The value a limit has in effect: unset or out of range falls back to its default, as on the server. */
export function limitOf(limits: Partial<Limits> | undefined, key: keyof Limits): number {
  const [, , min = 0, max = 0, def = 0] = LIMITS.find(([k]) => k === key) || [];
  const v = limits?.[key];
  const out = !v || v < min || v > max ? def : v;
  return key === 'recurrence_grace_hours' && out >= limitOf(limits, 'recurrence_window_hours') ? 0 : out;
}

export const sitesOf = (sig: Partial<Signal>) => (sig.sites && sig.sites.length ? sig.sites : sig.site ? [sig.site] : []);

/** The repositories a project works in, as text: one, or the owner's that match its patterns. */
export function repoLabel(r: Partial<Repo> | undefined) {
  if (!r || !r.owner) return '';
  if (r.name) return `${r.owner}/${r.name}`;
  return (r.include || []).map(pattern => `${r.owner}/${pattern}`).join(', ');
}

export function repoUrl(r: Partial<Repo> | undefined) {
  if (!r || !r.owner) return '';
  return `https://github.com/${encodeURIComponent(r.owner)}${r.name ? '/' + encodeURIComponent(r.name) : ''}`;
}

// As on the server: a project that names no interval runs every quarter of an hour.
const DEFAULT_INTERVAL_S = 900;

/** A Go duration such as 15m or 24h in words; text that is not one is kept as it is. */
export function spanText(duration: string | undefined) {
  const seconds = spanSeconds(duration);
  return seconds > 0 ? secondsText(seconds) : String(duration || '');
}

/** How often a project runs, from its interval as a Go duration. */
export const runsEvery = (interval: string | undefined) => everyText(spanSeconds(interval) || DEFAULT_INTERVAL_S);

type Standing = { is: string, mark: MarkKind, word: string, more?: string };

/** How a project stands: the filter it falls under, the mark, the word and what to add to it. */
export function standing(p: Project): { is: string; mark: MarkKind | ''; word: string; more?: string } {
  const active = (p.stats && p.stats.active_sessions) || 0;
  if (!p.enabled) {
    return p.disabled_reason
      ? { is: 'paused', mark: 'stopped', word: 'Paused itself', more: p.consecutive_failures ? `Failed ${plural(p.consecutive_failures, 'time')} in a row` : '' }
      : { is: 'paused', mark: 'paused', word: 'Paused' };
  }
  if (active > 0) return { is: 'working', mark: 'working', word: 'Working', more: plural(active, 'session') };
  if (p.last_error) return { is: 'failed', mark: 'failed', word: 'Last run failed' };
  if (hasTime(p.last_tick)) return { is: 'watching', mark: 'done', word: 'Watching' };
  return { is: 'new', mark: '', word: 'Not run yet' };
}

const OUTCOMES: Record<OutcomeStatus, string> = { fixed: 'Fixed', not_reproducible: 'Not reproducible', cannot_fix: 'Cannot fix', already_fixed: 'Already fixed', answered: 'Answered' };
export const outcomeWord = (status: string | undefined) => own(OUTCOMES, status) || status || '';

const FINISHED = new Set<Status>(['merged', 'closed', 'no_fix', 'failed']);
export const isFinished = (t: Task) => FINISHED.has(t.status);
export const inFlight = (t: Task) => t.status === 'dispatching' || t.status === 'running';
export const isDraft = (c: Change) => !!(c.review && c.review.draft && !c.review.ready_at);

/** A change of a task that has its pull request. */
export type Pulled = Change & { pr: PR };

/** One pull request of a task, with the task it belongs to. */
export interface TaskPull {
  task: Task;
  change: Pulled;
}

/** A task's work per repository: its first repository, which the task itself holds, then the further ones of a fix that spans several. */
export const changesOf = (t: Task): Change[] => [t, ...(t.more || [])];

/** The pull requests of a task, one per repository it changed. */
export const pullsOf = (t: Task) => changesOf(t).filter((c): c is Pulled => !!(c.pr && c.pr.number));
export const taskPulls = (tasks: Task[]): TaskPull[] => tasks.flatMap(task => pullsOf(task).map(change => ({ task, change })));

const isOpenPull = (c: Change) => !!c.pr && c.pr.state !== 'merged' && c.pr.state !== 'closed';

/** A pull request by its repository and number, as short as the page names it. */
export const pullLabel = (c: Pulled) => `${c.repo ? `${c.repo} ` : ''}#${String(Number(c.pr.number) || 0)}`;

/** The rounds that ran for a pull request; one that ran for another pull request of its task takes none of its budget. */
export const ownRounds = (rv: ReviewState | undefined) => (rv?.rounds || []).filter(rd => (rd.trigger || []).length > 0);

const CHECKS: Record<CiStatus, string> = { pending: 'Checks are running', passed: 'Checks pass', failed: 'Checks fail', none: 'No checks' };
export const checksWord = (ci: string | undefined) => own(CHECKS, ci) || '';

function changeStanding(c: Change): Standing {
  const rv = c.review;
  if (!rv) return { is: 'open', mark: 'review', word: 'Pull request open', more: 'Not followed after it opened' };
  const rounds = rv.rounds || [];
  const auto: MergeState = rv.auto_merge || {};
  switch (rv.phase) {
    case 'waiting': return { is: 'waiting', mark: 'waiting', word: 'Waits for a person', more: 'It needs an answer on the pull request' };
    case 'blocked': return { is: 'blocked', mark: 'stopped', word: 'Blocked by failing checks', more: (rv.failed_checks || []).join(', ') };
    case 'fixing': return { is: 'working', mark: 'working', word: 'Fixing', more: rounds.length ? `Round ${rounds[rounds.length - 1]?.n} is working on the pull request` : 'A follow-up round is working on the pull request' };
    case 'done': return { is: 'ready', mark: 'done', word: 'Ready to merge', more: auto.on ? 'Auto-merge is on' : auto.held ? 'Auto-merge was turned off' : '' };
    case 'exhausted': return { is: 'exhausted', mark: 'stopped', word: 'Out of rounds', more: `All ${plural(ownRounds(rv).length, 'follow-up round')} are used up` };
    default: {
      const more = rv.ci === 'passed' ? (rv.pending ? `${plural(rv.pending, 'review comment')} to answer` : 'Checks pass; waiting out the quiet time')
        : rv.ci === 'failed' ? 'Checks fail; a round takes them on' : checksWord(rv.ci) || 'Waiting for checks and review';
      return isDraft(c) ? { is: 'open', mark: 'paused', word: 'Draft pull request', more } : { is: 'open', mark: 'review', word: 'Pull request open', more };
    }
  }
}

const URGENCY = ['working', 'waiting', 'blocked', 'exhausted', 'open', 'ready'];

// Of several open pull requests the one that most needs a look speaks for the task, and the line under the word says which.
function openStanding(t: Task): Standing {
  const open = pullsOf(t).filter(isOpenPull);
  const [first] = open.map(c => ({ c, st: changeStanding(c) })).sort((a, b) => URGENCY.indexOf(a.st.is) - URGENCY.indexOf(b.st.is));
  if (!first || open.length < 2) return changeStanding(first ? first.c : t);
  return { ...first.st, more: [pullLabel(first.c), first.st.more].filter(Boolean).join(': ') };
}

/** How a task stands: what it counts as, the mark, the word and a line under it. */
export function taskStanding(t: Task): Standing {
  const o: Partial<Outcome> = t.outcome || {};
  switch (t.status) {
    case 'dispatching': return { is: 'working', mark: 'working', word: 'Starting' };
    case 'running': return { is: 'working', mark: 'working', word: 'Working' };
    case 'pr_open': return openStanding(t);
    case 'merged':
      if (t.recurrence === 'resolved') return { is: 'resolved', mark: 'done', word: 'Resolved', more: 'Merged, and it stayed quiet' };
      if (t.recurrence === 'recurred') return { is: 'recurred', mark: 'failed', word: 'Came back', more: 'Merged, but it came back' };
      return { is: 'merged', mark: 'done', word: 'Merged', more: 'Watching whether it comes back' };
    case 'closed': return { is: 'closed', mark: 'stopped', word: 'Closed without a merge' };
    case 'no_fix': return { is: 'no_fix', mark: o.status === 'cannot_fix' ? 'stopped' : 'done', word: outcomeWord(o.status) || 'No fix' };
    case 'failed': return { is: 'failed', mark: 'failed', word: 'Failed', more: t.error || '' };
    default: return { is: 'unknown', mark: 'paused', word: t.status || 'Unknown' };
  }
}

/** How one pull request of a task stands; a task's only pull request stands as the task does. */
export function pullStanding({ task, change }: TaskPull): Standing {
  if (task.status === 'pr_open' && isOpenPull(change)) return changeStanding(change);
  if (pullsOf(task).length < 2) return taskStanding(task);
  if (change.pr.state === 'closed') return { is: 'closed', mark: 'stopped', word: 'Closed without a merge' };
  if (change.pr.state === 'merged' && task.status !== 'merged') return { is: 'merged', mark: 'done', word: 'Merged', more: 'The other pull requests of its task are still open' };
  return taskStanding(task);
}

/** A pull request of a task in the shape the shared pull request parts take. */
export function pullOf(c: Pulled, p: Project) {
  const pr = c.pr;
  const r: Partial<Repo> = p.repo || {};
  const repo = c.repo || r.name || '';
  return {
    url: pr.url, title: pr.title || `Pull request ${pr.number}`, number: pr.number, repo: r.owner && repo ? `${r.owner}/${repo}` : repo,
    draft: isDraft(c), merged_at: pr.merged_at || (pr.state === 'merged' ? pr.created_at : ''), closed_at: pr.closed_at || (pr.state === 'closed' ? pr.created_at : ''),
    created_at: pr.created_at, origin: { kind: 'project', id: p.id, name: p.name },
  };
}

/** What the limits leave for new work as of the last run: for each check the server makes, how much is used and the most allowed. */
export function capacity(p: Project, tasks: Task[], now = new Date()) {
  const s: Partial<Stats> = p.stats || {};
  const today = now.toISOString().slice(0, 10);
  return {
    open: { used: (s.prs_open || 0) + tasks.filter(inFlight).length, most: limitOf(p.limits, 'max_open_prs') },
    active: { used: s.active_sessions || 0, most: limitOf(p.limits, 'max_active_sessions') },
    day: { used: (s.daily || []).find(d => d.date === today)?.sessions || 0, most: limitOf(p.limits, 'max_sessions_per_day') },
  };
}

/* The shapes the server stores, so that a form compares equal to what it was opened with and sends only what changed. */

// A signal as the form sends it: its type, and only the fields that type takes.
type SignalBody = Pick<Signal, 'type'> & Partial<Signal>;

/** What the form sends for a project. */
export interface ProjectBody {
  name: string;
  description: string;
  goal: string;
  instructions: string;
  skills: string[];
  connectors: string[];
  run_as: string;
  repo: Repo;
  signal: SignalBody;
  session: Session;
  review: Review;
  notify: Notify;
  /** Each limit by its key; 0 leaves a limit to its default. */
  limits: Record<string, number>;
  interval: string;
  enabled: boolean;
}

const unique = (list: string[]) => [...new Set(list)];

export function repoShape(r: Partial<Repo>) {
  const include = unique((r.include || []).map(x => String(x).trim().toLowerCase()).filter(Boolean));
  const out: Repo = { owner: r.owner || '', name: r.name || '', base_branch: r.base_branch || '' };
  if (include.length) out.include = include;
  return out;
}

const SHAPES: Record<SignalType, (sig: Partial<Signal>) => SignalBody> = {
  datadog: sig => ({ type: 'datadog', sites: sitesOf(sig), query: sig.query || '', pattern: sig.pattern || '', group_pattern: sig.group_pattern || '', lookback: sig.lookback || '' }),
  datadog_metrics(sig) {
    const out: SignalBody = {
      type: 'datadog_metrics', sites: sig.sites || [], query: sig.query || '', kept_query: sig.kept_query || '', window: sig.window || '',
      threshold: sig.threshold || 0, share_threshold: sig.share_threshold || 0, fill: !!sig.fill, pattern: sig.pattern || '',
    };
    const ev = sig.evidence;
    if (ev && (ev.query || Object.keys(ev.attributes || {}).length)) {
      out.evidence = { query: ev.query || '', attributes: Object.fromEntries(Object.entries(ev.attributes || {}).sort()), group_by: ev.group_by || '', fields: ev.fields || [] };
    }
    return out;
  },
  dependabot: sig => ({
    type: 'dependabot', severities: SEVERITIES.filter(s => (sig.severities || []).includes(s)),
    ecosystems: unique((sig.ecosystems || []).map(x => String(x).trim().toLowerCase()).filter(Boolean)).sort(), pattern: sig.pattern || '',
  }),
  jira: sig => ({ type: 'jira', query: sig.query || '', done_on_merge: !!sig.done_on_merge }),
};

export const signalShape = (sig: Partial<Signal>) => SHAPES[signalKey(sig.type)](sig);

// The server keeps the auto-merge fields only while auto-merge is on, and the description check only with follow-through.
export function reviewShape(rv: Partial<Review>) {
  const out: Review = { follow_up: !!rv.follow_up, draft: !!rv.draft, max_rounds: rv.max_rounds || 0, settle_minutes: rv.settle_minutes || 0 };
  if (rv.follow_up && rv.description_check) out.description_check = rv.description_check;
  if (rv.auto_merge) Object.assign(out, { auto_merge: true, auto_merge_delay_minutes: rv.auto_merge_delay_minutes || 0, merge_method: rv.merge_method || 'squash' } satisfies Partial<Review>);
  if (rv.auto_merge && rv.code_owner_stand_in) out.code_owner_stand_in = rv.code_owner_stand_in;
  return out;
}

/** What a project holds, in the shape its form sends. */
export function bodyOf(p: Project): ProjectBody {
  const se: Session = p.session || {}, l: Partial<Limits> = p.limits || {};
  return {
    name: p.name || '', description: p.description || '', goal: p.goal || '', instructions: p.instructions || '',
    skills: p.skills || [], connectors: p.connectors || [], run_as: p.run_as || '',
    repo: repoShape(p.repo || {}), signal: signalShape(p.signal || {}),
    session: { model: se.model || '', max_turns: se.max_turns || 0 },
    review: reviewShape(p.review || {}),
    notify: { slack_channel: p.notify?.slack_channel || '' },
    limits: Object.fromEntries(LIMITS.map(([k]) => [k, l[k] || 0])),
    interval: p.interval || '',
    enabled: !!p.enabled,
  };
}

/** What differs between two bodies, or null; of the limits only those that changed, so that a change someone else made to another limit stays. */
export function bodyChanges(before: ProjectBody, after: ProjectBody) {
  const out: Partial<ProjectBody> = {};
  // One field at a time, so that each value is checked against the field it goes into.
  const take = <K extends keyof ProjectBody>(k: K) => { out[k] = after[k] };
  for (const k of keysOf(after)) if (k !== 'limits' && JSON.stringify(after[k]) !== JSON.stringify(before[k])) take(k);
  const limits = Object.fromEntries(Object.entries(after.limits || {}).filter(([k, v]) => v !== before.limits[k]));
  if (Object.keys(limits).length) out.limits = limits;
  return Object.keys(out).length ? out : null;
}
