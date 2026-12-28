import type { CommandsUserContextMetrics, CommandsUserContextTurn } from '../api.gen.js';
import { html, nothing, repeat, trusted } from '../view.js';
import { fmtDateTime, fmtInt, plural } from '../format.js';
import { renderMarkdownDoc, renderSlackMarkdown } from '../lib/markdown.js';
import { fold, outLink } from './layout.js';
import { search } from './fields.js';
import { noMatch, none } from './states.js';
import { ago } from './people.js';

export const UNNAMED_CHANNEL = 'A channel arbetern cannot name';

/** Where a Slack channel opens in Slack. */
export const slackChannel = (id: string) => `https://slack.com/app_redirect?channel=${encodeURIComponent(id)}`;

/** Whether the prose was written from other turns than those remembered now. */
export const staleProse = (d: { summary?: string; summary_for?: string; fingerprint?: string }) =>
  !!(d.summary && d.summary_for && d.fingerprint && d.summary_for !== d.fingerprint);

/** Written prose in its paragraphs. */
export const paragraphs = (text: string) => html`<div class="prose memory-prose">${text.split(/\n\s*\n/).map(par => html`<p>${par.trim()}</p>`)}</div>`;

/** The prose arbetern wrote from what it remembers, with when it wrote it and from what; missing stands there until it has. */
export function writtenProse({ summary, at, stale = false, from, missing }: { summary?: string; at?: string; stale?: boolean; from: string; missing: unknown }) {
  if (!summary) return none(missing);
  return html`${paragraphs(summary)}
    <p class="small dim memory-written">Written ${ago(at, 'at a time not recorded')} from ${from}${stale ? ' as they stood then' : ''}.</p>`;
}

/** What a list of remembered turns holds between two draws. */
export interface TurnsState {
  query: string;
  /** The ids of the turns that are unfolded. */
  open: Set<string>;
}

export interface TurnsHandlers {
  query: (value: string) => void;
  clearQuery: () => void;
  toggle: (id: string) => void;
}

/** The handlers of a list of turns that keeps its state in state and draws after each change. */
export const turnsHandlers = (state: TurnsState, draw: () => void): TurnsHandlers => ({
  query: value => { state.query = value; draw() },
  clearQuery: () => { state.query = ''; draw() },
  toggle: id => { if (!state.open.delete(id)) state.open.add(id); draw() },
});

/** The channels one person asked in, as rows for ranked bars; link gives the console address of a named channel's page, where the page shows one. */
export function channelRows(m: Partial<CommandsUserContextMetrics> | undefined, link: (id: string) => string = () => '') {
  return (m?.channels || []).map(c => {
    const path = c.label ? link(c.name) : '';
    return {
      count: c.count,
      name: c.label ? (path ? html`<a href=${path}>${c.label}</a>` : c.label) : outLink(slackChannel(c.name), UNNAMED_CHANNEL),
      note: c.label ? '' : c.note || 'This channel has no name yet.',
    };
  });
}

/** Names where a turn of one person was asked, by the names their counts have for the channels. */
export function placeNamer(m: Partial<CommandsUserContextMetrics> | undefined) {
  const labels = new Map((m?.channels || []).filter(c => c.label).map((c): [string, string | undefined] => [c.name, c.label]));
  return (turn: CommandsUserContextTurn) => (turn.channel ? labels.get(turn.channel) || 'Slack' : 'Console');
}

/** The words of a list of turns, as its search box and its open turn say them. */
export interface TurnsWords {
  noun: string;
  search: string;
  /** Who asked, in "what … asked": "you", or "was" for turns of other people. */
  searched: string;
  /** What stands over the question of an open turn where every turn is of one person, such as "You asked". */
  asked?: string;
}

/** Remembered turns, newest first, under a search over what was asked and answered. who names the asker of a turn, for turns of several people; where names its place, for turns of several places. */
export function turnsList({ turns, state, on, words, where, who }: {
  turns: CommandsUserContextTurn[]; state: TurnsState; on: TurnsHandlers; words: TurnsWords;
  where?: (turn: CommandsUserContextTurn) => string; who?: (turn: CommandsUserContextTurn) => unknown;
}) {
  const q = state.query.trim().toLowerCase();
  const hits = turns.filter(t => !q || (t.question || '').toLowerCase().includes(q) || (t.answer || '').toLowerCase().includes(q));
  const row = (t: CommandsUserContextTurn) => {
    const open = state.open.has(t.id);
    return html`<li class="memory-turn">
      <div class="small dim">${fmtDateTime(t.at)}</div>
      ${who ? html`<div class="small memory-who">${who(t)}</div>` : nothing}
      <div>
        ${fold({ open, text: html`<span class="memory-asked ${t.question ? '' : 'dim'}">${t.question || 'No question was recorded'}</span>`, onToggle: () => on.toggle(t.id) })}
        ${open ? html`<div class="memory-more">
          ${t.question ? html`<p class="small dim">${who ? html`${who(t)} asked` : words.asked}</p><p class="memory-question as-written">${t.question}</p>` : nothing}
          <p class="small dim">arbetern answered</p>
          ${t.channel
            ? html`<div class="prose slack">${trusted(renderSlackMarkdown(t.answer || ''))}</div>`
            : html`<div class="prose">${trusted(renderMarkdownDoc(t.answer || ''))}</div>`}
        </div>` : nothing}
      </div>
      ${where ? html`<div class="small dim memory-where">${where(t)}</div>` : nothing}
    </li>`;
  };
  return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${search({ label: words.search, value: state.query, onInput: on.query })}
      <p class="count small dim" aria-live="polite">${hits.length === turns.length ? plural(turns.length, words.noun) : `${fmtInt(hits.length)} of ${plural(turns.length, words.noun)}`}</p>
    </form>
    ${hits.length
      ? html`<ul class="memory-turns ${who ? 'by-person' : ''} ${where ? '' : 'one-place'}" aria-label="Remembered ${words.noun}s, the newest first">${repeat(hits, t => t.id, row)}</ul>`
      : noMatch({ title: `No remembered ${words.noun} matches`, note: `The search looks in what ${words.searched} asked and in what arbetern answered.`, clear: on.clearQuery, clearLabel: 'Clear the search' })}`;
}
