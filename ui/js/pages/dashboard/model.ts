import type { DashboardsDashboard as Dashboard } from '../../api.gen.js';
import { own } from '../../data.js';
import { html, nothing } from '../../view.js';
import { hasTime } from '../../format.js';
import { spanSeconds, everyText } from '../../lib/schedule.js';
import { subjectView } from '../../parts/people.js';
import { EVERYONE } from '../../lib/policy.js';
import type { MarkKind } from '../../parts/marks.js';

const SOURCE_NAMES: Record<string, string> = {
  jira_search: 'Jira search', confluence_search: 'Confluence search', salesforce_query: 'Salesforce query', chorus_list_conversations: 'Chorus conversations',
  datadog_search_logs: 'Datadog logs', datadog_list_monitors: 'Datadog monitors', datadog_query_metrics: 'Datadog metrics', github_list_prs: 'GitHub pull requests',
};
const ACRONYMS = new Set(['id', 'url', 'pr', 'cpu', 'api', 'sla', 'slo', 'ip', 'jql', 'sql', 'sha', 'html', 'json', 'utc']);
// The server's own bounds: an interval it cannot read, or one under 30 seconds, counts as five minutes, and none is longer than a day.
const SHORTEST_S = 30;
const DEFAULT_S = 300;
const LONGEST_S = 86400;

export const keyOf = (d: Dashboard) => `${d.label}/${d.id}`;
export const nameOf = (d: Dashboard) => d.name || d.id;

/** The names a prompt holds between {{ and }}, each once, in the order they first appear. */
export function promptInputs(prompt: string | undefined) {
  return [...new Set([...String(prompt || '').matchAll(/\{\{\s*([A-Za-z0-9_]+)\s*\}\}/g)].map(m => m[1] ?? ''))];
}

/** Whether a dashboard is a prompt with inputs: it is not rendered itself, reports are made from it. */
export const isTemplate = (d: Dashboard) => d.kind === 'prompt' && !d.template_id && promptInputs(d.prompt).length > 0;

/** How a dashboard stands: the filter it falls under, the mark and the word. */
export function standing(d: Dashboard): { is: string; mark: MarkKind | ''; word: string } {
  if (d.last_error) return { is: 'failed', mark: 'failed', word: 'Failed' };
  if (hasTime(d.last_sync)) return { is: 'done', mark: 'done', word: 'Refreshed' };
  if (isTemplate(d)) return { is: 'template', mark: '', word: 'Needs inputs' };
  return { is: 'new', mark: '', word: 'Not refreshed yet' };
}

/** How often a dashboard refreshes, from its interval as a Go duration such as 5m or 1h30m0s. */
export function refreshesEvery(interval: string) {
  const given = spanSeconds(interval);
  return everyText(given < SHORTEST_S ? DEFAULT_S : Math.min(given, LONGEST_S));
}

/** The type of a source in words. */
export const sourceTypeName = (type: string) => own(SOURCE_NAMES, type) || type;

/** A key or an identifier as words: open_cases, MergedAt and TENANT read "Open cases", "Merged at" and "Tenant". Text with spaces stays as written. */
export function plainName(key: unknown) {
  const text = String(key ?? '');
  if (!text || /\s/.test(text)) return text;
  const shouted = text === text.toUpperCase();
  const words = text.replace(/__c$/, '').replace(/([a-z0-9])([A-Z])/g, '$1 $2').split(/[\s_.-]+/).filter(Boolean);
  return words.map((word, i) => {
    const lower = word.toLowerCase();
    if (ACRONYMS.has(lower)) return word.toUpperCase();
    if (!shouted && word.length > 1 && word === word.toUpperCase()) return word;
    return i ? lower : lower.charAt(0).toUpperCase() + lower.slice(1);
  }).join(' ') || text;
}

const viewerName = (subject: string) => (subject === EVERYONE ? 'everyone who may use the console' : subjectView(subject).who);

/** The viewers of a restricted dashboard as part of a sentence: people and groups by name, roles in words. */
export function viewersText(viewers: readonly string[] | undefined) {
  const names = (viewers || []).map(viewerName);
  return names.map((name, i) => html`${i ? (i === names.length - 1 ? ' and ' : ', ') : nothing}${name}`);
}
