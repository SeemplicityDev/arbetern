/** Text made safe to put into markup. Only this module builds markup from strings; pages show its results through trusted(). */
export function escapeHtml(str: unknown) {
  return String(str == null ? '' : str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function linkifyEscaped(s: string) {
  return s.replace(/(https?:\/\/[^\s<>"')]+?)(?=[)\].,;:!?]*(\s|$))/g, '<a href="$1" target="_blank" rel="noopener">$1</a>');
}

function stasher() {
  const items: string[] = [];
  // An item holds placeholders of earlier items only; the bound keeps a NUL in the input from recursing forever.
  const restore = (s: string, below = items.length): string => s.replace(/\u0000(\d+)\u0000/g, (m, i: string) => (+i < below ? restore(items[+i] ?? '', +i) : m));
  return { keep: (html: string) => '\u0000' + (items.push(html) - 1) + '\u0000', restore };
}

interface Mark {
  tags: readonly [single: string, double: string];
  inWord?: boolean;
  run?: number;
}

type Marks = Readonly<Record<string, Mark>>;

interface Delimiter {
  ch: string;
  tags: Mark['tags'];
  n: number;
  len: number;
  shut: string;
  open: string;
  prev: Delimiter | null;
  next: Delimiter | null;
  canOpen: boolean;
  canClose: boolean;
}

const isSpace = (c: string) => !c || /\s/u.test(c);
// \u0000 brackets a stashed code span or link, where CommonMark sees a backtick or bracket.
const isPunct = (c: string) => /[\p{P}\p{S}\u0000]/u.test(c);
// CommonMark's rule of three.
const pairs = (o: Delimiter, c: Delimiter) => o.ch === c.ch && o.canOpen && !((o.canClose || c.canOpen) && c.len % 3 && (o.len + c.len) % 3 === 0);

// tags[0] is for a single delimiter, tags[1] for a double. Only inWord marks open or close inside a word; Slack's never do.
const MARKDOWN: Marks = { '*': { tags: ['em', 'strong'], inWord: true }, _: { tags: ['em', 'strong'] }, '~': { tags: ['del', 'del'], inWord: true, run: 2 } };
const BOLD: Mark = { tags: ['strong', 'strong'] };
const MRKDWN: Marks = { '*': BOLD, _: { tags: ['em', 'em'] }, '~': { tags: ['del', 'del'] } };
const RICH: Marks = { '*': BOLD };

// Emphasis by CommonMark's delimiter runs (spec 6.2) over escaped text; with escapes, a backslash makes a delimiter literal.
function emphasize(s: string, marks: Marks, escapes?: boolean) {
  const parts: (string | Delimiter)[] = [];
  let at = 0;
  let first: Delimiter | null = null;
  let last: Delimiter | null = null;
  for (const m of s.matchAll(escapes ? /\\[\s\S]|([*_~])\1*/g : /([*_~])\1*/g)) {
    const run = m[0], i = m.index, ch = m[1];
    if (!ch) {
      const escaped = run.charAt(1);
      if (marks[escaped]) { parts.push(s.slice(at, i), escaped); at = i + 2 }
      continue;
    }
    const mark = marks[ch];
    if (!mark || (mark.run && run.length !== mark.run)) continue;
    const before = s.slice(Math.max(0, i - 2), i).match(/[\s\S]?$/u)?.[0] ?? '';
    const after = s.slice(i + run.length, i + run.length + 2).match(/^[\s\S]?/u)?.[0] ?? '';
    const left = !isSpace(after) && (!isPunct(after) || isSpace(before) || isPunct(before));
    const right = !isSpace(before) && (!isPunct(before) || isSpace(after) || isPunct(after));
    const d: Delimiter = {
      ch, tags: mark.tags, n: run.length, len: run.length, shut: '', open: '', prev: last, next: null,
      canOpen: left && (mark.inWord || !right || isPunct(before)),
      canClose: right && (mark.inWord || !left || isPunct(after)),
    };
    if (last) last.next = d; else first = d;
    last = d;
    parts.push(s.slice(at, i), d);
    at = i + run.length;
  }
  parts.push(s.slice(at));
  const unlink = (d: Delimiter) => {
    if (d.prev) d.prev.next = d.next;
    if (d.next) d.next.prev = d.prev;
  };
  const floor: Record<string, Delimiter | null> = {};
  for (let c: Delimiter | null = first; c;) {
    const next = c.next;
    if (!c.canClose) { c = next; continue }
    const key = c.ch + c.canOpen + c.len % 3;
    let o = c.prev;
    while (o && o !== floor[key] && !pairs(o, c)) o = o.prev;
    if (!o || o === floor[key]) {
      floor[key] = c.prev;
      if (!c.canOpen) unlink(c);
      c = next;
      continue;
    }
    const use = o.n > 1 && c.n > 1 ? 2 : 1, tag = use === 2 ? c.tags[1] : c.tags[0];
    o.n -= use;
    c.n -= use;
    o.open = `<${tag}>` + o.open;
    c.shut += `</${tag}>`;
    o.next = c;
    c.prev = o;
    if (!o.n) unlink(o);
    if (!c.n) { unlink(c); c = next }
  }
  return parts.map(p => (typeof p === 'string' ? p : p.shut + p.ch.repeat(p.n) + p.open)).join('');
}

const byLine = (s: string, marks: Marks) => s.split('\n').map(line => emphasize(line, marks)).join('\n');

// Slack-style mrkdwn (*bold*, `code`, <url|label>, :emoji:) into safe HTML.
export function renderRichText(text: unknown) {
  const { keep, restore } = stasher();
  let s = escapeHtml(text);
  s = s.replace(/`([^`\n]+)`/g, (_m, c: string) => keep('<code>' + c + '</code>'));
  s = s.replace(/&lt;(https?:\/\/[^|&\s]+)\|([^&]+?)&gt;/g, (_m, url: string, label: string) => keep(`<a href="${url}" target="_blank" rel="noopener">${byLine(label, RICH)}</a>`));
  s = s.replace(/&lt;(https?:\/\/[^&\s]+)&gt;/g, (_m, url: string) => keep(`<a href="${url}" target="_blank" rel="noopener">${url}</a>`));
  s = restore(byLine(s.replace(/&lt;br\s*\/?&gt;/gi, '<br>'), RICH));
  const emoji: Record<string, string> = {
    ':white_check_mark:': '✅', ':rotating_light:': '\u{1F6A8}', ':grey_question:': '❔',
    ':warning:': '⚠️', ':x:': '❌', ':heavy_check_mark:': '✔️',
  };
  return s.replace(/:[a-z0-9_+-]+:/gi, m => emoji[m] || m);
}

function mdInlineDoc(s: string) {
  const { keep, restore } = stasher();
  const link = (url: string, label: string) => keep(`<a href="${url}" target="_blank" rel="noopener">${label}</a>`);
  s = s.replace(/`([^`]+)`/g, (_m, c: string) => keep('<code>' + c + '</code>'));
  s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, (_m, label: string, url: string) => link(url, emphasize(label, MARKDOWN, true)));
  s = s.replace(/(^|[\s(])(https?:\/\/[^\s<>()]+?)(?=[)\].,;:!?]*(\s|$))/g, (_m, pre: string, url: string) => pre + link(url, url));
  return restore(emphasize(s, MARKDOWN, true)).replace(/\n/g, '<br>');
}

const FENCE = /^(\s*)`{3,}[^`]*$/;
const HEADING = /^\s*(#{1,6})\s+(.*?)\s*#*$/;
const RULE = /^\s*([-*_])(\s*\1){2,}\s*$/;
const QUOTE = /^\s*&gt;\s?/;
const ITEM = /^\s*(?:[-*+]|(\d{1,9})[.)])\s+(.*)$/;
const TABLE_RULE = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$/;

const lineAt = (lines: string[], i: number) => lines[i] ?? '';
const isTable = (lines: string[], i: number) => lineAt(lines, i).includes('|') && i + 1 < lines.length && TABLE_RULE.test(lineAt(lines, i + 1));
const splitRow = (s: string) => s.replace(/^\s*\|/, '').replace(/\|\s*$/, '').replace(/\\\|/g, '\u0001').split('|').map(c => c.trim().replace(/\u0001/g, '|'));
const indentOf = (line: string) => (line.match(/^\s*/)?.[0] ?? '').replace(/\t/g, '    ').length;
const itemOf = (line: string) => (RULE.test(line) ? null : line.match(ITEM));

function nonBlank(lines: string[], i: number) {
  while (i < lines.length && !lineAt(lines, i).trim()) i++;
  return i;
}

function textEnd(lines: string[], i: number) {
  while (i < lines.length && lineAt(lines, i).trim() && !isTable(lines, i) && ![FENCE, HEADING, QUOTE, ITEM].some(re => re.test(lineAt(lines, i)))) i++;
  return i;
}

function tableHtml(head: string[], rows: string[][]) {
  const cells = (r: string[]) => head.map((_c, k) => (k === head.length - 1 && r.length > head.length ? r.slice(k).join(' | ') : r[k] || ''));
  return '<table class="md-table"><thead><tr>' + head.map(c => '<th>' + mdInlineDoc(c) + '</th>').join('') + '</tr></thead><tbody>'
    + rows.map(r => '<tr>' + cells(r).map(c => '<td>' + mdInlineDoc(c) + '</td>').join('') + '</tr>').join('') + '</tbody></table>';
}

function listBlock(lines: string[], i: number): [html: string, end: number] {
  const number = itemOf(lineAt(lines, i))?.[1];
  // A line indented this far belongs to the item above it, so a wrapped line, a nested list or a code block does not end the list.
  const nested = indentOf(lineAt(lines, i)) + 2;
  let html = '';
  while (i < lines.length && indentOf(lineAt(lines, i)) < nested) {
    const item = itemOf(lineAt(lines, i));
    if (!item || !item[1] !== !number) break;
    const head = item[2] ?? '';
    const body = [head];
    let fenced = FENCE.test(head);
    for (let from = i + 1; ; from = i + 1) {
      i = fenced ? from : nonBlank(lines, from);
      if (i >= lines.length || !(fenced || indentOf(lineAt(lines, i)) >= nested)) break;
      body.push(...lines.slice(from, i + 1));
      if (FENCE.test(lineAt(lines, i))) fenced = !fenced;
    }
    const text = FENCE.test(head) ? 0 : textEnd(body, 1);
    html += '<li>' + mdInlineDoc(body.slice(0, text).map(l => l.trim()).join('\n')) + blocksHtml(body.slice(text)) + '</li>';
  }
  const open = number ? `<ol class="md-list"${+number === 1 ? '' : ` start="${+number}"`}>` : '<ul class="md-list">';
  return [open + html + (number ? '</ol>' : '</ul>'), i];
}

function blocksHtml(lines: string[]): string {
  let html = '', i = 0;
  while ((i = nonBlank(lines, i)) < lines.length) {
    const line = lineAt(lines, i);
    const fence = line.match(FENCE), heading = line.match(HEADING);
    if (fence) {
      const indent = new RegExp(`^\\s{0,${(fence[1] ?? '').length}}`);
      const from = ++i;
      while (i < lines.length && !FENCE.test(lineAt(lines, i))) i++;
      html += '<pre class="md-pre"><code>' + lines.slice(from, i++).map(l => l.replace(indent, '')).join('\n') + '</code></pre>';
    } else if (heading) {
      const level = (heading[1] ?? '').length;
      html += `<h${level} class="md-h">${mdInlineDoc(heading[2] ?? '')}</h${level}>`;
      i++;
    } else if (RULE.test(line)) {
      html += '<hr>';
      i++;
    } else if (isTable(lines, i)) {
      const from = i + 2;
      i = from;
      while (i < lines.length && lineAt(lines, i).includes('|')) i++;
      html += tableHtml(splitRow(line), lines.slice(from, i).map(splitRow));
    } else if (QUOTE.test(line)) {
      const from = i;
      while (i < lines.length && QUOTE.test(lineAt(lines, i))) i++;
      html += '<blockquote class="md-quote">' + mdInlineDoc(lines.slice(from, i).map(l => l.replace(QUOTE, '')).join('\n')) + '</blockquote>';
    } else if (itemOf(line)) {
      const [list, end] = listBlock(lines, i);
      html += list;
      i = end;
    } else {
      const from = i;
      i = textEnd(lines, i + 1);
      html += '<p>' + mdInlineDoc(lines.slice(from, i).join('\n')) + '</p>';
    }
  }
  return html;
}

// A safe subset of GitHub-flavoured Markdown: the input is escaped first, so only these transforms add tags.
export function renderMarkdownDoc(md: unknown) {
  const src = escapeHtml(String(md || ''))
    .replace(/&lt;(https?:\/\/[^|\s&<>]+)\|([^&<>]+)&gt;/g, '[$2]($1)')
    .replace(/&lt;(https?:\/\/[^|\s&<>]+)&gt;/g, '[$1]($1)');
  return blocksHtml(src.split('\n'));
}

export function renderCellValue(v: unknown) {
  if (v === null || v === undefined) return '';
  if (typeof v === 'string') return linkifyEscaped(escapeHtml(v.length > 400 ? v.slice(0, 400) + '…' : v));
  if (typeof v !== 'object') return escapeHtml(String(v));
  if (Array.isArray(v)) {
    const list: unknown[] = v;
    if (!list.length) return '<span class="dim">[]</span>';
    if (list.every(x => x === null || typeof x !== 'object')) {
      const joined = list.map(x => String(x ?? '')).join(', ');
      return escapeHtml(joined.length > 240 ? joined.slice(0, 240) + '…' : joined);
    }
    return `<details class="cell"><summary>[${list.length} items]</summary><pre>${escapeHtml(JSON.stringify(list, null, 2))}</pre></details>`;
  }
  const keys = Object.keys(v);
  if (!keys.length) return '<span class="dim">{}</span>';
  return `<details class="cell"><summary>{${keys.length} keys}</summary><pre>${escapeHtml(JSON.stringify(v, null, 2))}</pre></details>`;
}

export function renderSlackMarkdown(text: unknown) {
  if (text == null) return '';
  const { keep, restore } = stasher();
  const escAttr = (s: string) => String(s).replace(/&/g, '&amp;').replace(/"/g, '&quot;');
  let s = String(text);
  s = s.replace(/<(https?:\/\/[^|>\s]+)\|([^>]+)>/g, (_, url: string, label: string) =>
    keep(`<a href="${escAttr(url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(label)}</a>`));
  s = s.replace(/<(https?:\/\/[^|>\s]+)>/g, (_, url: string) =>
    keep(`<a href="${escAttr(url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(url)}</a>`));
  s = s.replace(/`([^`]+)`/g, (_, code: string) => keep(`<code>${escapeHtml(code)}</code>`));
  return restore(byLine(escapeHtml(s), MRKDWN));
}
