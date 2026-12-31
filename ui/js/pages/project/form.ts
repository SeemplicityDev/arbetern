import * as api from '../../api.js';
import { to } from '../../api.js';
import type {
  McpConnector as Connector, ProjectsEvidence as Evidence, ProjectsLimits as Limits, ProjectsProject as Project, ProjectsRepo as Repo, ProjectsReview as Review,
  ProjectsSession as Session, ProjectsSignal as Signal, ProjectsSignalType as SignalType, SkillsSkill as Skill,
} from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { checkedOf } from '../../dom.js';
import { capital } from '../../format.js';
import { PROJECT_RUN_AS } from '../../lib/automation.js';
import { openSheet } from '../../lib/sheet.js';
import { sectionHead, fold } from '../../parts/layout.js';
import { textField, textArea, selectField, checkField, listOf, textOf, tickOf } from '../../parts/fields.js';
import type { FormValues } from '../../parts/fields.js';
import { SIGNALS, signalKey, SEVERITIES, SITES, MERGE_METHODS, LIMITS, sitesOf, repoShape, signalShape, reviewShape, bodyOf, bodyChanges } from './model.js';
import type { Limit, ProjectBody } from './model.js';

interface Choice {
  id: string;
  name?: string;
  description?: string;
  enabled?: boolean;
}

interface Offered {
  options: Choice[];
  /** The stored picks that no longer exist. */
  missing: string[];
  loaded: boolean;
}

const int = (v: string) => parseInt(v, 10) || 0;
const float = (v: string) => parseFloat(v) || 0;

// The whole numbers the form takes, each with the least and the most the server accepts.
const RANGES: [string, string, number, number][] = [['turns', 'Most turns', 10, 500], ['rounds', 'Follow-up rounds', 1, 10], ['settle', 'Quiet minutes', 5, 240], ['merge_delay', 'Auto-merge delay', 5, 1440]];
for (const [key, label, min, max] of LIMITS) RANGES.push([`l_${key}`, label, min, max]);

function checkRanges(values: FormValues) {
  for (const [name, label, min, max] of RANGES) {
    const text = values[name];
    if (!text) continue;
    const n = Number(text);
    if (!Number.isInteger(n) || n < min || n > max) throw new Error(`${label} takes a whole number from ${min} to ${max}.`);
  }
}

function attributesOf(text: unknown) {
  const out: Record<string, string> = {};
  for (const line of String(text || '').split('\n')) {
    if (!line.trim()) continue;
    const at = line.indexOf('=');
    if (at < 1) throw new Error(`Evidence attributes: “${line.trim()}” is not tag = @attribute.`);
    out[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return out;
}

const sitesPicked = (values: FormValues, prefix: string) => SITES.map(([key]) => key).filter(key => values[prefix + key]);

// A stored pick that is turned off stays offered, so that an unrelated edit cannot drop it; one that no longer
// exists is left out, because the server refuses unknown ids.
function offer<T extends Choice>(list: T[] | null, stored: string[], keep: (x: T) => boolean): Offered {
  if (!list) return { options: stored.map(id => ({ id, name: id })), missing: [], loaded: false };
  const chosen = new Set(stored);
  return { options: list.filter(x => keep(x) || chosen.has(x.id)), missing: stored.filter(id => !list.some(x => x.id === id)), loaded: true };
}

// The stored order is the order the work order uses, so what was picked before stays in place and new picks go last.
function picked(stored: string[], chosen: Set<string>, offered: Offered) {
  const known = new Set(offered.options.map(x => x.id));
  const kept = stored.filter(id => chosen.has(id) && known.has(id));
  return [...kept, ...[...chosen].filter(id => known.has(id) && !kept.includes(id))];
}

function picker(legend: string, offered: Offered, chosen: Set<string>, { what, none, hint }: { what: string; none: string; hint: string }) {
  const gone = offered.missing.length;
  return html`<fieldset class="form-row checks">
    <legend class="field-label">${legend}</legend>
    ${offered.options.length ? offered.options.map(x => html`<label class="check" title=${x.description || nothing}><input type="checkbox" .checked=${chosen.has(x.id)}
      @change=${(e: Event) => { if (checkedOf(e)) chosen.add(x.id); else chosen.delete(x.id) }}><span>${x.name || x.id}${x.enabled === false ? html` <span class="dim">(turned off)</span>` : nothing}</span></label>`)
      : html`<p class="small dim">${none}</p>`}
    <p class="field-hint small dim">${hint}</p>
    ${offered.loaded ? nothing : html`<p class="field-hint small dim">The list of ${what} could not be loaded, so the project keeps the ones it has.</p>`}
    ${gone ? html`<p class="field-hint small dim">${gone === 1 ? `One of its ${what} no longer exists and is` : `${gone} of its ${what} no longer exist and are`} dropped when you save.</p>` : nothing}
  </fieldset>`;
}

const boxes = (legend: string, items: [name: string, label: string, on: boolean][], hint?: string) => html`<fieldset class="form-row checks">
  <legend class="field-label">${legend}</legend>
  ${items.map(([name, label, on]) => html`<label class="check"><input type="checkbox" name=${name} .checked=${on}><span>${label}</span></label>`)}
  ${hint ? html`<p class="field-hint small dim">${hint}</p>` : nothing}
</fieldset>`;

const pair = (a: unknown, b: unknown) => html`<div class="form-row form-pair">${a}${b}</div>`;
const section = (title: string, body: unknown) => html`<div class="form-section">${sectionHead(title, undefined, { sub: true })}${body}</div>`;

function logFields(sig: Partial<Signal>, current: boolean) {
  const sites = current && sitesOf(sig).length ? sitesOf(sig) : ['us'];
  const v: Partial<Signal> = current ? sig : {};
  return html`
    ${boxes('Datadog sites', SITES.map(([key, label]) => [`lsite_${key}`, label, sites.includes(key)]), 'Every site is searched on each scan; the same group on both is one group.')}
    ${textField({ name: 'lquery', label: 'Query', value: v.query || '', maxlength: 1000, code: true, placeholder: 'service:example status:error', hint: 'A log search query. Matching errors are grouped by service, error kind, message and top stack frame.' })}
    ${textField({ name: 'lpattern', label: 'Pattern', value: v.pattern || '', maxlength: 500, code: true, placeholder: '(?i)timeout|KeyError', hint: 'Optional regular expression. A group is kept when it matches the error kind, the message or a sample.' })}
    ${textField({ name: 'gpattern', label: 'Group pattern', value: v.group_pattern || '', maxlength: 500, code: true, placeholder: '(\\w+Warning): ([^.]{1,80})', hint: 'Optional regular expression over the message. Events it matches are grouped by the text of its capture groups, whatever the service.' })}
    ${textField({ name: 'lookback', label: 'First scan', value: v.lookback || '', code: true, placeholder: '24h', hint: 'How far back the first scan looks, 1h to 168h.' })}`;
}

function metricFields(sig: Partial<Signal>, current: boolean, shareText: string) {
  const v: Partial<Signal> = current ? sig : {};
  const sites = current ? sig.sites || [] : ['us'];
  const ev: Partial<Evidence> = v.evidence || {};
  return html`
    ${boxes('Datadog sites', SITES.map(([key, label]) => [`msite_${key}`, label, sites.includes(key)]))}
    ${textField({ name: 'mquery', label: 'Metric query', value: v.query || '', maxlength: 1000, code: true, placeholder: 'sum:jobs.failed{env:prod} by {service,customer}.rollup(sum, 3600)', hint: 'What went wrong, grouped into series with by {…}. Every point of a series is added up.' })}
    ${textField({ name: 'kept', label: 'Kept query', value: v.kept_query || '', maxlength: 1000, code: true, placeholder: 'sum:jobs.succeeded{env:prod} by {service,customer}.rollup(sum, 3600)', hint: 'Optional. What the same series handled correctly; it gives each series a share.' })}
    ${pair(
      textField({ name: 'threshold', label: 'Sum threshold', value: v.threshold ? String(v.threshold) : '', type: 'number', placeholder: '0', hint: 'A series is over when its sum is above this. 0 turns it off.' }),
      textField({ name: 'share', label: 'Share threshold, %', value: shareText, type: 'number', placeholder: '0', hint: 'A series is over when its share is above this. It needs a kept query.' }),
    )}
    ${textField({ name: 'window', label: 'Window', value: v.window || '', code: true, placeholder: '48h', hint: 'Each series is summed over this window, 1h to 168h.' })}
    ${textField({ name: 'mpattern', label: 'Pattern', value: v.pattern || '', maxlength: 500, code: true, placeholder: 'customer:(?:acme|globex)', hint: 'Optional regular expression over the tags of a series.' })}
    ${checkField({ name: 'fill', label: 'Use spare capacity on the largest series under every threshold', checked: !!v.fill })}
    ${textField({ name: 'ev_query', label: 'Evidence query', value: ev.query || '', maxlength: 1000, code: true, placeholder: 'env:prod status:error', hint: 'Optional. Logs that explain a series, fetched when its session starts.' })}
    ${textArea({ name: 'ev_attrs', label: 'Evidence attributes', value: Object.entries(ev.attributes || {}).map(([k, a]) => `${k} = ${a}`).join('\n'), rows: 3, code: true, placeholder: 'service = @service\ncustomer = @usr.org', hint: 'One metric tag = log attribute a line. It narrows the evidence query to each series.' })}
    ${pair(
      textField({ name: 'ev_group', label: 'Cause facet', value: ev.group_by || '', code: true, placeholder: '@error.kind', hint: 'Optional. Its most frequent value is the main cause.' }),
      textField({ name: 'ev_fields', label: 'Sample fields', value: (ev.fields || []).join(', '), code: true, placeholder: '@error.message, @error.stack', hint: 'Optional. Attributes kept in samples; empty keeps them all.' }),
    )}`;
}

function alertFields(sig: Partial<Signal>, current: boolean) {
  const v: Partial<Signal> = current ? sig : {};
  return html`
    ${boxes('Severities', SEVERITIES.map(s => [`sev_${s}`, capital(s), (v.severities || []).includes(s)]), 'None ticked takes every severity. The open alerts of each repository are read every hour and grouped by package.')}
    ${textField({ name: 'ecosystems', label: 'Ecosystems', value: (v.ecosystems || []).join(', '), maxlength: 200, code: true, placeholder: 'pip, npm', hint: 'Optional, separated by commas. Empty takes every ecosystem.' })}
    ${textField({ name: 'apattern', label: 'Pattern', value: v.pattern || '', maxlength: 500, code: true, placeholder: '^(requests|jinja2)$|^services/', hint: 'Optional regular expression. An alert is kept when it matches its package name or its manifest path.' })}`;
}

function jiraFields(sig: Partial<Signal>, current: boolean) {
  const v: Partial<Signal> = current ? sig : {};
  return html`
    ${textArea({ name: 'jql', label: 'JQL', value: v.query || '', rows: 3, maxlength: 1000, code: true, placeholder: 'project = ABC AND labels = autofix AND statusCategory != Done ORDER BY priority DESC', hint: 'Every issue it finds is one task, read every hour in the order of the query. The issue is the ticket of the pull request, so conventions can name branches and titles with {ticket}.' })}
    ${checkField({ name: 'jdone', label: 'Move the issue to Done once its pull request merges', checked: !!v.done_on_merge })}`;
}

function limitFields(l: Partial<Limits>) {
  const field = ([key, label, min, max, def, hint]: Limit) => textField({ name: `l_${key}`, label, value: l[key] ? String(l[key]) : '', type: 'number', placeholder: String(def), hint: `${min} to ${max}; empty uses ${def}. ${hint}` });
  const rows: unknown[] = [];
  for (let i = 0; i < LIMITS.length; i += 2) {
    const first = LIMITS[i], second = LIMITS[i + 1];
    if (!first) continue;
    rows.push(second ? pair(field(first), field(second)) : field(first));
  }
  return rows;
}

/** Opens the form of a new project (null) or of one to change; a list that could not be loaded is null. */
export function openProjectForm(p: Project | null, { skills, connectors, onSaved }: { skills: Skill[] | null; connectors: Connector[] | null; onSaved: (saved: Project) => void }) {
  const isNew = !p;
  const e: Partial<Project> = p || { enabled: true };
  const r: Partial<Repo> = e.repo || {}, sig: Partial<Signal> = e.signal || {}, se: Session = e.session || {}, rv: Partial<Review> = e.review || {}, l: Partial<Limits> = e.limits || {};
  const stored = { skills: e.skills || [], connectors: e.connectors || [] };
  const offered = {
    skills: offer(skills, stored.skills, x => x.kind === 'builtin' || x.enabled !== false),
    connectors: offer(connectors, stored.connectors, x => x.enabled !== false),
  };
  const draft = { type: signalKey(sig.type), skills: new Set(stored.skills), connectors: new Set(stored.connectors), limits: false };
  const was = draft.type;
  const shareText = was === 'datadog_metrics' && sig.share_threshold ? String(+(sig.share_threshold * 100).toFixed(4)) : '';

  const SIGNAL_READS: Record<SignalType, (v: FormValues) => Partial<Signal>> = {
    datadog: v => ({ type: 'datadog', sites: sitesPicked(v, 'lsite_'), query: textOf(v, 'lquery'), pattern: textOf(v, 'lpattern'), group_pattern: textOf(v, 'gpattern'), lookback: textOf(v, 'lookback') }),
    datadog_metrics: v => ({
      type: 'datadog_metrics', sites: sitesPicked(v, 'msite_'), query: textOf(v, 'mquery'), kept_query: textOf(v, 'kept'), window: textOf(v, 'window'), threshold: float(textOf(v, 'threshold')),
      // The share is shown rounded; left as it was shown, it keeps the stored number and does not count as a change.
      share_threshold: textOf(v, 'share') === shareText ? (was === 'datadog_metrics' && sig.share_threshold) || 0 : Math.round(float(textOf(v, 'share')) * 1e4) / 1e6,
      fill: tickOf(v, 'fill'), pattern: textOf(v, 'mpattern'),
      evidence: { query: textOf(v, 'ev_query'), attributes: attributesOf(v.ev_attrs), group_by: textOf(v, 'ev_group'), fields: listOf(v.ev_fields) },
    }),
    dependabot: v => ({ type: 'dependabot', severities: SEVERITIES.filter(s => v[`sev_${s}`]), ecosystems: listOf(v.ecosystems), pattern: textOf(v, 'apattern') }),
    jira: v => ({ type: 'jira', query: textOf(v, 'jql'), done_on_merge: tickOf(v, 'jdone') }),
  };

  const read = (values: FormValues): ProjectBody => ({
    name: textOf(values, 'name'), description: textOf(values, 'description'), goal: textOf(values, 'goal'), instructions: textOf(values, 'instructions'),
    skills: picked(stored.skills, draft.skills, offered.skills),
    connectors: picked(stored.connectors, draft.connectors, offered.connectors),
    run_as: textOf(values, 'run_as'),
    repo: repoShape({ owner: textOf(values, 'owner'), name: textOf(values, 'repo'), base_branch: textOf(values, 'base'), include: listOf(values.include) }),
    signal: signalShape(SIGNAL_READS[signalKey(textOf(values, 'type'))](values)),
    session: { model: textOf(values, 'model'), max_turns: int(textOf(values, 'turns')) },
    review: reviewShape({
      follow_up: tickOf(values, 'follow'), draft: tickOf(values, 'draft'), max_rounds: int(textOf(values, 'rounds')), settle_minutes: int(textOf(values, 'settle')), description_check: textOf(values, 'dcheck'),
      auto_merge: tickOf(values, 'automerge'), auto_merge_delay_minutes: int(textOf(values, 'merge_delay')), merge_method: textOf(values, 'merge_method'), code_owner_stand_in: textOf(values, 'standin'),
    }),
    notify: { slack_channel: textOf(values, 'slack') },
    limits: Object.fromEntries(LIMITS.map(([key]) => [key, int(textOf(values, `l_${key}`))])),
    interval: textOf(values, 'interval'),
    enabled: tickOf(values, 'enabled'),
  });

  function check(body: ProjectBody) {
    const kind = SIGNALS[body.signal.type];
    const patterns = (body.repo.include || []).length;
    if (!body.name) throw new Error('Give the project a name.');
    if (!body.goal) throw new Error('Write the goal: every work order starts with it.');
    if (!body.repo.owner || !(body.repo.name || patterns)) throw new Error('Name the owner of the repository, and a repository or repository patterns.');
    if (body.repo.name && patterns) throw new Error('Give a repository or repository patterns, not both.');
    if (!isNew && body.repo.name && !body.repo.base_branch) throw new Error('Name the base branch.');
    if (kind.query && !body.signal.query) throw new Error(`Write the ${kind.query}.`);
    if (kind.datadog && !body.signal.sites?.length) throw new Error('Pick at least one Datadog site.');
    if (body.review.auto_merge && !body.review.follow_up) throw new Error('Auto-merge needs follow-through: tick “Follow each pull request”.');
  }

  const sheet = openSheet({
    title: isNew ? 'New project' : 'Edit project',
    note: isNew ? 'It keeps fixing what its signal finds, in one repository or across an owner’s repositories.' : e.name || e.id,
    saveLabel: isNew ? 'Create project' : 'Save changes',
    view: () => html`
      ${textField({ name: 'name', label: 'Name', value: e.name || '', maxlength: 80, required: true, placeholder: 'Fix production errors' })}
      ${textField({ name: 'description', label: 'Description', value: e.description || '', maxlength: 240, placeholder: 'One line on what this project covers' })}
      ${textArea({ name: 'goal', label: 'Goal', value: e.goal || '', rows: 5, maxlength: 4000, required: true, placeholder: 'Fix the root cause of each production error with the smallest change that makes it stop.', hint: 'Every work order starts with it.' })}
      ${textArea({ name: 'instructions', label: 'Instructions', value: e.instructions || '', rows: 5, maxlength: 8000, placeholder: 'Optional. What the sessions should follow in this repository.' })}
      ${section('Repository', html`
        ${pair(
          textField({ name: 'owner', label: 'Owner', value: r.owner || '', code: true, placeholder: 'owner' }),
          textField({ name: 'repo', label: 'Repository', value: r.name || '', code: true, placeholder: 'repository', hint: 'Empty with repository patterns.' }),
        )}
        ${textField({ name: 'base', label: 'Base branch', value: r.base_branch || '', code: true, placeholder: 'main', hint: isNew ? 'Empty uses the default branch of the repository.' : '' })}
        ${textField({ name: 'include', label: 'Repository patterns', value: (r.include || []).join(', '), maxlength: 1000, code: true, placeholder: 'api-*, *-service', hint: 'To work across the owner’s repositories, leave Repository and Base branch empty and list name patterns, separated by commas. Each session picks the matching repository the problem is in, or up to five when the fix spans them, and works from their default branches.' })}`)}
      ${section('What it looks for', html`
        ${selectField({ name: 'type', label: 'Signal', value: draft.type, options: Object.entries(SIGNALS).map(([type, kind]) => [type, kind.option]), onChange: value => { draft.type = signalKey(value); sheet.redraw() } })}
        <div class="form-row" ?hidden=${draft.type !== 'datadog'}>${logFields(sig, was === 'datadog')}</div>
        <div class="form-row" ?hidden=${draft.type !== 'datadog_metrics'}>${metricFields(sig, was === 'datadog_metrics', shareText)}</div>
        <div class="form-row" ?hidden=${draft.type !== 'dependabot'}>${alertFields(sig, was === 'dependabot')}</div>
        <div class="form-row" ?hidden=${draft.type !== 'jira'}>${jiraFields(sig, was === 'jira')}</div>
        ${textField({ name: 'interval', label: 'Runs every', value: e.interval || '', code: true, placeholder: '15m', hint: 'How often it looks for new work and follows its pull requests, from 5m to 24h.' })}`)}
      ${section('Sessions', html`
        ${picker('Skills', offered.skills, draft.skills, { what: 'skills', none: 'No skills exist yet.', hint: 'Pinned to every session of this project, which loads the first four. The instructions of a stored skill also go into every work order.' })}
        ${picker('Connectors', offered.connectors, draft.connectors, { what: 'connectors', none: 'No connector exists yet.', hint: 'Sessions may call the tools of these connectors as far as the access policy grants them to the service principal below.' })}
        ${textField({ name: 'run_as', label: 'Runs as', value: e.run_as || '', code: true, placeholder: PROJECT_RUN_AS, hint: `The service principal the sessions act as. It must be a service in the access policy. Empty uses ${PROJECT_RUN_AS}.` })}
        ${pair(
          textField({ name: 'model', label: 'Model', value: se.model || '', maxlength: 100, code: true, placeholder: 'The default for code work', hint: 'A model family, which runs on its newest release, or a model ID.' }),
          textField({ name: 'turns', label: 'Most turns', value: se.max_turns ? String(se.max_turns) : '', type: 'number', placeholder: '200', hint: 'Model steps one prompt of a session may take, 10 to 500.' }),
        )}`)}
      ${section('Pull requests', html`
        ${checkField({ name: 'follow', label: 'Follow each pull request: answer failing checks and review comments until it is ready', checked: !!rv.follow_up })}
        ${checkField({ name: 'draft', label: 'Open pull requests as drafts and mark them ready once nothing is left', checked: !!rv.draft })}
        ${pair(
          textField({ name: 'rounds', label: 'Follow-up rounds', value: rv.max_rounds ? String(rv.max_rounds) : '', type: 'number', placeholder: '5', hint: 'Sessions for one pull request, 1 to 10.' }),
          textField({ name: 'settle', label: 'Quiet minutes', value: rv.settle_minutes ? String(rv.settle_minutes) : '', type: 'number', placeholder: '15', hint: 'Nothing new for this long before a pull request counts as ready, 5 to 240.' }),
        )}
        ${textField({ name: 'dcheck', label: 'Description check', value: rv.description_check || '', maxlength: 200, code: true, placeholder: 'CI / review', hint: 'Optional. A check that reads the description, such as an automated review, named as the pull request lists it. When a follow-up round changes only the description, arbetern runs the workflow of that check again.' })}
        ${checkField({ name: 'automerge', label: 'Turn on auto-merge once a ready pull request stays unchanged for the delay', checked: !!rv.auto_merge })}
        ${pair(
          textField({ name: 'merge_delay', label: 'Auto-merge delay, minutes', value: rv.auto_merge_delay_minutes ? String(rv.auto_merge_delay_minutes) : '', type: 'number', placeholder: '30', hint: '5 to 1440. New changes, a new check result or a comment start it over.' }),
          selectField({ name: 'merge_method', label: 'Merge method', value: rv.merge_method || 'squash', options: MERGE_METHODS, hint: 'One the repository allows.' }),
        )}
        ${textField({ name: 'standin', label: 'Code-owner stand-in', value: rv.code_owner_stand_in || '', maxlength: 50, code: true, placeholder: 'ci-reviewer[bot]', hint: 'Optional. A GitHub App whose approval of the current changes stands in for the review of a code owner: arbetern merges past that rule once every other rule holds. It needs arbetern’s GitHub App on the bypass list of the rulesets that ask for code owners.' })}
        ${textField({ name: 'slack', label: 'Slack channel', value: e.notify?.slack_channel || '', maxlength: 13, code: true, placeholder: 'C0123456789', hint: 'Optional channel ID. It hears about new pull requests, questions, blocked and ready ones, auto-merge, merges, and a pause the project made itself.' })}`)}
      ${section('Limits', html`
        ${fold({ open: draft.limits, text: draft.limits ? 'Hide the limits' : 'Show the limits', onToggle: () => { draft.limits = !draft.limits; sheet.redraw() } })}
        <div class="form-row" ?hidden=${!draft.limits}>${limitFields(l)}</div>`)}
      ${section('Running', checkField({ name: 'enabled', label: 'Runs by itself', checked: !!e.enabled, hint: 'Off pauses it: it starts no new work and follows no pull request until it is resumed.' }))}`,
    async save(values) {
      checkRanges(values);
      const body = read(values);
      check(body);
      if (isNew) {
        const saved = await api.post('/api/projects', body);
        return () => onSaved(saved);
      }
      const changes = bodyChanges(bodyOf(p), body);
      if (!changes) return undefined;
      const saved = await api.patch(to('/api/projects/{id}', { id: p.id }), changes);
      return () => onSaved(saved);
    },
  });
}

/** The lists a project form picks from, asked for again so that a skill made a moment ago is not taken for a deleted one. */
export async function loadPicks() {
  const [skills, connectors] = await Promise.all([api.settle(api.get('/api/skills', { revalidate: true })), api.settle(api.get('/api/mcp', { revalidate: true }))]);
  return { skills: skills.error ? null : skills.data || [], connectors: connectors.error ? null : connectors.data || [] };
}
