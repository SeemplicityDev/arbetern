import { html, render, live } from '../js/view.js';
import { theme, MODE_NAMES, THEME_NAMES } from '../js/theme.js';
import { themeMiniature } from '../js/shell/menu.js';

/** Draws the small theme switch of the guide's menu into host, and keeps it on the person's pick. */
export function drawQuickTheme(host: HTMLElement) {
  const draw = () => render(html`<fieldset>
      <legend><span class="theme-picker-head"><strong>Theme</strong><span>${THEME_NAMES[theme.theme]}</span></span></legend>
      <div class="quick-options">${theme.themes.map(name => html`<label class="quick-option" title=${THEME_NAMES[name]}>
        <input type="radio" name="quick-theme" value=${name} .checked=${live(theme.theme === name)} @change=${() => theme.setTheme(name)}>
        ${themeMiniature(name)}<span class="visually-hidden">${THEME_NAMES[name]}</span>
      </label>`)}</div>
    </fieldset>
    <fieldset class="mode-options">
      <legend class="visually-hidden">Light or dark</legend>
      ${theme.modes.map(name => html`<label class="mode-option">
        <input type="radio" name="quick-mode" value=${name} .checked=${live(theme.mode === name)} @change=${() => theme.setMode(name)}><span>${MODE_NAMES[name]}</span>
      </label>`)}
    </fieldset>`, host);
  theme.onChange(draw);
  draw();
}
