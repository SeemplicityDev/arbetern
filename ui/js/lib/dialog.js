import { byId, escapeHtml } from '../dom.js';

let dialogState = null;
let dialogQueue = Promise.resolve();
let formState = null;

// Requests queue so two callers never fight over the single dialog element.
function showDialog(opts) {
  const run = () => new Promise(resolve => {
    const ok = byId('dialog-ok');
    const cancel = byId('dialog-cancel');
    byId('dialog-title').textContent = opts.title || '';
    byId('dialog-message').textContent = opts.message || '';
    byId('dialog').dataset.tone = opts.tone || 'info';
    ok.textContent = opts.okLabel || 'OK';
    ok.className = 'btn-mini ' + (opts.tone === 'danger' ? 'danger solid' : 'primary');
    cancel.textContent = opts.cancelLabel || 'Cancel';
    cancel.hidden = opts.kind === 'alert';
    dialogState = { kind: opts.kind, resolve, restore: document.activeElement };
    byId('dialog-overlay').classList.add('active');
    ok.focus();
  });
  const p = dialogQueue.then(run, run);
  dialogQueue = p.catch(() => {});
  return p;
}

function settleDialog(accepted) {
  const st = dialogState;
  if (!st) return;
  dialogState = null;
  byId('dialog-overlay').classList.remove('active');
  if (st.restore && st.restore.focus && document.contains(st.restore)) st.restore.focus();
  if (st.kind === 'confirm') st.resolve(!!accepted);
  else st.resolve();
}

export function uiAlert(message, opts) { return showDialog({ kind: 'alert', message, ...opts }); }
export function uiConfirm(message, opts) { return showDialog({ kind: 'confirm', message, ...opts }); }
export function uiError(title, err) {
  return uiAlert(err && err.message ? err.message : String(err), { title, tone: 'danger' });
}

/**
 * Opens the shared editor panel. onSave may throw to keep it open with the error shown, or return a function to run
 * once it has closed. sticky keeps it open until its own button is pressed; onClose runs whenever it closes.
 */
export function openForm({ title, subtitle, html, saveLabel, onSave, readOnly, sticky, onClose }) {
  byId('form-title').textContent = title;
  byId('form-subtitle').textContent = subtitle || '';
  byId('form-body').innerHTML = html;
  byId('form-error').textContent = '';
  const save = byId('form-save');
  save.textContent = saveLabel || 'Save';
  save.disabled = false;
  save.hidden = !!readOnly;
  byId('form-cancel').textContent = readOnly ? 'Close' : 'Cancel';
  formState = { onSave, onClose, sticky: !!sticky };
  byId('form-overlay').classList.add('active');
  const first = byId('form-body').querySelector('input, textarea');
  if (first && !readOnly) setTimeout(() => first.focus(), 120);
}

function closeForm() {
  const st = formState;
  byId('form-overlay').classList.remove('active');
  formState = null;
  if (st && st.onClose) st.onClose();
}

export function formOpen() { return !!formState; }

async function submitForm() {
  if (!formState || !formState.onSave) return;
  const save = byId('form-save');
  const errEl = byId('form-error');
  save.disabled = true;
  errEl.textContent = '';
  try {
    const after = await formState.onSave();
    closeForm();
    if (typeof after === 'function') after();
  } catch (err) {
    errEl.textContent = err && err.message ? err.message : String(err);
    save.disabled = false;
  }
}

/** label and hint are trusted markup written by the caller; inputHtml carries already-escaped values. */
export function formField(label, inputHtml, hint) {
  return `<div class="form-field"><div class="form-label">${label}</div>${inputHtml}${hint ? `<div class="form-hint">${hint}</div>` : ''}</div>`;
}

export function formValue(id) {
  const el = byId(id);
  return el ? el.value.trim() : '';
}

export function checkRow(id, on, label) {
  return `<label class="check-row"><input type="checkbox" id="${id}"${on ? ' checked' : ''}> ${escapeHtml(label)}</label>`;
}

/** One value a line (or comma-separated) from a textarea, trimmed, without blanks. */
export function listValue(id) {
  return formValue(id).split(/[\n,]/).map(v => v.trim()).filter(Boolean);
}

export function kvRowHtml(k, v, keyHint, valueHint) {
  return `<div class="kv-row"><input class="form-input kv-key" placeholder="${escapeHtml(keyHint)}" value="${escapeHtml(k)}"><input class="form-input kv-val" placeholder="${escapeHtml(valueHint)}" value="${escapeHtml(v)}"><button type="button" class="btn-mini danger" data-action="kv-remove">Remove</button></div>`;
}

export function kvValues(containerId) {
  const out = {};
  byId(containerId).querySelectorAll('.kv-row').forEach(row => {
    const k = row.querySelector('.kv-key').value.trim();
    const v = row.querySelector('.kv-val').value.trim();
    if (k && v) out[k] = v;
  });
  return out;
}

/** What differs in after, or null; a save that sends only this undoes nothing someone else changed meanwhile. */
export function changedFields(before, after) {
  const changed = Object.entries(after).filter(([k, v]) => JSON.stringify(v) !== JSON.stringify(before[k]));
  return changed.length ? Object.fromEntries(changed) : null;
}

export const actions = {
  'dialog-ok': () => settleDialog(true),
  'dialog-cancel': () => settleDialog(false),
  'dialog-dismiss': (el, e) => { if (e.target === el) settleDialog(false); },
  'form-save': () => submitForm(),
  'form-close': () => closeForm(),
  'form-dismiss': (el, e) => { if (e.target === el && !(formState && formState.sticky)) closeForm(); },
  'chip-toggle': el => el.classList.toggle('on'),
  'kv-remove': el => el.closest('.kv-row').remove(),
};

export function onKeydown(e) {
  if (dialogState) {
    if (e.key === 'Escape') { settleDialog(false); return; }
    if (e.key !== 'Tab') return;
    const focusable = [...byId('dialog').querySelectorAll('button:not([hidden])')];
    if (!focusable.length) return;
    const first = focusable[0], last = focusable[focusable.length - 1];
    if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
    return;
  }
  if (formState && !formState.sticky && e.key === 'Escape') closeForm();
}
