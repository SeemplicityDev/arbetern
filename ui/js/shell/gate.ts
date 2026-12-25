import { html } from '../view.js';
import { icon } from '../parts/icons.js';

const reload = () => location.reload();

/** The one page a caller sees when the API will not serve them: not signed in, or not allowed to use the assistant. */
export function gate(kind: 'anonymous' | 'forbidden', reason?: string) {
  if (kind === 'anonymous') {
    return html`<main class="page gate-page">
      ${icon('lock', { size: 28 })}
      <h1>Sign in to continue</h1>
      <p>This console is reached through your organisation’s sign-in proxy, and this request arrived without a signed-in identity.</p>
      <p class="dim">Reload the page to go through sign-in again. If you land here every time, the proxy is not passing your identity on. Ask whoever runs this deployment.</p>
      <div class="actions"><button type="button" class="button primary" @click=${reload}>Reload and sign in</button></div>
    </main>`;
  }
  return html`<main class="page gate-page">
    ${icon('lock', { size: 28 })}
    <h1>You are signed in, but may not use the assistant</h1>
    <blockquote class="gate-reason">${reason || 'The server gave no reason.'}</blockquote>
    <p class="dim">Access is given in the access policy. Ask an access admin of this deployment to add you or one of your groups.</p>
    <div class="actions"><button type="button" class="button" @click=${reload}>Check again</button></div>
  </main>`;
}
