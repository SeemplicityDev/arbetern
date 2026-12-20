import { elem, escapeHtml, fmtClock, fmtDateTime, personLabel } from '../dom.js';
import { renderMarkdownDoc } from './markdown.js';
import { faceHtml, nameOf, personHtml } from './people.js';

const OUTCOMES = {
  succeeded: ['ok', 'answered'],
  failed: ['failed', 'failed'],
  interrupted: ['paused', 'interrupted'],
  max_steps: ['auto', 'hit the step limit'],
};

// The pod is told who wrote a request that is not the opener's; that line is the server's, not the person's words.
const WRITTEN_BY = /^Written by [^\n]*, not by the person in the request context\.\n\s*\n/;

/**
 * Append-only view of a session's events. Events arrive in seq order; a tool call's row is updated in place when its
 * result arrives, everything else is added below what is already there so scroll position and selection survive.
 */
export class Transcript {
  constructor(root, { roleOf = () => '' } = {}) {
    this.root = root;
    this.roleOf = roleOf;
    this.lastSeq = 0;
    this.turns = new Map();
    this.calls = new Map();
    this.prompts = new Map();
    this.open = null;
    this.count = 0;
    this.parked = new Map();
    root.innerHTML = '';
  }

  /** Whether a turn has started and not ended. */
  get running() { return !!this.open; }

  /** Shows node in the turn of key, between what was asked and what happened, once that turn has begun. */
  attach(key, node, at) {
    const turn = this.turns.get(key);
    if (turn) { turn.body.before(node); return; }
    if (!this.parked.has(key)) this.parked.set(key, { at, nodes: [] });
    this.parked.get(key).nodes.push(node);
  }

  /** Labels the calls still open that wait for an approval; waitFor gets a call's tool name and answers what to show, or ''. */
  markWaiting(waitFor) {
    for (const { row } of this.calls.values()) {
      const wait = waitFor(row.querySelector('code').textContent);
      row.classList.toggle('waiting', !!wait);
      row.querySelector('.tr-tool-state').textContent = wait || 'running…';
    }
  }

  /** Shows what is still waiting for a turn that will never begin, under a section of its own. */
  settle() {
    for (const [key, { at }] of this.parked) this.turn(key, at, 'Not run');
  }

  /** Records what was asked in a turn, when the console knows it; events carry only the turn's key. */
  setPrompt(key, text, speaker) {
    text = String(text || '').replace(WRITTEN_BY, '');
    if (!key || !text) return;
    const known = this.prompts.get(key);
    this.prompts.set(key, { text, speaker: speaker || (known && known.speaker) });
    const turn = this.turns.get(key);
    if (turn) this.fillPrompt(turn, key);
  }

  fillWho(turn, speaker) {
    const id = speaker && speaker.id;
    const name = nameOf(id, personLabel(speaker));
    if (!name || turn.who) return;
    const role = this.roleOf(speaker);
    turn.who = elem('div', 'turn-who');
    turn.who.innerHTML = `${faceHtml(name, { small: true, id })}<span>${personHtml(id, name)}${role ? ` · ${escapeHtml(role)}` : ''}</span>`;
    turn.ask.before(turn.who);
  }

  fillPrompt(turn, key) {
    const p = this.prompts.get(key);
    if (!p) return;
    if (!turn.prompted) {
      turn.prompted = true;
      const box = elem('div', 'turn-prompt');
      turn.ask = elem('div', 'turn-ask', p.text);
      box.appendChild(turn.ask);
      turn.head.after(box);
    }
    this.fillWho(turn, p.speaker);
  }

  turn(key, at, name) {
    let turn = this.turns.get(key);
    if (turn) return turn;
    const section = elem('section', 'turn');
    const head = elem('header', 'turn-head');
    const label = name || (key ? `Turn ${this.turns.size + 1}` : 'Session');
    head.innerHTML = `<span class="turn-n">${escapeHtml(label)}</span><span class="turn-at" title="${escapeHtml(fmtDateTime(at))}">${escapeHtml(fmtClock(at))}</span><span class="turn-state"></span>`;
    const body = elem('div', 'turn-body');
    section.append(head, body);
    this.root.appendChild(section);
    turn = { section, head, body, state: head.querySelector('.turn-state'), lastText: '', lastTextEl: null, prompted: false };
    this.turns.set(key, turn);
    if (key) this.fillPrompt(turn, key);
    for (const node of this.parked.get(key)?.nodes || []) body.before(node);
    this.parked.delete(key);
    return turn;
  }

  add(events) {
    let added = 0;
    for (const e of events || []) {
      if (!e || typeof e.seq !== 'number' || e.seq <= this.lastSeq) continue;
      this.lastSeq = e.seq;
      this.one(e);
      added++;
    }
    this.count += added;
    return added;
  }

  withheld(turn) {
    if (turn.withheld) return;
    turn.withheld = true;
    turn.body.appendChild(elem('div', 'tr-note', 'Not stored: this session read data from a sensitive integration, so its text is kept out of the transcript.'));
    turn.lastTextEl = null;
  }

  one(e) {
    const key = e.turn || '';
    const turn = this.turn(key, e.at);
    switch (e.type) {
      case 'turn.started':
        if (e.text) this.setPrompt(key, e.text, e.by || e.by_id ? { id: e.by_id, name: e.by } : undefined);
        this.open = key;
        turn.section.classList.add('running');
        turn.state.innerHTML = '<span class="status-pill info live">working</span>';
        break;
      case 'text': {
        if (e.withheld) { this.withheld(turn); break; }
        const el = elem('div', 'tr-text rich');
        el.innerHTML = renderMarkdownDoc(e.text || '');
        turn.body.appendChild(el);
        turn.lastText = (e.text || '').trim();
        turn.lastTextEl = el;
        break;
      }
      case 'tool.called': {
        const row = elem('div', 'tr-tool pending');
        row.innerHTML = `<span class="tr-dot"></span><code>${escapeHtml(e.tool || 'tool')}</code><span class="tr-tool-state">running…</span><span class="tr-time">${escapeHtml(fmtClock(e.at))}</span>`;
        turn.body.appendChild(row);
        if (e.call_id) this.calls.set(e.call_id, { row, at: e.at });
        turn.lastTextEl = null;
        break;
      }
      case 'tool.done': {
        let call = e.call_id ? this.calls.get(e.call_id) : null;
        if (!call) {
          const row = elem('div', 'tr-tool');
          row.innerHTML = `<span class="tr-dot"></span><code>${escapeHtml(e.tool || 'tool')}</code><span class="tr-tool-state"></span><span class="tr-time">${escapeHtml(fmtClock(e.at))}</span>`;
          turn.body.appendChild(row);
          call = { row, at: e.at };
        }
        const took = new Date(e.at) - new Date(call.at);
        call.row.classList.remove('pending');
        call.row.classList.add(e.failed ? 'failed' : 'done');
        call.row.querySelector('.tr-tool-state').textContent = (e.failed ? 'failed' : 'done') + (took >= 100 ? ` · ${(took / 1000).toFixed(1)} s` : '');
        if (e.failed && e.text) call.row.after(elem('div', 'tr-tool-error', e.text));
        if (e.call_id) this.calls.delete(e.call_id);
        break;
      }
      case 'note':
        if (e.withheld) { this.withheld(turn); break; }
        turn.body.appendChild(elem('div', 'tr-note', e.text || ''));
        turn.lastTextEl = null;
        break;
      case 'turn.ended': {
        if (e.withheld) this.withheld(turn);
        if (this.open === key) this.open = null;
        turn.section.classList.remove('running');
        const [cls, label] = OUTCOMES[e.outcome] || ['paused', e.outcome || 'ended'];
        turn.state.innerHTML = `<span class="status-pill ${cls}">${escapeHtml(label)}</span>${e.steps ? `<span class="turn-steps">${Number(e.steps)} step${Number(e.steps) === 1 ? '' : 's'}</span>` : ''}`;
        const text = (e.text || '').trim();
        // The final answer usually repeats the last text the turn produced; mark that block instead of printing it twice.
        if (text && text === turn.lastText && turn.lastTextEl) {
          turn.lastTextEl.classList.add('answer');
        } else if (text) {
          const el = elem('div', 'tr-text rich answer');
          el.innerHTML = renderMarkdownDoc(text);
          turn.body.appendChild(el);
        }
        for (const [id, call] of this.calls) {
          if (!turn.body.contains(call.row)) continue;
          call.row.classList.remove('pending');
          call.row.querySelector('.tr-tool-state').textContent = 'no result reported';
          this.calls.delete(id);
        }
        break;
      }
      default:
        turn.body.appendChild(elem('div', 'tr-note', `${e.type || 'event'}${e.text ? ': ' + e.text : ''}`));
    }
  }
}
