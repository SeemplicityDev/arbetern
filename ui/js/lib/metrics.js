import { escapeHtml } from '../dom.js';
import { lineChartSvg } from './chart.js';

function colorForScope(scope, i) {
  const palette = ['#7297bd', '#83b08a', '#c0a368', '#c08a66', '#8f87b8', '#76a8b8', '#b08299', '#94a36a', '#c47f7f', '#7e95b5', '#b59a66', '#6fa39b'];
  if (!scope) return palette[i % palette.length];
  let h = 0;
  for (let k = 0; k < scope.length; k++) h = (h * 31 + scope.charCodeAt(k)) | 0;
  return palette[Math.abs(h) % palette.length];
}

function fmtMetricNum(v) {
  if (v === null || v === undefined || Number.isNaN(v)) return '—';
  const a = Math.abs(v);
  if (a === 0) return '0';
  if (a >= 1e12) return (v / 1e12).toFixed(2) + 'T';
  if (a >= 1e9) return (v / 1e9).toFixed(2) + 'G';
  if (a >= 1e6) return (v / 1e6).toFixed(2) + 'M';
  if (a >= 1e3) return (v / 1e3).toFixed(2) + 'K';
  if (a >= 10) return v.toFixed(2);
  if (a >= 1) return v.toFixed(3);
  return v.toFixed(4);
}

function inferMetricUnit(site) {
  const q = String(site.query || '').toLowerCase();
  let maxAbs = 0;
  for (const s of (site.series || [])) {
    for (const k of ['avg', 'min', 'max', 'last']) {
      const v = s[k];
      if (typeof v === 'number' && Number.isFinite(v) && Math.abs(v) > maxAbs) maxAbs = Math.abs(v);
    }
  }
  const isCPU = /kubernetes\.cpu\./.test(q);
  const isMem = /kubernetes\.memory\./.test(q);
  const coresNative = isCPU && /\.(requests|limits|capacity|allocatable)\b/.test(q);
  const endsMul100 = /\*\s*100\s*$/.test(q.trim());
  let kind = 'raw', warning = '';
  if (isCPU && endsMul100 && maxAbs <= 1000) kind = 'percent';
  else if (isCPU && endsMul100) {
    kind = 'cores';
    warning = "The query ends with '* 100' (a percentage of CPU requests) but the values are nanocore-sized, which usually means kubernetes.cpu.requests is missing for these workloads. Showing CPU usage in cores instead.";
  } else if (coresNative) kind = 'cores_native';
  else if (isCPU) kind = 'cores';
  else if (isMem) kind = 'bytes';
  else if (endsMul100 && maxAbs <= 1000) kind = 'percent';
  return { kind, warning, maxAbs };
}

function unitDisplayLabel(u) {
  switch (u.kind) {
    case 'percent': return '%';
    case 'cores': case 'cores_native': return 'CPU cores';
    case 'bytes': return 'bytes (auto-scaled)';
    default: return 'native units';
  }
}

function formatByUnit(v, u) {
  if (v === null || v === undefined || !Number.isFinite(v)) return '—';
  if (u.kind === 'percent') return (Math.abs(v) >= 10 ? v.toFixed(1) : v.toFixed(2)) + '%';
  if (u.kind === 'cores' || u.kind === 'cores_native') {
    const cores = u.kind === 'cores' ? v / 1e9 : v;
    const a = Math.abs(cores);
    if (a === 0) return '0';
    if (a >= 1) return cores.toFixed(2) + ' cores';
    return (cores * 1000).toFixed(a >= 0.001 ? 0 : 3) + 'm';
  }
  if (u.kind === 'bytes') {
    const a = Math.abs(v);
    if (a >= 1024 ** 4) return (v / 1024 ** 4).toFixed(2) + ' TiB';
    if (a >= 1024 ** 3) return (v / 1024 ** 3).toFixed(2) + ' GiB';
    if (a >= 1024 ** 2) return (v / 1024 ** 2).toFixed(2) + ' MiB';
    if (a >= 1024) return (v / 1024).toFixed(2) + ' KiB';
    return v.toFixed(0) + ' B';
  }
  return fmtMetricNum(v);
}

function chartScale(u) {
  if (u.kind === 'cores') return { div: 1e9, label: 'cores' };
  if (u.kind === 'cores_native') return { div: 1, label: 'cores' };
  if (u.kind === 'bytes') {
    const a = u.maxAbs || 0;
    if (a >= 1024 ** 3) return { div: 1024 ** 3, label: 'GiB' };
    if (a >= 1024 ** 2) return { div: 1024 ** 2, label: 'MiB' };
    if (a >= 1024) return { div: 1024, label: 'KiB' };
    return { div: 1, label: 'bytes' };
  }
  if (u.kind === 'percent') return { div: 1, label: '%' };
  return { div: 1, label: '' };
}

function describeWindow(fromMs, toMs) {
  if (!fromMs || !toMs) return '';
  const mins = Math.max(0, toMs - fromMs) / 60000;
  if (mins < 90) return Math.round(mins) + ' min';
  const hrs = mins / 60;
  if (hrs < 48) return (hrs % 1 === 0 ? hrs.toFixed(0) : hrs.toFixed(1)) + ' h';
  return (hrs / 24).toFixed(1) + ' d';
}

function metricsSummaryIntro(site, u) {
  const series = site.series || [];
  if (!series.length) return '';
  const sorted = series.filter(s => typeof s.avg === 'number' && Number.isFinite(s.avg)).sort((a, b) => b.avg - a.avg);
  const top = sorted[0], bot = sorted[sorted.length - 1];
  const win = describeWindow(site.from_date, site.to_date);
  const bits = [`<strong>${series.length}</strong> series${win ? ` over the last <strong>${win}</strong>` : ''}`];
  if (top) bits.push(`highest avg: <strong>${escapeHtml(top.scope || '*')}</strong> (${formatByUnit(top.avg, u)})`);
  if (bot && bot !== top) bits.push(`lowest avg: <strong>${escapeHtml(bot.scope || '*')}</strong> (${formatByUnit(bot.avg, u)})`);
  if (site.truncated) bits.push('+' + (Number(site.truncated) || 0) + ' more hidden');
  return (u.warning ? `<div class="metrics-warning">${escapeHtml(u.warning)}</div>` : '')
    + `<div class="metrics-intro">Showing ${bits.join(' · ')}. Values formatted as ${escapeHtml(unitDisplayLabel(u))}.</div>`;
}

function datadogExploreURL(site, fromMs, toMs) {
  const host = site && site.indexOf('.') !== -1 ? site : 'datadoghq.com';
  const params = new URLSearchParams({ paused: 'true' });
  if (fromMs) params.set('start', String(fromMs));
  if (toMs) params.set('end', String(toMs));
  return 'https://app.' + host + '/metric/explorer?' + params.toString();
}

/** Copies the query a button carries in data-query. */
export function copyMetricsQuery(btn) {
  const q = btn && btn.dataset.query;
  if (!q || !navigator.clipboard) return;
  const done = () => { const prev = btn.textContent; btn.textContent = 'Copied'; setTimeout(() => { btn.textContent = prev; }, 1200); };
  navigator.clipboard.writeText(q).then(done, done);
}

/** A Datadog metrics payload as one chart and one summary table per site. */
export function renderMetricsPayload(payload) {
  const sites = payload.sites || [];
  if (!sites.length) return '<div class="empty">No metric series returned.</div>';
  return sites.map(site => {
    const series = site.series || [];
    const unit = inferMetricUnit(site);
    const unitLabel = site.unit ? escapeHtml(site.unit) : escapeHtml(unitDisplayLabel(unit));
    const qAttr = escapeHtml(site.query || '');
    const header = `<h4>[${escapeHtml(site.label || site.site || '')}] (${unitLabel}) <span class="q" title="${qAttr}">${qAttr}</span>`
      + `<button type="button" class="btn-mini" data-query="${qAttr}" data-action="copy-query">Copy query</button>`
      + `<a class="btn-mini" href="${escapeHtml(datadogExploreURL(site.site, site.from_date, site.to_date))}" target="_blank" rel="noopener" title="Opens Datadog Metrics Explorer on the same time window; paste the copied query.">Open in Datadog</a></h4>`;
    const errorBlock = site.error ? `<div class="source-error">${escapeHtml(site.error)}</div>` : '';
    if (!series.length) {
      return `<div class="metrics-site">${header}${errorBlock}${errorBlock ? '' : '<div class="empty">No data returned. The metric may not exist in this site, the tag filter may match nothing, or the window may be empty.</div>'}</div>`;
    }
    const scale = chartScale(unit);
    const chart = lineChartSvg(series.map((s, i) => ({
      label: s.scope || '*',
      color: colorForScope(s.scope || String(i), i),
      points: (s.points || []).filter(p => Array.isArray(p) && Number.isFinite(p[0]) && Number.isFinite(p[1])).map(p => [p[0], p[1] / scale.div]),
    })), { yLabel: scale.label, format: v => formatByUnit(v * scale.div, unit) });
    const summary = `<div class="metrics-summary"><div class="table-wrap"><table><thead><tr><th>scope</th><th>avg</th><th>min</th><th>max</th><th>last</th><th>n</th></tr></thead><tbody>`
      + series.map(s => `<tr><td>${escapeHtml(s.scope || '*')}</td><td>${formatByUnit(s.avg, unit)}</td><td>${formatByUnit(s.min, unit)}</td><td>${formatByUnit(s.max, unit)}</td><td>${formatByUnit(s.last, unit)}</td><td>${Number(s.count) || 0}</td></tr>`).join('')
      + `</tbody></table></div>${site.truncated ? `<div class="rows-note">… and ${Number(site.truncated) || 0} more series (sorted by avg desc; increase top_n to see more)</div>` : ''}</div>`;
    return `<div class="metrics-site">${header}${errorBlock}${metricsSummaryIntro(site, unit)}<div class="metrics-chart">${chart}</div>${summary}</div>`;
  }).join('');
}
