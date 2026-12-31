import { html, svg, nothing, live } from '../view.js';
import { state, hasRole } from '../state.js';
import { theme, THEME_NAMES, MODE_NAMES } from '../theme.js';
import type { ThemeName } from '../theme.js';
import { ARCHITECTURE_PATH, GUIDE_PATH, initialsOf, isGuide, personLabel } from '../format.js';
import { icon, logo } from '../parts/icons.js';

interface MenuItem {
  key: string;
  name: string;
  href: string;
  icon: Parameters<typeof icon>[0];
  shown?: () => boolean;
}

/** What the menu draws from. */
export interface ShellState {
  /** The key of the menu item the open page belongs to. */
  current: string;
  profileOpen: boolean;
  findOpen: boolean;
  /** How many things wait for the person's answer. */
  waiting: number;
  gated: boolean;
}

export interface MenuHandlers {
  toggleProfile: () => void;
  closeProfile: () => void;
  profileKey: (event: KeyboardEvent) => void;
  profileFocusOut: (event: FocusEvent) => void;
  toggleFind: () => void;
}

declare global {
  // Chromium's client hints, which the DOM types do not describe.
  interface Navigator {
    userAgentData?: { platform?: string };
  }
}

export const MENU: { name: string; items: MenuItem[] }[] = [
  { name: '', items: [
    { key: 'overview', name: 'Overview', href: '/ui/', icon: 'overview' },
    { key: 'sessions', name: 'Sessions', href: '/ui/sessions', icon: 'sessions' },
    { key: 'pulls', name: 'Pull requests', href: '/ui/pulls', icon: 'pulls' },
    { key: 'tickets', name: 'Tickets', href: '/ui/tickets', icon: 'tickets' },
  ] },
  { name: 'Automation', items: [
    { key: 'workflows', name: 'Workflows', href: '/ui/workflows', icon: 'workflows' },
    { key: 'projects', name: 'Projects', href: '/ui/projects', icon: 'projects', shown: () => state.settings.projects === true },
    { key: 'dashboards', name: 'Dashboards', href: '/ui/dashboards', icon: 'dashboards' },
  ] },
  { name: 'Setup', items: [
    { key: 'skills', name: 'Skills', href: '/ui/skills', icon: 'skills' },
    { key: 'connections', name: 'Connections', href: '/ui/integrations', icon: 'connections' },
    { key: 'context', name: 'Context', href: '/ui/context', icon: 'context' },
    { key: 'subscriptions', name: 'Subscriptions', href: '/ui/subscriptions', icon: 'subscriptions', shown: () => state.settings.subscriptions === true },
  ] },
  { name: 'Admin', items: [
    { key: 'usage', name: 'Usage', href: '/ui/billing', icon: 'usage' },
    { key: 'access', name: 'Access', href: '/ui/access', icon: 'access', shown: () => hasRole('access_admin') },
    { key: 'all-subscriptions', name: 'All subscriptions', href: '/ui/subscriptions/all', icon: 'all-subscriptions', shown: () => state.settings.subscriptions === true && hasRole('state_viewer') },
    { key: 'state', name: 'Stored state', href: '/ui/backend', icon: 'state', shown: () => hasRole('state_viewer') },
  ] },
];

export const PROFILE_LINKS = [
  { name: 'Profile', href: '/ui/profile' },
  { name: 'What’s new', href: '/ui/changelog' },
  { name: 'API reference', href: '/ui/api' },
  { name: 'Architecture guide', href: ARCHITECTURE_PATH },
];

/** The menu items the person may open, group by group. */
export const shownMenu = () => MENU.map(g => ({ ...g, items: g.items.filter(i => !i.shown || i.shown()) })).filter(g => g.items.length);

const isMac = /mac|iphone|ipad/i.test(navigator.userAgentData?.platform || navigator.platform || '');
export const FIND_KEY = isMac ? '⌘K' : 'Ctrl K';

const guideMark = icon('opens', { size: 16 });

/** The layout in miniature; it carries its own data-theme, so it shows that theme whatever the page uses. */
export const themeMiniature = (name: ThemeName) => html`<svg class="theme-preview" data-theme=${name} data-mode=${theme.shown} width="46" height="30" viewBox="0 0 46 30" aria-hidden="true">${svg`<path class="fill-page" d="M0 0h46v30h-46z"></path><path class="fill-frame" d="M0 0h13v30h-13z"></path><path class="fill-pane" d="M34 0h12v30h-12z"></path><path class="fill-page" d="M4 10h9v5h-9z"></path><path class="fill-frame-dim" d="M4 5h6v2h-6zM4 18h5v2h-5zM4 23h6v2h-6z"></path><path class="fill-signal" d="M16 5h15v7h-15z"></path><path class="fill-edge" d="M16 15h12v2h-12zM16 19h15v2h-15zM16 23h10v2h-10z"></path><path class="fill-bar" d="M36 19h2v6h-2zM39 15h2v10h-2z"></path><path class="fill-bar-now" d="M42 21h2v4h-2z"></path>`}</svg>`;

/** The themes and the modes to pick from, with the way to the design guide; the profile menu holds it. */
export function themePicker() {
  return html`<div class="theme-picker">
    <fieldset>
      <legend><span class="theme-picker-head"><strong>Theme</strong><span>Only you see it</span></span></legend>
      ${theme.themes.map(name => html`<label class="theme-option">
        <input type="radio" name="theme" value=${name} .checked=${live(theme.theme === name)} @change=${() => theme.setTheme(name)}>
        ${themeMiniature(name)}<span>${THEME_NAMES[name]}</span>${icon('check', { size: 16, weight: 'heavy', cls: 'theme-tick' })}
      </label>`)}
    </fieldset>
    <fieldset class="mode-options">
      <legend class="visually-hidden">Light or dark</legend>
      ${theme.modes.map(name => html`<label class="mode-option">
        <input type="radio" name="mode" value=${name} .checked=${live(theme.mode === name)} @change=${() => theme.setMode(name)}><span>${MODE_NAMES[name]}</span>
      </label>`)}
    </fieldset>
    <a class="guide-link theme-guide" href=${GUIDE_PATH}>Design guide${guideMark}</a>
  </div>`;
}

function profile(shell: ShellState, on: MenuHandlers) {
  const me = state.me;
  const signedIn = !!me && !me.anonymous;
  const name = signedIn ? personLabel(me) : 'Not signed in';
  return html`<div class="profile" id="profile" tabindex="-1" @keydown=${on.profileKey} @focusout=${on.profileFocusOut}>
    <button type="button" class="profile-button" id="profile-toggle" aria-expanded=${shell.profileOpen ? 'true' : 'false'} aria-controls="profile-menu" @click=${on.toggleProfile}>
      <span class="avatar" aria-hidden="true">${signedIn ? initialsOf(name) : '?'}</span>
      <span class="profile-name">${name}<span class="visually-hidden">, account and theme</span></span>
      ${icon('updown', { size: 16 })}
    </button>
    <div class="profile-menu" id="profile-menu" ?hidden=${!shell.profileOpen}>
      ${signedIn && !shell.gated ? PROFILE_LINKS.map(l => html`<a class=${isGuide(l.href) ? 'guide-link' : nothing} href=${l.href} @click=${on.closeProfile}>${l.name}${isGuide(l.href) ? guideMark : nothing}</a>`) : nothing}
      ${themePicker()}
    </div>
  </div>`;
}

/** The side menu: the brand, Ask or find, the pages and the profile menu. */
export function menu(shell: ShellState, on: MenuHandlers) {
  return html`<div class="menu-inner">
      <div class="window-bar topbar" aria-hidden="true"></div>
      <a class="menu-brand" href="/ui/">${logo(30)}<span>${state.settings.header}</span></a>
      ${shell.gated ? html`<div class="menu-list"></div>` : html`
        <button type="button" class="menu-find ${shell.findOpen ? 'on' : ''}" id="find-toggle" aria-expanded=${shell.findOpen ? 'true' : 'false'} aria-controls="find" @click=${on.toggleFind}>
          ${icon('find')}<span>Ask or find</span><span class="menu-key" aria-hidden="true">${FIND_KEY}</span>
        </button>
        <div class="menu-list">${shownMenu().map((group, g) => html`
          ${group.name ? html`<p class="menu-group" id="menu-group-${g}">${group.name}</p>` : nothing}
          <ul aria-labelledby=${group.name ? `menu-group-${g}` : nothing}>${group.items.map(item => html`<li>
            <a class="menu-item" href=${item.href} aria-current=${shell.current === item.key ? 'page' : nothing}>
              ${icon(item.icon)}<span>${item.name}</span>
              ${item.key === 'overview' && shell.waiting ? html`<span class="menu-count">${shell.waiting}<span class="visually-hidden"> waiting for you</span></span>` : nothing}
            </a>
          </li>`)}</ul>`)}
        </div>`}
      ${profile(shell, on)}
    </div>`;
}
