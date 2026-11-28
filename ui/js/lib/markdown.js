import { escapeHtml } from '../dom.js';

function linkifyEscaped(s) {
  return s.replace(/(https?:\/\/[^\s<>"')]+?)(?=[)\].,;:!?]*(\s|$))/g, '<a href="$1" target="_blank" rel="noopener">$1</a>');
}

function stasher() {
  const items = [];
  // An item holds placeholders of earlier items only; the bound keeps a NUL in the input from recursing forever.
  const restore = (s, below = items.length) => s.replace(/\u0000(\d+)\u0000/g, (m, i) => (+i < below ? restore(items[+i], +i) : m));
  return { keep: html => '\u0000' + (items.push(html) - 1) + '\u0000', restore };
}

const isSpace = c => !c || /\s/u.test(c);
// \u0000 brackets a stashed code span or link, where CommonMark sees a backtick or bracket.
const isPunct = c => /[\p{P}\p{S}\u0000]/u.test(c);
// CommonMark's rule of three.
const pairs = (o, c) => o.ch === c.ch && o.canOpen && !((o.canClose || c.canOpen) && c.len % 3 && (o.len + c.len) % 3 === 0);

// tags[0] is for a single delimiter, tags[1] for a double. Only inWord marks open or close inside a word; Slack's never do.
const MARKDOWN = { '*': { tags: ['em', 'strong'], inWord: true }, _: { tags: ['em', 'strong'] }, '~': { tags: ['del', 'del'], inWord: true, run: 2 } };
const MRKDWN = { '*': { tags: ['strong', 'strong'] }, _: { tags: ['em', 'em'] }, '~': { tags: ['del', 'del'] } };
const RICH = { '*': MRKDWN['*'] };

// Emphasis by CommonMark's delimiter runs (spec 6.2) over escaped text; with escapes, a backslash makes a delimiter literal.
function emphasize(s, marks, escapes) {
  const parts = [];
  let at = 0, first = null, last = null;
  for (const m of s.matchAll(escapes ? /\\[\s\S]|([*_~])\1*/g : /([*_~])\1*/g)) {
    const run = m[0], i = m.index, mark = marks[m[1]];
    if (!m[1]) {
      if (marks[run[1]]) { parts.push(s.slice(at, i), run[1]); at = i + 2; }
      continue;
    }
    if (!mark || (mark.run && run.length !== mark.run)) continue;
    const before = s.slice(Math.max(0, i - 2), i).match(/[\s\S]?$/u)[0];
    const after = s.slice(i + run.length, i + run.length + 2).match(/^[\s\S]?/u)[0];
    const left = !isSpace(after) && (!isPunct(after) || isSpace(before) || isPunct(before));
    const right = !isSpace(before) && (!isPunct(before) || isSpace(after) || isPunct(after));
    const d = {
      ch: m[1], n: run.length, len: run.length, shut: '', open: '', prev: last, next: null,
      canOpen: left && (mark.inWord || !right || isPunct(before)),
      canClose: right && (mark.inWord || !left || isPunct(after)),
    };
    if (last) last.next = d; else first = d;
    last = d;
    parts.push(s.slice(at, i), d);
    at = i + run.length;
  }
  parts.push(s.slice(at));
  const unlink = d => {
    if (d.prev) d.prev.next = d.next;
    if (d.next) d.next.prev = d.prev;
  };
  const floor = {};
  for (let c = first; c;) {
    const next = c.next;
    if (!c.canClose) { c = next; continue; }
    const key = c.ch + c.canOpen + c.len % 3;
    let o = c.prev;
    while (o && o !== floor[key] && !pairs(o, c)) o = o.prev;
    if (!o || o === floor[key]) {
      floor[key] = c.prev;
      if (!c.canOpen) unlink(c);
      c = next;
      continue;
    }
    const use = o.n > 1 && c.n > 1 ? 2 : 1, tag = marks[c.ch].tags[use - 1];
    o.n -= use;
    c.n -= use;
    o.open = `<${tag}>` + o.open;
    c.shut += `</${tag}>`;
    o.next = c;
    c.prev = o;
    if (!o.n) unlink(o);
    if (!c.n) { unlink(c); c = next; }
  }
  return parts.map(p => (typeof p === 'string' ? p : p.shut + p.ch.repeat(p.n) + p.open)).join('');
}

const byLine = (s, marks) => s.split('\n').map(line => emphasize(line, marks)).join('\n');

// Slack-style mrkdwn (*bold*, `code`, <url|label>, :emoji:) into safe HTML.
export function renderRichText(text) {
  const { keep, restore } = stasher();
  let s = escapeHtml(text);
  s = s.replace(/`([^`\n]+)`/g, (m, c) => keep('<code>' + c + '</code>'));
  s = s.replace(/&lt;(https?:\/\/[^|&\s]+)\|([^&]+?)&gt;/g, (m, url, label) => keep(`<a href="${url}" target="_blank" rel="noopener">${byLine(label, RICH)}</a>`));
  s = s.replace(/&lt;(https?:\/\/[^&\s]+)&gt;/g, (m, url) => keep(`<a href="${url}" target="_blank" rel="noopener">${url}</a>`));
  s = restore(byLine(s.replace(/&lt;br\s*\/?&gt;/gi, '<br>'), RICH));
  const emoji = {
    ':white_check_mark:': '✅', ':rotating_light:': '\u{1F6A8}', ':grey_question:': '❔',
    ':warning:': '⚠️', ':x:': '❌', ':heavy_check_mark:': '✔️',
  };
  return s.replace(/:[a-z0-9_+-]+:/gi, m => emoji[m] || m);
}

function mdInlineDoc(s) {
  const { keep, restore } = stasher();
  const link = (url, label) => keep(`<a href="${url}" target="_blank" rel="noopener">${label}</a>`);
  s = s.replace(/`([^`]+)`/g, (m, c) => keep('<code>' + c + '</code>'));
  s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, (m, label, url) => link(url, emphasize(label, MARKDOWN, true)));
  s = s.replace(/(^|[\s(])(https?:\/\/[^\s<>()]+?)(?=[)\].,;:!?]*(\s|$))/g, (m, pre, url) => pre + link(url, url));
  return restore(emphasize(s, MARKDOWN, true)).replace(/\n/g, '<br>');
}

// A safe subset of GitHub-flavoured Markdown: the input is escaped first, so only these transforms add tags.
export function renderMarkdownDoc(md) {
  let src = escapeHtml(String(md || ''));
  src = src.replace(/&lt;(https?:\/\/[^|\s&<>]+)\|([^&<>]+)&gt;/g, '[$2]($1)');
  src = src.replace(/&lt;(https?:\/\/[^|\s&<>]+)&gt;/g, '[$1]($1)');
  const lines = src.split('\n');
  const isTableSep = s => /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$/.test(s);
  const splitRow = s => s.replace(/^\s*\|/, '').replace(/\|\s*$/, '').replace(/\\\|/g, '\u0001').split('|').map(c => c.trim().replace(/\u0001/g, '|'));
  let html = '', i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (/^\s*```/.test(line)) {
      i++;
      const buf = [];
      while (i < lines.length && !/^\s*```/.test(lines[i])) { buf.push(lines[i]); i++; }
      i++;
      html += '<pre class="md-pre"><code>' + buf.join('\n') + '</code></pre>';
      continue;
    }
    const h = line.match(/^\s*(#{1,6})\s+(.*?)\s*#*$/);
    if (h) { const lvl = h[1].length; html += `<h${lvl} class="md-h">${mdInlineDoc(h[2])}</h${lvl}>`; i++; continue; }
    if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) { html += '<hr>'; i++; continue; }
    if (line.indexOf('|') !== -1 && i + 1 < lines.length && isTableSep(lines[i + 1])) {
      const head = splitRow(line);
      i += 2;
      const rows = [];
      while (i < lines.length && lines[i].indexOf('|') !== -1 && lines[i].trim() !== '') { rows.push(splitRow(lines[i])); i++; }
      let t = '<table class="md-table"><thead><tr>' + head.map(c => '<th>' + mdInlineDoc(c) + '</th>').join('') + '</tr></thead><tbody>';
      rows.forEach(r => {
        t += '<tr>';
        for (let k = 0; k < head.length; k++) {
          const val = (k === head.length - 1 && r.length > head.length) ? r.slice(k).join(' | ') : (r[k] || '');
          t += '<td>' + mdInlineDoc(val) + '</td>';
        }
        t += '</tr>';
      });
      html += t + '</tbody></table>';
      continue;
    }
    if (/^\s*&gt;\s?/.test(line)) {
      const buf = [];
      while (i < lines.length && /^\s*&gt;\s?/.test(lines[i])) { buf.push(lines[i].replace(/^\s*&gt;\s?/, '')); i++; }
      html += '<blockquote class="md-quote">' + mdInlineDoc(buf.join('\n')) + '</blockquote>';
      continue;
    }
    if (/^\s*(\d+)[.)]\s+/.test(line)) {
      let t = '<ol class="md-list">';
      while (i < lines.length && /^\s*(\d+)[.)]\s+/.test(lines[i])) { t += '<li>' + mdInlineDoc(lines[i].replace(/^\s*(\d+)[.)]\s+/, '')) + '</li>'; i++; }
      html += t + '</ol>';
      continue;
    }
    if (/^\s*[-*+]\s+/.test(line)) {
      let t = '<ul class="md-list">';
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) { t += '<li>' + mdInlineDoc(lines[i].replace(/^\s*[-*+]\s+/, '')) + '</li>'; i++; }
      html += t + '</ul>';
      continue;
    }
    if (line.trim() === '') { i++; continue; }
    const buf = [];
    while (i < lines.length && lines[i].trim() !== '' &&
           !/^\s*(#{1,6}\s|```|&gt;\s?|[-*+]\s|\d+[.)]\s)/.test(lines[i]) &&
           !(lines[i].indexOf('|') !== -1 && i + 1 < lines.length && isTableSep(lines[i + 1]))) {
      buf.push(lines[i]); i++;
    }
    html += '<p>' + mdInlineDoc(buf.join('\n')) + '</p>';
  }
  return html;
}

export function renderCellValue(v) {
  if (v === null || v === undefined) return '';
  if (typeof v === 'string') return linkifyEscaped(escapeHtml(v.length > 400 ? v.slice(0, 400) + '…' : v));
  if (typeof v !== 'object') return escapeHtml(String(v));
  if (Array.isArray(v)) {
    if (!v.length) return '<span class="muted">[]</span>';
    if (v.every(x => x === null || typeof x !== 'object')) {
      const joined = v.map(x => String(x ?? '')).join(', ');
      return escapeHtml(joined.length > 240 ? joined.slice(0, 240) + '…' : joined);
    }
    return `<details class="cell"><summary>[${v.length} items]</summary><pre>${escapeHtml(JSON.stringify(v, null, 2))}</pre></details>`;
  }
  const keys = Object.keys(v);
  if (!keys.length) return '<span class="muted">{}</span>';
  return `<details class="cell"><summary>{${keys.length} keys}</summary><pre>${escapeHtml(JSON.stringify(v, null, 2))}</pre></details>`;
}

export function renderSlackMarkdown(text) {
  if (text == null) return '';
  const { keep, restore } = stasher();
  const escAttr = (s) => String(s).replace(/&/g, '&amp;').replace(/"/g, '&quot;');
  let s = String(text);
  s = s.replace(/<(https?:\/\/[^|>\s]+)\|([^>]+)>/g, (_, url, label) =>
    keep(`<a href="${escAttr(url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(label)}</a>`));
  s = s.replace(/<(https?:\/\/[^|>\s]+)>/g, (_, url) =>
    keep(`<a href="${escAttr(url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(url)}</a>`));
  s = s.replace(/`([^`]+)`/g, (_, code) => keep(`<code>${escapeHtml(code)}</code>`));
  return restore(byLine(escapeHtml(s), MRKDWN));
}
