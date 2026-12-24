import * as api from '../api.js';
import {
  byId, escapeHtml, emptyHtml, errorHtml, statusPillHtml, timeCellHtml, fmtDateTime, fmtDuration, timeAgo, plural, debounce,
  keepOpen, chipsHtml,
} from '../dom.js';
import { mayManage, mayStart } from '../state.js';
import { openForm, formField, formValue, changedFields, uiError } from '../lib/dialog.js';
import { renderMarkdownDoc, renderRichText, renderCellValue } from '../lib/markdown.js';
import { renderMetricsPayload, copyMetricsQuery } from '../lib/metrics.js';
import {
  itemPath, itemApi, gitopsApi, loadGitops, gitopsLineHtml, gitopsProblemsHtml, gitopsWarningFor, gitopsBannerHtml, syncGitops,
  labelPillsHtml, groupedRowsHtml, searchRank, runSearch, searchNoteText, confirmDelete, detailHeadHtml, skillPickerHtml,
  pickedSkills, runAsText,
} from '../lib/automation.js';
import { subjectName, subjectChipsHtml } from '../lib/people.js';

const DELETE_NOTE = 'This stops its sync and removes its stored data.';
const REFRESH_WATCH_MS = 15 * 60 * 1000;

const view = { ctx: null, list: [], gitops: null, label: '', search: { q: '', order: null, semantic: false }, item: null, timer: 0, shown: '', refresh: null };

function promptInputs(prompt) {
  const out = new Set();
  const re = /\{\{\s*([A-Za-z0-9_]+)\s*\}\}/g;
  let m;
  while ((m = re.exec(prompt || ''))) out.add(m[1]);
  return [...out];
}

const isTemplate = d => d.kind === 'prompt' && !d.template_id && promptInputs(d.prompt).length > 0;

function kindHtml(d, byKey) {
  if (d.template_id) {
    const t = byKey.get(d.label + '/' + d.template_id);
    return `<span class="muted">rendered report</span><span class="sub">of ${escapeHtml(t ? (t.short_name || t.name) : d.template_id)}</span>`;
  }
  if (d.kind === 'prompt') {
    const inputs = promptInputs(d.prompt);
    return `<span class="muted">prompt template</span><span class="sub">${inputs.length ? plural(inputs.length, 'input') + ': ' + escapeHtml(inputs.join(', ')) : 'self-contained'}</span>`;
  }
  const sources = d.sources || [];
  return `<span class="muted">${plural(sources.length, 'source')}</span><span class="sub">${escapeHtml([...new Set(sources.map(s => s.type))].join(', '))}</span>`;
}

function restrictedTagHtml(d) {
  const viewers = d.viewers || [];
  return viewers.length ? ` <span class="tag" title="${escapeHtml('Shown only to ' + viewers.map(subjectName).join(', '))}">restricted</span>` : '';
}

function status(d) {
  if (d.last_error) return ['failed', 'failed', d.last_error];
  if (d.last_sync) return ['ok', 'ok', ''];
  if (isTemplate(d)) return ['paused', 'awaiting inputs', ''];
  return ['paused', 'not synced yet', ''];
}

/* List */

function paintList() {
  const el = byId('dash-list');
  if (!el) return;
  byId('dash-gitops').innerHTML = gitopsLineHtml('dashboards', view.gitops);
  byId('dash-warnings').innerHTML = gitopsProblemsHtml(view.gitops);
  if (view.label && !view.list.some(d => d.label === view.label)) view.label = '';
  byId('dash-filter').innerHTML = labelPillsHtml(view.list, view.label);
  const byKey = new Map(view.list.map(d => [d.label + '/' + d.id, d]));
  const rank = d => (d.template_id ? 2 : d.kind === 'prompt' ? 1 : 0);
  const rows = searchRank(view.search, view.list.filter(d => !view.label || d.label === view.label)
    .sort((a, b) => (a.label || '').localeCompare(b.label || '') || rank(a) - rank(b) || (a.name || '').localeCompare(b.name || '')));
  const note = byId('dash-search-note');
  note.hidden = !view.search.q;
  note.textContent = searchNoteText(view.search, rows.length);
  if (!rows.length) {
    el.innerHTML = emptyHtml(view.search.q ? 'No dashboard matches this search.' : view.list.length ? 'No dashboards under this label.' : 'No dashboards yet. Ask the assistant to create one, or add a descriptor to the GitOps repository.', true);
    return;
  }
  const manage = mayManage('dashboards');
  const rowHtml = d => {
    const url = itemPath('dashboard', d.label, d.id);
    if (!url) return '';
    const managed = d.source === 'gitops';
    const warning = gitopsWarningFor(view.gitops, d.label, d.id);
    return `<tr>
        <td><a href="${url}">${escapeHtml(d.name || d.id)}</a>${managed ? ' <span class="tag gitops" title="Managed from git; read-only here">gitops</span>' : ''}${restrictedTagHtml(d)}${warning ? ` <span class="tag warn" title="${escapeHtml(warning)}">sync warning</span>` : ''}
          <span class="sub" title="${escapeHtml(d.description || '')}">${escapeHtml(d.short_name || d.id)}${d.description ? ' · ' + escapeHtml(d.description) : ''}</span></td>
        <td>${kindHtml(d, byKey)}</td>
        <td><code class="mono small">${escapeHtml(runAsText(d))}</code>${(d.skills || []).length ? `<span class="sub">${plural(d.skills.length, 'pinned skill')}</span>` : ''}</td>
        <td><span class="tag">${escapeHtml(d.sync_interval || '—')}</span></td>
        <td>${statusPillHtml(status(d))}</td>
        ${timeCellHtml(d.last_sync)}
        <td><div class="actions">
          <a class="btn-mini" href="${url}">Open</a>
          ${manage && !managed ? `<button class="btn-mini danger" type="button" data-action="dash-delete" data-label="${escapeHtml(d.label)}" data-id="${escapeHtml(d.id)}">Delete</button>` : ''}
        </div></td>
      </tr>`;
  };
  const head = '<table class="data-table"><thead><tr><th>Dashboard</th><th>Kind</th><th>Runs as</th><th>Refresh</th><th>Status</th><th>Last sync</th><th></th></tr></thead><tbody>';
  el.innerHTML = head + (view.search.q ? rows.map(rowHtml).join('') : groupedRowsHtml(rows, 7, rowHtml)) + '</tbody></table>';
}

function loadList(ctx) {
  return api.swr(['/api/dashboards', gitopsApi('dashboards')], ([list, gitops]) => {
    if (!ctx.alive()) return;
    if (list.error) { byId('dash-list').innerHTML = errorHtml(list.error, 'The dashboards could not be listed.'); return; }
    view.list = list.data || [];
    view.gitops = gitops.data || null;
    paintList();
  });
}

function renderList(ctx) {
  view.label = ctx.query.get('label') || '';
  view.search = { q: '', order: null, semantic: false };
  ctx.root.innerHTML = `<div class="page-head">
      <div>
        <h1 class="page-title">Dashboards</h1>
        <p class="page-desc">Recurring data snapshots and prompt-rendered reports, grouped by label and refreshed on their own schedule.</p>
      </div>
      <div class="page-actions">
        <div class="pills" id="dash-filter"></div>
        <input class="search-input" id="dash-search" type="search" placeholder="Search dashboards by meaning…" autocomplete="off" aria-label="Search dashboards" data-input="dash-search">
      </div>
    </div>
    <div class="gitops-line" id="dash-gitops"></div>
    <div id="dash-warnings"></div>
    <p class="search-note" id="dash-search-note" hidden></p>
    <div class="list-panel list-scroll" id="dash-list"><div class="empty tall">Loading dashboards…</div></div>`;
  ctx.every(30000, () => loadList(ctx));
  return loadList(ctx);
}

const search = debounce(async (q, ctx) => {
  await runSearch('dashboards', view.search, q);
  if (ctx.alive()) paintList();
}, 300);

/* Detail */

function sourceContentHtml(content) {
  if (content === null || content === undefined) return '<div class="empty">No data.</div>';
  if (typeof content === 'object' && !Array.isArray(content) && content.kind === 'datadog_metrics') return renderMetricsPayload(content);
  if (typeof content === 'string') {
    if (/[*<`:]/.test(content)) return `<div class="rich">${renderRichText(content)}</div>`;
    return `<pre class="content">${escapeHtml(content)}</pre>`;
  }
  if (Array.isArray(content)) {
    if (!content.length) return '<div class="empty">No results.</div>';
    const first = content[0];
    if (first && typeof first === 'object' && !Array.isArray(first)) {
      const keys = [...content.reduce((s, r) => { Object.keys(r || {}).forEach(k => s.add(k)); return s; }, new Set())].slice(0, 10);
      const rows = content.slice(0, 100).map(r => '<tr>' + keys.map(k => `<td>${renderCellValue((r || {})[k])}</td>`).join('') + '</tr>').join('');
      return `<div class="table-wrap"><table><thead><tr>${keys.map(k => `<th>${escapeHtml(k)}</th>`).join('')}</tr></thead><tbody>${rows}</tbody></table></div>`
        + (content.length > 100 ? `<div class="rows-note">Showing 100 of ${content.length} rows.</div>` : '');
    }
  }
  return `<pre class="content">${escapeHtml(JSON.stringify(content, null, 2))}</pre>`;
}

function runPanelHtml(d) {
  const skills = d.skills || [];
  const viewers = d.viewers || [];
  return `<section class="panel run-facts"><h2>How it runs</h2>
      <dl class="facts"><dt>Label</dt><dd>${escapeHtml(d.label || '—')}</dd>
        <dt>Runs as</dt><dd><code>${escapeHtml(runAsText(d))}</code>${d.run_as ? '' : '<small>its label</small>'}</dd>
        <dt>Pinned skills</dt><dd>${skills.length ? `<div class="tool-chips">${chipsHtml(skills)}</div>` : '<span class="muted">none</span>'}</dd>
        <dt>Shown to</dt><dd>${viewers.length ? `<div class="tool-chips">${subjectChipsHtml(viewers)}</div>` : '<span class="muted">everyone who may use the console</span>'}</dd>
      </dl></section>`;
}

async function loadInstances(d, ctx) {
  const r = await api.settle(api.get('/api/dashboards?label=' + encodeURIComponent(d.label)));
  const box = byId('dd-instances');
  if (!ctx.alive() || !box) return;
  if (r.error) { box.innerHTML = errorHtml(r.error, 'The instances could not be listed.'); return; }
  const insts = (r.data || []).filter(x => x.template_id === d.id).sort((a, b) => (a.name || '').localeCompare(b.name || ''));
  byId('dd-inst-meta').textContent = plural(insts.length, 'instance');
  if (!insts.length) { box.innerHTML = '<div class="empty">None yet. Render one above.</div>'; return; }
  box.innerHTML = insts.map(x => {
    const url = itemPath('dashboard', x.label, x.id);
    if (!url) return '';
    const label = x.inputs && Object.keys(x.inputs).length
      ? Object.keys(x.inputs).sort().map(k => escapeHtml(x.inputs[k])).join(' · ')
      : escapeHtml(x.name || x.id);
    const [cls, text] = status(x);
    return `<a class="inst-row" href="${url}"><span class="inst-label">${label}</span><span class="inst-when"><span class="status-pill ${cls}">${escapeHtml(text)}</span>${x.last_sync ? escapeHtml(timeAgo(x.last_sync)) : 'pending'}</span></a>`;
  }).join('');
}

function refreshButtonHtml(isInstance) {
  if (view.refresh) return '<button class="btn-mini" type="button" disabled title="A sync of this dashboard is running; the page shows its result when it lands.">Refreshing…</button>';
  const title = isInstance ? 'Rebuild this report now with its saved inputs and the current template prompt.' : 'Sync this dashboard now; its schedule stays as it is.';
  return `<button class="btn-mini primary" type="button" data-action="dd-refresh" title="${title}">Refresh now</button>`;
}

function settleRefresh(d) {
  const r = view.refresh;
  if (r && (r.key !== d.label + '/' + d.id || (d.last_sync || '') !== r.since || Date.now() > r.until)) view.refresh = null;
}

function paintDetail() {
  const d = view.item;
  const ctx = view.ctx;
  const root = ctx.root;
  const managed = d.source === 'gitops';
  const manage = mayManage('dashboards');
  const isPrompt = d.kind === 'prompt';
  const isInstance = !!d.template_id;
  const template = isTemplate(d);
  const hasReport = isPrompt && !!(d.markdown && d.markdown.trim());
  const key = d.label + '/' + d.id;
  ctx.title(d.name || d.id);

  const kindLabel = isInstance ? 'rendered report' : template ? 'prompt template' : isPrompt ? 'prompt report' : plural((d.sources || []).length, 'source');
  const tags = `${statusPillHtml(status(d))}
    <span class="tag">${escapeHtml(kindLabel)}</span>
    <span class="tag" title="refresh interval">every ${escapeHtml(d.sync_interval || '—')}</span>
    ${d.last_sync ? `<span class="tag" title="${escapeHtml(fmtDateTime(d.last_sync))}">synced ${escapeHtml(timeAgo(d.last_sync))}</span>` : ''}
    ${managed ? '<span class="tag gitops" title="Managed from git; read-only here">gitops</span>' : ''}
    <span class="tag" title="dashboard id">${escapeHtml(d.id)}</span>`;
  const actions = `
    ${!template && mayStart('dashboards', d) ? refreshButtonHtml(isInstance) : ''}
    ${hasReport ? '<button class="btn-mini" type="button" data-action="dd-print" title="Print or save the report as PDF.">PDF</button>' : ''}
    ${manage && !managed ? '<button class="btn-mini" type="button" data-action="dd-edit">Edit</button><button class="btn-mini danger" type="button" data-action="dd-delete">Delete</button>' : ''}`;

  let banners = managed ? gitopsBannerHtml('dashboards', view.gitops, d) : '';
  if (d.last_error && !isPrompt) banners += `<div class="detail-banner danger"><strong>Last sync failed</strong>${d.last_sync ? ' (' + escapeHtml(fmtDateTime(d.last_sync)) + ')' : ''}: ${escapeHtml(d.last_error)}</div>`;
  const head = detailHeadHtml({ parent: 'dashboards', parentTitle: 'Dashboards', label: d.label, name: d.name || d.id, description: d.description, tags, actions }) + banners;
  const promptPanel = isPrompt && d.prompt
    ? `<details class="panel prompt-panel" data-key="prompt"><summary>Prompt</summary><pre class="prompt">${escapeHtml(d.prompt)}</pre></details>`
    : '';

  if (template) {
    // The render form is kept across refreshes so typed inputs survive the poll.
    if (view.shown === key && byId('dd-form')) {
      byId('dd-head').innerHTML = head;
      loadInstances(d, ctx);
      return;
    }
    view.shown = key;
    const inputs = promptInputs(d.prompt);
    root.innerHTML = `<div id="dd-head">${head}</div>${runPanelHtml(d)}${promptPanel}
      <section class="panel">
        <h2>Render this dashboard</h2>
        <p class="panel-note">Fill in the inputs to render a live report. It refreshes on its own every ${escapeHtml(d.sync_interval || '5m')}.</p>
        ${mayStart('dashboards', d) ? `<form id="dd-form" class="dd-form" autocomplete="off" data-action="dd-render">
          ${inputs.map(n => formField(escapeHtml(n), `<input class="form-input" data-name="${escapeHtml(n)}" placeholder="${escapeHtml(n)}">`)).join('')}
          ${formField('Refresh interval', `<input class="form-input" id="dd-interval" placeholder="${escapeHtml(d.sync_interval || '5m')}">`, 'Optional, for example 5m or 1h.')}
          <div class="form-actions"><button class="btn-mini primary" type="submit">Render</button><span class="form-error" id="dd-status"></span></div>
        </form>` : '<div class="empty" id="dd-form">You may not render this report. It takes the dashboard_admin role, or a place on the trigger list of the service it runs as.</div>'}
      </section>
      <section class="panel"><h2>Rendered instances <small id="dd-inst-meta"></small></h2><div id="dd-instances"><div class="empty">Loading…</div></div></section>`;
    loadInstances(d, ctx);
    return;
  }

  view.shown = key;
  if (isPrompt) {
    let reportHead = '';
    if (isInstance) {
      const chips = Object.keys(d.inputs || {}).sort().map(k => `<span class="input-chip"><b>${escapeHtml(k)}</b>: ${escapeHtml(d.inputs[k])}</span>`).join('');
      const tmpl = itemPath('dashboard', d.label, d.template_id);
      reportHead = `<div class="report-inputs">${chips}${tmpl ? `<a class="report-tmpl" href="${tmpl}">Template</a>` : ''}</div>`;
    }
    const errBanner = d.last_error
      ? `<div class="render-error"><strong>Last render failed</strong>${d.last_sync ? ' (' + escapeHtml(fmtDateTime(d.last_sync)) + ')' : ''}: ${escapeHtml(d.last_error)}${hasReport ? ' The previous successful report is shown below.' : ''}</div>`
      : '';
    const body = hasReport ? renderMarkdownDoc(d.markdown)
      : (d.last_error ? '' : '<div class="empty">Rendering… this can take up to a minute. The page refreshes on its own.</div>');
    keepOpen(root, () => { root.innerHTML = head + runPanelHtml(d) + promptPanel + `<article class="report">${reportHead}${errBanner}${body}</article>`; });
    return;
  }

  const cards = (d.sources || []).map((s, i) => {
    const name = s.name || (s.type + '_' + i);
    const res = (d.data || {})[name] || {};
    const meta = (res.fetched_at ? fmtDateTime(res.fetched_at) : 'pending') + (res.duration_ms != null ? ' · ' + fmtDuration(res.duration_ms) : '');
    return `<section class="panel source"><h2><span>${escapeHtml(name)}</span><span class="tag">${escapeHtml(s.type)}</span><small>${escapeHtml(meta)}</small></h2>${res.error ? `<div class="source-error">${escapeHtml(res.error)}</div>` : sourceContentHtml(res.content)}</section>`;
  }).join('');
  keepOpen(root, () => {
    root.innerHTML = head + runPanelHtml(d) + `<div class="detail-stack">${cards || '<div class="empty tall">This dashboard has no sources.</div>'}</div>
      <div class="detail-foot">Refreshed ${escapeHtml(new Date().toLocaleTimeString())} · updates every 15 seconds</div>`;
  });
}

function pollMs(d) {
  if (view.refresh) return 5000;
  return d.kind === 'prompt' && !isTemplate(d) && !(d.markdown && d.markdown.trim()) && !d.last_error ? 5000 : 15000;
}

async function movedHtml(id) {
  const list = await api.settle(api.get('/api/dashboards'));
  const found = (list.data || []).filter(d => d.id === id);
  const url = found.length === 1 ? itemPath('dashboard', found[0].label, id) : '';
  return url ? `<div class="empty tall error-note"><strong>This dashboard is under the label ${escapeHtml(found[0].label)} now.</strong><span><a href="${url}">Open it there</a></span></div>` : '';
}

async function loadDetail(ctx, quiet) {
  const { label, id } = ctx.params;
  if (!ctx.alive()) return;
  clearTimeout(view.timer);
  const [item, gitops] = await Promise.all([api.settle(api.get(itemApi('dashboard', label, id))), loadGitops('dashboards')]);
  if (!ctx.alive()) return;
  if (item.error) {
    if (!(quiet && view.item)) {
      const moved = item.error.status === 404 ? await movedHtml(id) : '';
      if (!ctx.alive()) return;
      const what = { 403: 'You may not see this dashboard.', 404: 'There is no such dashboard.' }[item.error.status] || 'The dashboard could not be read.';
      ctx.root.innerHTML = `<div class="page-head"><div><div class="crumbs"><a href="/ui/dashboards">Dashboards</a></div><h1 class="page-title">Dashboard</h1></div></div>`
        + (moved || errorHtml(item.error, what));
      return;
    }
  } else {
    view.item = item.data;
    view.gitops = gitops;
    settleRefresh(view.item);
    paintDetail();
  }
  view.timer = ctx.later(pollMs(view.item), () => loadDetail(ctx, true));
}

async function editForm() {
  const d = view.item;
  const ctx = view.ctx;
  const isInstance = !!d.template_id;
  const ownRun = d.kind === 'prompt' && !isInstance;
  const [skills, tmpl] = await Promise.all([
    ownRun ? api.settle(api.get('/api/skills')) : null,
    isInstance ? api.settle(api.get(itemApi('dashboard', d.label, d.template_id))) : null,
  ]);
  if (!ctx.alive()) return;
  if (tmpl && !tmpl.error) {
    openForm({
      title: 'Edit dashboard',
      subtitle: d.name || d.id,
      readOnly: true,
      html: `<div class="form-hint">This report is rendered from the template <strong>${escapeHtml(tmpl.data.name || d.template_id)}</strong> and takes its label, service and skills from it: a new label on the template moves this report with it.</div>`,
    });
    return;
  }
  const read = () => ({ label: formValue('dd-label'), ...(ownRun ? { run_as: formValue('dd-run-as'), skills: pickedSkills('dd-skills') } : {}) });
  openForm({
    title: 'Edit dashboard',
    subtitle: d.name || d.id,
    saveLabel: 'Save changes',
    html: formField('Label', `<input class="form-input" id="dd-label" maxlength="63" value="${escapeHtml(d.label || '')}" autocapitalize="off" spellcheck="false">`, `Lowercase letters, digits and hyphens. A new label moves the dashboard${ownRun ? ', and every report rendered from it,' : ''} to a new address with its data.`)
      + (ownRun
        ? formField('Runs as', `<input class="form-input" id="dd-run-as" value="${escapeHtml(d.run_as || '')}" placeholder="${escapeHtml(d.label || '')}" autocapitalize="off" spellcheck="false">`, 'The service principal its refreshes act as; it must exist under <code>services</code> in the access policy. Empty runs it as its label.')
          + formField('Pinned skills', skillPickerHtml('dd-skills', skills.data, d.skills || []), 'Given to every render on top of what the planner picks.')
        : '')
      + '<div class="form-hint">Sources, prompt and interval are changed by asking the assistant, or in the GitOps repository.</div>',
    onSave: async () => {
      const body = read();
      if (!body.label) throw new Error('Label is required.');
      const changes = changedFields(before, body);
      if (!changes) return;
      const saved = await api.patch(itemApi('dashboard', d.label, d.id), changes);
      if (!ctx.alive()) return;
      if (saved.label !== d.label) {
        ctx.go(itemPath('dashboard', saved.label, saved.id) || '/ui/dashboards');
        return;
      }
      view.item = saved;
      paintDetail();
    },
  });
  const before = read();
}

export default {
  render(ctx) {
    view.ctx = ctx;
    view.item = null;
    view.shown = '';
    view.refresh = null;
    if (ctx.params.id) return loadDetail(ctx);
    return renderList(ctx);
  },

  actions: {
    'label-filter': el => { view.label = el.dataset.value; paintList(); },
    'dash-search': (el, e, ctx) => search(el.value, ctx),
    'gitops-sync': (el, e, ctx) => syncGitops('dashboards', el, ctx.alive, () => (view.item ? loadDetail(ctx, true) : loadList(ctx))),
    'copy-query': el => copyMetricsQuery(el),
    'dd-print': () => window.print(),
    'dd-edit': () => editForm(),
    async 'dash-delete'(el, e, ctx) {
      if (await confirmDelete('dashboard', el.dataset.label, el.dataset.id, DELETE_NOTE)) await loadList(ctx);
    },
    async 'dd-delete'(el, e, ctx) {
      const d = view.item;
      if (d && await confirmDelete('dashboard', d.label, d.id, DELETE_NOTE)) ctx.go('/ui/dashboards');
    },
    async 'dd-render'(form, e, ctx) {
      const d = view.item;
      const note = byId('dd-status');
      const inputs = {};
      form.querySelectorAll('input[data-name]').forEach(el => { inputs[el.dataset.name] = el.value.trim(); });
      const missing = Object.keys(inputs).filter(k => !inputs[k]);
      if (missing.length) { note.textContent = 'Fill in: ' + missing.join(', '); return; }
      const btn = form.querySelector('button[type=submit]');
      btn.disabled = true;
      note.textContent = '';
      try {
        const res = await api.post(itemApi('dashboard', d.label, d.id) + '/render', { inputs, interval: formValue('dd-interval') });
        const url = itemPath('dashboard', d.label, res.id);
        if (url) ctx.go(url);
      } catch (err) {
        note.textContent = 'Render failed: ' + err.message;
        btn.disabled = false;
      }
    },
    async 'dd-refresh'(el, e, ctx) {
      const d = view.item;
      if (!d) return;
      el.disabled = true;
      try {
        await api.post(itemApi('dashboard', d.label, d.id) + '/refresh');
      } catch (err) {
        // 409: a sync of it is already running, which the page then waits for like its own.
        if (!(err instanceof api.ApiError && err.status === 409)) {
          el.disabled = false;
          await uiError('The refresh did not start', err);
          return;
        }
      }
      if (!ctx.alive()) return;
      view.refresh = { key: d.label + '/' + d.id, since: d.last_sync || '', until: Date.now() + REFRESH_WATCH_MS };
      paintDetail();
      clearTimeout(view.timer);
      view.timer = ctx.later(pollMs(d), () => loadDetail(ctx, true));
    },
  },
};
