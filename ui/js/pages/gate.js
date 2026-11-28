import { escapeHtml } from '../dom.js';

const LOCK = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="4.5" y="10.5" width="15" height="10" rx="2.5"/><path d="M8 10.5V7.5a4 4 0 0 1 8 0v3"/></svg>';

/** The one page a caller sees when the API will not serve them: not signed in, or not allowed to use the assistant. */
export function renderGate(root, kind, reason) {
  if (kind === 'anonymous') {
    root.innerHTML = `<div class="gate">
      <div class="gate-icon">${LOCK}</div>
      <h1 class="page-title">Sign in to continue</h1>
      <p>This console is reached through your organisation's sign-in proxy, and this request arrived without a signed-in identity.</p>
      <p>Reload the page to go through sign-in again. If you land here every time, the proxy is not passing your identity on: ask whoever runs this deployment.</p>
      <div class="actions"><button type="button" class="btn-mini primary" data-action="reload-page">Reload and sign in</button></div>
    </div>`;
    return;
  }
  root.innerHTML = `<div class="gate">
    <div class="gate-icon">${LOCK}</div>
    <h1 class="page-title">You are signed in, but may not use the assistant</h1>
    <blockquote class="gate-reason">${escapeHtml(reason || 'The server gave no reason.')}</blockquote>
    <p>Access is granted in the access policy. Ask an access admin of this deployment to add you or one of your groups.</p>
    <div class="actions"><button type="button" class="btn-mini" data-action="reload-page">Check again</button></div>
  </div>`;
}
