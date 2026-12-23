import {
  byId, escapeHtml, emptyHtml, fmtInt, fmtHours, fmtDateTime, hasTime, pct, sharePct, plural, statusPillHtml, timeAgo, tok,
} from '../dom.js';
import { windowLabel } from '../state.js';
import { barsHtml, trendHtml, oneBar, periodOf, legendHtml } from '../lib/chart.js';
import { statTable, num, renderHistogram, sourceSplitHtml } from '../lib/usage.js';
import { OPENED, MERGED, CLOSED, originHtml, pullTitleHtml, pullStatus } from '../lib/pulls.js';
import { personHtml } from '../lib/people.js';

const DASH = '<span class="muted">—</span>';
const linesText = f => `+${tok(f.additions)} −${tok(f.deletions)}`;

// better is 1 when more of a figure is good and -1 when less is; known is whether there is anything to figure it from.
const TILES = [
  { ...MERGED, text: fmtInt, better: 1 },
  { ...CLOSED, label: 'Closed unmerged', text: fmtInt, better: -1 },
  { label: 'Merge rate', of: f => f.merge_rate * 100, text: pct, change: v => pct(v).replace('%', ' pts'), known: f => f.merged + f.closed > 0, better: 1 },
  { label: 'Median merge time', of: f => f.median_merge_hours, text: fmtHours, known: f => f.merged > 0, better: -1 },
  { label: 'Open now', of: f => f.open, text: fmtInt, level: true },
  { label: 'Lines merged', of: f => f.additions + f.deletions, text: tok },
];

const isKnown = (tile, f) => !tile.known || tile.known(f);
const textOf = (tile, f) => (isKnown(tile, f) ? tile.text(tile.of(f)) : '—');

function deltaHtml(tile, d) {
  const { totals: now, previous: was } = d;
  if (!was || !isKnown(tile, now) || !isKnown(tile, was)) return '';
  const before = textOf(tile, was);
  const title = escapeHtml(tile.level ? `${before} ${d.days} days ago` : `${before} in the ${d.days} days before`);
  if (before === textOf(tile, now)) return `<span class="delta" title="${title}">±0</span>`;
  const by = tile.of(now) - tile.of(was);
  const tone = tile.better ? (by * tile.better > 0 ? ' good' : ' bad') : '';
  return `<span class="delta${tone}" title="${title}">${by > 0 ? '▲' : '▼'} ${escapeHtml((tile.change || tile.text)(Math.abs(by)))}</span>`;
}

function tileHtml(tile, d) {
  const trend = barsHtml(d.trend, oneBar(p => (isKnown(tile, p) ? tile.of(p) : 0), tile.cls), p => textOf(tile, p), 'mini');
  return `<div class="stat"><div class="k">${tile.label}</div><div class="v">${textOf(tile, d.totals)}${deltaHtml(tile, d)}</div>${trend}</div>`;
}

function syncText(s) {
  if (!hasTime(s.synced_at)) return s.error ? `⚠ GitHub could not be read: ${s.error}` : 'Waiting for the first sync with GitHub';
  if (s.error) return `⚠ The last sync failed: ${s.error} · figures from ${timeAgo(s.synced_at)}`;
  return `Synced with GitHub ${timeAgo(s.synced_at)} · every ${s.every_minutes % 60 ? plural(s.every_minutes, 'minute') : plural(s.every_minutes / 60, 'hour')}`;
}

function figuresTable(el, what, rows, nameOf, lines) {
  statTable(el, 'No pull request in this window',
    [{ label: what }, ...['Opened', 'Merged', 'Closed', 'Merge rate', 'Median', 'Open', ...(lines ? ['Lines merged'] : [])].map(label => ({ label, n: true }))],
    rows,
    r => [nameOf(r), num(fmtInt(r.opened)), num(fmtInt(r.merged)), num(fmtInt(r.closed)), num(sharePct(r.merge_rate, r.merged + r.closed)),
      num(fmtHours(r.median_merge_hours)), num(fmtInt(r.open)), ...(lines ? [num(linesText(r))] : [])]);
}

const whenHtml = iso => (hasTime(iso) ? `<span class="muted" title="${escapeHtml(fmtDateTime(iso))}">${timeAgo(iso)}</span>` : DASH);
const tookText = p => (p.closed_at ? fmtHours((Date.parse(p.closed_at) - Date.parse(p.created_at)) / 3600000) : '—');

export const GIT_HTML = `<section class="ledger">
    <div class="meter">
      <div class="eyebrow">Pull requests opened</div>
      <div class="total" id="g-opened">—</div>
      <div class="sub" id="g-sub">Loading…</div>
      <div class="sub" id="g-moved"></div>
      <div class="est" id="g-sync"></div>
    </div>
    <div class="spark">
      <div class="lbl"><span id="g-lbl">Daily pull requests</span>${legendHtml([OPENED, MERGED, CLOSED])}</div>
      <div class="trend" id="g-trend"></div>
    </div>
  </section>
  <div id="g-rest">
    <section class="stats" id="g-tiles">${TILES.map(t => `<div class="stat"><div class="k">${t.label}</div><div class="v">—</div></div>`).join('')}</section>
    <div class="grid2">
      <div class="panel"><h2>How long a merge takes <small id="g-hist-meta"></small></h2><div id="g-hist"></div></div>
      <div class="panel"><h2>Where they come from</h2><div id="g-source"></div></div>
    </div>
    <div class="grid2">
      <div class="panel"><h2>By person <small id="g-user-meta"></small></h2><div class="list-scroll" id="g-user"></div></div>
      <div class="panel"><h2>By workflow, dashboard or project</h2><div class="list-scroll" id="g-auto"></div></div>
    </div>
    <div class="panel"><h2>By repository <small id="g-repo-meta"></small></h2><div class="list-scroll" id="g-repo"></div></div>
    <div class="panel"><h2>Pull requests <small id="g-list-meta"></small></h2><div class="list-scroll" id="g-list"></div></div>
    <div class="footer">Opened, merged and closed each count on the UTC day they happened · closed means without a merge</div>
  </div>`;

function paintHero(d, synced) {
  const t = d.totals;
  const moved = deltaHtml({ ...OPENED, text: fmtInt }, d);
  byId('g-opened').textContent = synced ? fmtInt(t.opened) : '—';
  byId('g-sub').textContent = synced
    ? `${fmtInt(t.merged)} merged · ${fmtInt(t.closed)} closed without a merge · ${windowLabel()}`
    : 'The figures appear once every pull request has been read.';
  byId('g-moved').innerHTML = moved && `${moved} vs the ${d.days} days before`;
  byId('g-sync').textContent = syncText(d.sync);
  byId('g-lbl').textContent = `${periodOf(d.trend)} pull requests`;
  byId('g-trend').innerHTML = trendHtml(d.trend, [[OPENED], [MERGED, CLOSED]],
    p => `${fmtInt(p.opened)} opened · ${fmtInt(p.merged)} merged · ${fmtInt(p.closed)} closed`);
}

export function paintGit(d) {
  const synced = hasTime(d.sync.synced_at);
  paintHero(d, synced);
  byId('g-rest').hidden = !synced;
  if (!synced) return;

  byId('g-tiles').innerHTML = TILES.map(tile => tileHtml(tile, d)).join('');
  renderHistogram(byId('g-hist'), d.merge_time, h => (h < 24 ? h + 'h' : h / 24 + 'd'), 'pull request');
  byId('g-hist-meta').textContent = d.merge_time.count ? `${plural(d.merge_time.count, 'merge')} · ${windowLabel()}` : '';
  byId('g-source').innerHTML = sourceSplitHtml(d.by_source, OPENED.of) || emptyHtml('No pull request opened in this window');

  const people = d.by_user || [];
  const automations = d.by_automation || [];
  const named = [...people, ...automations].reduce((n, r) => n + r.opened, 0);
  const unnamed = d.totals.opened - named;
  byId('g-user-meta').textContent = people.length ? plural(people.length, 'person', 'people') : '';
  figuresTable(byId('g-user'), 'Person', people, r => personHtml(r.origin.id, r.origin.name));
  if (unnamed > 0) byId('g-user').insertAdjacentHTML('beforeend', `<p class="kpi-note">${plural(unnamed, 'more was', 'more were')} opened without saying for whom.</p>`);
  figuresTable(byId('g-auto'), 'Name', automations, originHtml);
  byId('g-repo-meta').textContent = (d.by_repo || []).length ? plural(d.by_repo.length, 'repository', 'repositories') : '';
  figuresTable(byId('g-repo'), 'Repository', d.by_repo, r => escapeHtml(r.key), true);

  statTable(byId('g-list'), 'No pull request in this window',
    [{ label: 'Pull request' }, { label: 'Opened for' }, { label: 'State' }, { label: 'Lines', n: true }, { label: 'Opened' }, { label: 'Ended' }, { label: 'Took', n: true }],
    d.pulls,
    p => [pullTitleHtml(p), originHtml(p), statusPillHtml(pullStatus(p)), num(linesText(p)), whenHtml(p.created_at), whenHtml(p.closed_at), num(tookText(p))]);
  byId('g-list-meta').textContent = d.active ? `${d.pulls.length < d.active ? `newest ${fmtInt(d.pulls.length)} of ` : ''}${fmtInt(d.active)} · ${windowLabel()}` : '';
}
