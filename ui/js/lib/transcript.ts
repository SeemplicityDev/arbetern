import type { SessionsEvent, SessionsInference as Inference } from '../api.gen.js';
import { html, nothing, repeat, trusted } from '../view.js';
import { state } from '../state.js';
import { fmtTime, fmtClock, fmtDateTime, plural, personLabel, capital } from '../format.js';
import { renderMarkdownDoc } from './markdown.js';
import { inferenceRow } from './inference.js';
import { GATEWAY } from './tools.js';
import type { NamedTool } from './tools.js';
import { icon, logo } from '../parts/icons.js';
import { fold } from '../parts/layout.js';
import { mark, status } from '../parts/marks.js';
import type { MarkKind } from '../parts/marks.js';
import { face, person } from '../parts/people.js';

const SHORT_ROWS = 3;
const OPEN_ROWS = 8;
const LONG_ASK = 700;
const LONG_ASK_LINES = 10;

// The pod is told who wrote a request that is not the opener's; that line is the server's, not the person's words.
const WRITTEN_BY = /^Written by [^\n]*, not by the person in the request context\.\n\s*\n/;

const NOT_STORED = 'Not stored: this session read data from a sensitive integration, so its text and what its steps were called with are kept out of the transcript.';

const HINTS = ['command', 'pattern', 'path', 'url'];
const LEADING = [...HINTS, 'oldString', 'newString'];

/** Who wrote a request, as an event, the session's record or the person's own sign-in names them. */
interface Speaker {
  id?: string;
  name?: string;
  email?: string;
}

interface Prompt {
  text: string;
  speaker: Speaker | null;
}

interface Said {
  kind: 'text';
  id: number;
  text: string;
  markup: string;
}

interface Step {
  kind: 'step';
  id: number;
  tool: string;
  at: string;
  endedAt: string;
  /** lost: the request ended before the tool's result arrived. */
  state: 'running' | 'done' | 'failed' | 'lost';
  took: number;
  error: string;
  args: Record<string, string> | null;
  exit: number | null;
  withheld: boolean;
}

interface Note {
  kind: 'note';
  id: number;
  text: string;
}

/** A part of a request that ran beside the others, in a conversation of its own. */
interface Agent {
  kind: 'agent';
  id: number;
  n: number;
  name: string;
  prompt: string;
  at: string;
  endedAt: string;
  items: Item[];
  /** '' until it ends; lost: the request ended before the subagent reported. */
  outcome: string;
  /** Its answer as markup. */
  answer: string;
}

type Item = Said | Step | Note | Agent;

/** One request of a session: what was asked, what the work on it left and how it ended. */
interface Turn {
  key: string;
  at: string;
  /** '' is a request, notes holds what happened outside of one, unrun is a request that never began. */
  kind: '' | 'notes' | 'unrun';
  prompt: Prompt | null;
  speaker: Speaker | null;
  items: Item[];
  /** The subagents of the request, by number. */
  agents: Map<number, Agent>;
  /** The calls the inference model made for the request. */
  cards: Inference[];
  running: boolean;
  started: boolean;
  ended: boolean;
  outcome: string;
  /** The answer as markup. */
  answer: string;
  withheld: boolean;
  unstored: boolean;
  /** Its events arrived while it was in progress. */
  watched: boolean;
  /** arbetern asked for it, not a person: the session was out of tokens. */
  wrapUp: boolean;
}

interface Waiting {
  mine: boolean;
  text: unknown;
}

interface Options {
  namer: (tool: string) => NamedTool;
  /** What an open step waits for, when it waits for an approval. */
  waiting: (tool: string) => Waiting | null;
  /** Opens or closes a fold and draws again. */
  toggle: (key: string, open: boolean) => void;
  /** Says who asked, for a session more than one person writes to. */
  names?: boolean;
  /** The key of the request the session's record says is in progress. */
  current?: string;
  /** The session has ended. */
  over?: boolean;
}

/** A session's events, which arrive in seq order, as requests; a step is updated when its result arrives. */
export class Transcript {
  declare lastSeq: number;
  declare turns: Turn[];
  declare byKey: Map<string, Turn>;
  declare calls: Map<string, { step: Step; turn: Turn }>;
  declare prompts: Map<string, Prompt>;
  declare parked: Map<string, { at: string; cards: Inference[] }>;
  declare folds: Map<string, boolean>;
  /** The key of the request in progress. */
  declare open: string | null;
  declare toolMs: number;

  constructor() {
    this.lastSeq = 0;
    this.turns = [];
    this.byKey = new Map();
    this.calls = new Map();
    this.prompts = new Map();
    this.parked = new Map();
    this.folds = new Map();
    this.open = null;
    this.toolMs = 0;
  }

  /** Whether a request has started and not ended. */
  get running() { return this.open !== null }

  get empty() { return !this.turns.length }

  /** Whether the person opened a fold; initial is what it is before they touch it. */
  isOpen(key: string, initial: boolean) { return this.folds.get(key) ?? initial }

  turn(key: string, at: string, kind: Turn['kind'] = '') {
    let turn = this.byKey.get(key);
    if (turn) return turn;
    turn = { key, at, kind, prompt: null, speaker: null, items: [], agents: new Map(), cards: [], running: false, started: false, ended: false, outcome: '', answer: '', withheld: false, unstored: false, watched: false, wrapUp: false };
    this.byKey.set(key, turn);
    this.turns.push(turn);
    if (key) turn.prompt = this.prompts.get(key) || null;
    const parked = this.parked.get(key);
    if (parked) turn.cards.push(...parked.cards);
    this.parked.delete(key);
    return turn;
  }

  /** Shows a request the session's record names before its first event has arrived. */
  expect(key: string, at: string) {
    if (key) this.turn(key, at);
  }

  /** Shows a call of the inference model with its request, once that request is on the page. */
  attach(key: string, card: Inference, at: string) {
    const turn = this.byKey.get(key);
    if (turn) { turn.cards.push(card); return }
    if (!this.parked.has(key)) this.parked.set(key, { at, cards: [] });
    this.parked.get(key)?.cards.push(card);
  }

  /** Shows what still waits for a request that will never begin, as a request of its own. */
  settle() {
    for (const [key, { at }] of this.parked) this.turn(key, at, 'unrun');
  }

  /** Records what was asked in a request, when the console knows it; most events carry only the request's key. */
  setPrompt(key: string, text: string, speaker?: Speaker | null) {
    text = String(text || '').replace(WRITTEN_BY, '');
    if (!key || !text) return;
    const known = this.prompts.get(key);
    const prompt = { text, speaker: speaker || (known && known.speaker) || null };
    this.prompts.set(key, prompt);
    const turn = this.byKey.get(key);
    if (turn) turn.prompt = prompt;
  }

  /** Adds the events not seen yet and answers how many they were. */
  add(events: SessionsEvent[] | null | undefined) {
    let added = 0;
    for (const e of events || []) {
      if (!e || typeof e.seq !== 'number' || e.seq <= this.lastSeq) continue;
      this.lastSeq = e.seq;
      this.one(e);
      added++;
    }
    const open = this.open === null ? null : this.byKey.get(this.open);
    if (open) open.watched = true;
    return added;
  }

  one(e: SessionsEvent) {
    const key = e.turn || '';
    const turn = this.turn(key, e.at, key ? '' : 'notes');
    const agent = turn.agents.get(e.agent || 0);
    const items = agent ? agent.items : turn.items;
    switch (e.type) {
      case 'turn.started': {
        const by = e.by || e.by_id ? { id: e.by_id, name: e.by } : null;
        if (by) turn.speaker = by;
        if (e.text) this.setPrompt(key, e.text, by || undefined);
        if (e.withheld) turn.unstored = true;
        turn.wrapUp = !!e.wrap_up;
        this.open = key;
        turn.started = true;
        turn.running = true;
        break;
      }
      case 'text':
        if (e.withheld) { turn.withheld = true; break }
        items.push({ kind: 'text', id: e.seq, text: (e.text || '').trim(), markup: renderMarkdownDoc(e.text || '') });
        break;
      case 'tool.called': {
        const step = newStep(e);
        step.args = e.args || null;
        step.withheld = !!e.withheld;
        if (e.withheld) turn.withheld = true;
        items.push(step);
        if (e.call_id) this.calls.set(e.call_id, { step, turn });
        break;
      }
      case 'tool.done': {
        const call = e.call_id ? this.calls.get(e.call_id) : null;
        let step = call && call.step;
        if (!step) {
          step = newStep(e);
          items.push(step);
        }
        if (e.withheld) turn.withheld = true;
        if (typeof e.exit === 'number') step.exit = e.exit;
        step.took = Math.max(0, new Date(e.at).getTime() - new Date(step.at).getTime());
        step.endedAt = e.at;
        step.state = e.failed ? 'failed' : 'done';
        if (e.failed && e.text) step.error = e.text;
        // The step that started the subagents lasts as long as they do, so theirs would count twice.
        if (!agent) this.toolMs += step.took;
        if (e.call_id) this.calls.delete(e.call_id);
        break;
      }
      case 'note':
        if (e.withheld) { turn.withheld = true; break }
        items.push({ kind: 'note', id: e.seq, text: e.text || '' });
        break;
      case 'subagent.started': {
        if (e.withheld) turn.withheld = true;
        const n = e.agent || 0;
        const started: Agent = { kind: 'agent', id: e.seq, n, name: e.text || `Part ${n}`, prompt: e.args?.prompt || '', at: e.at, endedAt: '', items: [], outcome: '', answer: '' };
        turn.agents.set(n, started);
        turn.items.push(started);
        break;
      }
      case 'subagent.ended':
        if (e.withheld) turn.withheld = true;
        if (!agent) break;
        agent.endedAt = e.at;
        agent.outcome = e.outcome || 'failed';
        agent.answer = e.text ? renderMarkdownDoc(e.text) : '';
        break;
      case 'turn.ended': {
        if (e.withheld) turn.withheld = true;
        if (this.open === key) this.open = null;
        turn.running = false;
        turn.ended = true;
        turn.outcome = e.outcome || '';
        const text = (e.text || '').trim();
        const last = turn.items[turn.items.length - 1];
        // The final answer usually repeats the last text the request produced; that text becomes the answer instead of being shown twice.
        if (text && last && last.kind === 'text' && last.text === text) {
          turn.items.pop();
          turn.answer = last.markup;
        } else if (text) {
          turn.answer = renderMarkdownDoc(text);
        }
        for (const [id, call] of this.calls) {
          if (call.turn !== turn) continue;
          call.step.state = 'lost';
          this.calls.delete(id);
        }
        for (const a of turn.agents.values()) a.outcome ||= 'lost';
        break;
      }
      default:
        turn.items.push({ kind: 'note', id: e.seq, text: `${e.type || 'event'}${e.text ? ': ' + e.text : ''}` });
    }
  }
}

function newStep(e: SessionsEvent): Step {
  return { kind: 'step', id: e.seq, tool: e.tool || 'tool', at: e.at, endedAt: '', state: 'running', took: 0, error: '', args: null, exit: null, withheld: false };
}

const secs = (ms: number) => `${(ms / 1000).toFixed(1)} s`;
const isMe = (p: Speaker | null) => !!(p && p.id && state.me && p.id === state.me.id);

function clipped(text: string) {
  const lines = text.split('\n').slice(0, LONG_ASK_LINES).join('\n');
  return `${lines.slice(0, LONG_ASK).trimEnd()}…`;
}

function requestView(model: Transcript, turn: Turn, o: Options) {
  const who = (turn.prompt && turn.prompt.speaker) || turn.speaker;
  const id = who && who.id;
  const name = who ? personLabel(who) : '';
  const text = turn.prompt ? turn.prompt.text : '';
  const long = turn.wrapUp || text.length > LONG_ASK || text.split('\n').length > LONG_ASK_LINES;
  const foldKey = `ask:${turn.key}`;
  const whole = !long || model.isOpen(foldKey, false);
  const asker = turn.wrapUp ? 'arbetern, to wrap up' : o.names && (id || name) ? html`${person(id, name)}${isMe(who) ? ', you' : ''}` : '';
  return html`<div class="turn request bleed">
    ${turn.wrapUp ? html`<span class="turn-logo">${logo(28, true)}</span>` : face(id, name)}
    <div class="asked">
      ${asker ? html`<div class="small dim">${asker}</div>` : nothing}
      ${text ? html`<p>${whole ? text : turn.wrapUp ? text.split('\n', 1)[0] : clipped(text)}</p>` : html`<p class="dim">${turn.unstored ? 'What was asked is not stored.' : 'What was asked is not on record.'}</p>`}
      ${long ? html`<button type="button" class="link" aria-expanded=${whole ? 'true' : 'false'} @click=${() => o.toggle(foldKey, !whole)}>${whole ? 'Show less of the request' : 'Show the whole request'}</button>` : nothing}
    </div>
    <span class="turn-time" title=${fmtDateTime(turn.at)}>${fmtTime(turn.at)} UTC</span>
  </div>`;
}

function argRows(args: Record<string, string>) {
  const rank = (name: string) => (LEADING.includes(name) ? LEADING.indexOf(name) : LEADING.length);
  return Object.entries(args).sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b));
}

// A value this long can be taller than its box, which then scrolls and has to be reachable from the keyboard.
const scrolls = (value: string) => value.length > 400 || value.split('\n').length > 12;

// The pod's own tools are named after what they are, so the row says what one ran; a gateway tool's name says it already.
function ranOf(step: Step) {
  if (!step.args || step.tool.startsWith(GATEWAY)) return '';
  const args = step.args;
  return HINTS.map(name => args[name]).find(Boolean) || '';
}

function stepView(model: Transcript, step: Step, o: Options) {
  const { name, place } = o.namer(step.tool);
  const wait = step.state === 'running' && !o.over ? o.waiting(step.tool) : null;
  const key = `step:${step.id}`;
  const open = model.isOpen(key, step.state === 'failed');
  const shown = step.state === 'failed' ? status('failed', 'Failed')
    : step.state === 'lost' || (step.state === 'running' && o.over) ? status('paused', 'No result reported')
      : step.state === 'running' ? (wait ? status(wait.mine ? 'waiting' : 'paused', wait.text) : status('working', 'Running'))
        : nothing;
  const timed = step.state === 'done' || step.state === 'failed';
  const ran = ranOf(step);
  return html`<button type="button" class="step" aria-expanded=${open ? 'true' : 'false'} aria-controls="step-more-${step.id}" @click=${() => o.toggle(key, !open)}>
      <span class="step-what"><span class="step-name">${name}</span>${shown === nothing ? nothing : html`<span class="step-state small">${shown}</span>`}${ran ? html`<span class="step-ran mono small dim">${ran}</span>` : nothing}</span>
      <span class="dim small">${place}</span>
      <span class="num dim small">${timed ? secs(step.took) : ''}</span>
      ${icon('opens', { size: 16 })}
    </button>
    <div class="output step-more" id="step-more-${step.id}" role="group" aria-label="More about this step" ?hidden=${!open}>
      ${step.error ? html`<p class="as-written">${step.error}</p>` : nothing}
      ${step.withheld ? html`<p class="small dim">What this step was called with is not stored.</p>` : nothing}
      <dl class="step-facts mono">
        ${step.args ? argRows(step.args).map(([name, value]) => html`<dt>${name}</dt><dd class="as-written" tabindex=${scrolls(value) ? '0' : nothing}>${value}</dd>`) : nothing}
        <dt class="apart">Tool</dt><dd class="apart">${step.tool}</dd>
        ${step.exit === null ? nothing : html`<dt>Exit status</dt><dd>${step.exit}</dd>`}
        <dt>Started</dt><dd>${fmtClock(step.at)} UTC</dd>
        ${step.endedAt ? html`<dt>Ended</dt><dd>${fmtClock(step.endedAt)} UTC</dd>` : nothing}
      </dl>
    </div>`;
}

const stepsOf = (items: Item[]): Step[] => items.flatMap(i => (i.kind === 'step' ? [i] : i.kind === 'agent' ? stepsOf(i.items) : []));

function agentState(agent: Agent, over: boolean | undefined) {
  switch (agent.outcome || (over ? 'lost' : '')) {
    case '': return status('working', 'Working');
    case 'failed': return status('failed', 'Failed');
    case 'interrupted': return status('paused', 'Stopped');
    case 'lost': return status('paused', 'No result reported');
  }
  return nothing;
}

function agentView(model: Transcript, agent: Agent, o: Options): unknown {
  const key = `agent:${agent.id}`;
  const open = model.isOpen(key, false);
  const shown = agentState(agent, o.over);
  const n = stepsOf(agent.items).length;
  const took = agent.endedAt ? secs(Math.max(0, new Date(agent.endedAt).getTime() - new Date(agent.at).getTime())) : '';
  return html`<button type="button" class="step" aria-expanded=${open ? 'true' : 'false'} aria-controls="agent-${agent.id}" @click=${() => o.toggle(key, !open)}>
      <span class="step-what"><span class="step-name">${agent.name}</span>${shown === nothing ? nothing : html`<span class="step-state small">${shown}</span>`}${n ? html`<span class="small dim">${plural(n, 'step')}</span>` : nothing}</span>
      <span class="dim small">Subagent ${agent.n}</span>
      <span class="num dim small">${took}</span>
      ${icon('opens', { size: 16 })}
    </button>
    <div class="agent-work" id="agent-${agent.id}" role="group" aria-label="What subagent ${agent.n} did" ?hidden=${!open}>
      ${agent.prompt ? html`<p class="agent-asked small dim as-written" tabindex=${scrolls(agent.prompt) ? '0' : nothing}>${agent.prompt}</p>` : nothing}
      ${repeat(agent.items, r => r.id, r => rowView(model, r, o))}
      ${agent.answer ? html`<div class="step-say prose">${trusted(agent.answer)}</div>` : nothing}
    </div>`;
}

function rowView(model: Transcript, item: Item, o: Options) {
  if (item.kind === 'step') return stepView(model, item, o);
  if (item.kind === 'agent') return agentView(model, item, o);
  if (item.kind === 'text') return html`<div class="step-say prose">${trusted(item.markup)}</div>`;
  return html`<p class="step-note small dim">${icon('info', { size: 16 })}<span>${capital(item.text)}</span></p>`;
}

// The shape and the words of a request's work: what it is doing, or how it ended.
function workState(turn: Turn, steps: Step[], wait: Waiting | null, o: Options): [kind: MarkKind | '', words: unknown] {
  const n = steps.length;
  const after = n ? `after ${plural(n, 'step')}` : 'before its first step';
  if (turn.running && !o.over) {
    if (wait) return [wait.mine ? 'waiting' : 'paused', wait.text];
    return ['working', n ? `Working, ${plural(n, 'step')} so far` : 'Working'];
  }
  if (turn.running) return ['paused', `Did not finish: the session ended ${after}`];
  if (!turn.ended) {
    if (turn.kind) return ['', ''];
    return turn.key === o.current && !o.over ? ['working', 'Starting'] : ['paused', 'Did not start'];
  }
  switch (turn.outcome) {
    case 'succeeded': return ['done', n ? `${plural(n, 'step')} in ${secs(turn.items.reduce((sum, i) => sum + (i.kind === 'step' ? i.took : 0), 0))}` : ''];
    case 'failed': return ['failed', `Failed ${after}`];
    case 'interrupted': return ['paused', `Stopped ${after}`];
    case 'max_steps': return ['paused', `Stopped at the step limit, ${after}`];
    case 'max_tokens': return ['paused', `Stopped at the token limit, ${after}`];
    case 'no_room': return ['paused', `Stopped for lack of room, ${after}`];
  }
  return ['done', turn.outcome ? capital(turn.outcome) : 'Ended'];
}

function workView(model: Transcript, turn: Turn, index: number, o: Options) {
  const rows = turn.items;
  const steps = stepsOf(rows);
  const wait = turn.running && !o.over ? steps.map(s => (s.state === 'running' ? o.waiting(s.tool) : null)).find(Boolean) || null : null;
  const [kind, words] = workState(turn, steps, wait, o);
  const plain = turn.ended && turn.outcome === 'succeeded';
  if (!rows.length && (plain || !kind)) return nothing;
  const short = rows.length <= SHORT_ROWS;
  const foldKey = `work:${turn.key}`;
  const open = short || model.isOpen(foldKey, turn.watched || turn.running || rows.length <= OPEN_ROWS);
  const list = html`<div id="steps-${index}" ?hidden=${!open}>${repeat(rows, r => r.id, r => rowView(model, r, o))}</div>`;
  const head = short
    ? (plain || !words ? nothing : html`<p class="steps-state">${words}</p>`)
    : fold({ open, text: words || plural(rows.length, 'line'), onToggle: () => o.toggle(foldKey, !open), controls: `steps-${index}`, after: true });
  return html`<div class="turn steps ${short ? 'short' : ''}">
    <span class="steps-mark">${kind ? mark(kind) : nothing}</span>
    <div class="turn-body">${head}${list}</div>
  </div>`;
}

function turnView(model: Transcript, turn: Turn, index: number, o: Options) {
  if (turn.kind === 'notes') {
    return html`<section aria-label="Notes of the session">${workView(model, turn, index, o)}</section>`;
  }
  const label = turn.kind === 'unrun' ? 'Request that did not run' : `Request at ${fmtTime(turn.at)} UTC`;
  return html`<section aria-label=${label}>
    ${requestView(model, turn, o)}
    ${turn.cards.length ? html`<div class="turn prep"><div class="turn-body">${turn.cards.map(inferenceRow)}</div></div>` : nothing}
    ${turn.kind === 'unrun' ? html`<div class="turn steps short"><span class="steps-mark">${mark('paused')}</span><div class="turn-body"><p class="steps-state">Did not run</p></div></div>` : workView(model, turn, index, o)}
    ${turn.withheld ? html`<div class="turn"><div class="turn-body"><p class="step-note small dim">${icon('lock', { size: 16 })}<span>${NOT_STORED}</span></p></div></div>` : nothing}
    ${turn.answer ? html`<div class="turn"><span class="turn-logo">${logo(28, true)}</span><div class="turn-body"><div class="say prose">${trusted(turn.answer)}</div></div></div>` : nothing}
  </section>`;
}

/** The transcript as requests: what was asked, the steps it took and what arbetern answered. */
export function transcriptView(model: Transcript, options: Options) {
  return repeat(model.turns, turn => turn.key, (turn, index) => turnView(model, turn, index, options));
}
