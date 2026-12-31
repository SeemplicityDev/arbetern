import { svg, html, nothing } from '../view.js';

// One line weight, round ends, drawn on a 24 px grid. The design guide at /ui/design/ shows them all.
const PATHS = {
  overview: 'M4 11.2 12 4l8 7.2V20h-5.5v-5.5h-5V20H4z',
  sessions: 'M4 5h16v11.5H10L5.5 20v-3.5H4z',
  pulls: 'M6.5 8.5v7M17.5 15.5V10a3 3 0 0 0-3-3H11M13.5 4.5 11 7l2.5 2.5M6.5 3.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM6.5 15.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM17.5 15.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5z',
  tickets: 'M3.5 7h17v3.2a2 2 0 0 0 0 3.6V17h-17v-3.2a2 2 0 0 0 0-3.6zM14 7v2.2M14 11v2M14 14.8V17',
  workflows: 'M4 4h6v6H4zM14 14h6v6h-6zM10 7h5a2 2 0 0 1 2 2v5',
  projects: 'M3.5 6h6l2 2.5h9V19h-17z',
  file: 'M7 3.5h7l4.5 4.5v12.5H7zM14 3.5V8h4.5',
  dashboards: 'M4 20h16M7 16.5V11M12 16.5V5M17 16.5V8.5',
  skills: 'M5 4.5h11.5A1.5 1.5 0 0 1 18 6v13.5H6.5A1.5 1.5 0 0 1 5 18zM5 17a1.5 1.5 0 0 1 1.5-1.5H18M9 8.5h5',
  connections: 'M9 3.5V8M15 3.5V8M6.5 8h11v3a5.5 5.5 0 0 1-11 0zM12 16.5v4',
  subscriptions: 'M3.5 6h17v12h-17zM3.5 10h17M7 14.5h4',
  'all-subscriptions': 'M7 8.5h13.5v10.5H7zM7 12h13.5M3.5 15.5V5H17',
  context: 'M12 3.5 20 7.5l-8 4-8-4zM4 12l8 4 8-4M4 16.5l8 4 8-4',
  usage: 'M4 17.5a8.5 8.5 0 1 1 16 0M12 15.5l4-5.5',
  access: 'M12 3.5 19 6v5.5c0 4.3-2.9 7.6-7 9-4.1-1.4-7-4.7-7-9V6z',
  state: 'M5 6.5c0-1.7 3.1-3 7-3s7 1.3 7 3-3.1 3-7 3-7-1.3-7-3zM5 6.5v11c0 1.7 3.1 3 7 3s7-1.3 7-3v-11M5 12c0 1.7 3.1 3 7 3s7-1.3 7-3',
  find: 'M10.5 4.5a6 6 0 1 0 0 12 6 6 0 0 0 0-12zM15 15l5 5',
  plus: 'M12 5v14M5 12h14',
  close: 'M6 6l12 12M18 6 6 18',
  back: 'M14.5 6 8.5 12l6 6',
  external: 'M10 5H5v14h14v-5M13.5 4.5h6v6M19 5l-8.5 8.5',
  check: 'M5 12.5 10 17.5 19 7',
  down: 'M6.5 9.5 12 15l5.5-5.5',
  up: 'M6.5 14.5 12 9l5.5 5.5',
  opens: 'M9.5 6.5 15 12l-5.5 5.5',
  updown: 'M8 9.5 12 5.5l4 4M8 14.5l4 4 4-4',
  clock: 'M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16zM12 7.8V12l3 2',
  alert: 'M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16zM12 8v4.5M12 15.8h.01',
  info: 'M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16zM12 11v5M12 8h.01',
  lock: 'M6.5 11h11v8.5h-11zM8.5 11V8a3.5 3.5 0 0 1 7 0v3',
  hidden: 'M3 12s3.5-6 9-6 9 6 9 6-3.5 6-9 6-9-6-9-6zM12 9.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM4.5 4.5l15 15',
  copy: 'M9 9h10.5v10.5H9zM15 9V4.5H4.5V15H9',
  refresh: 'M19.5 12a7.5 7.5 0 1 1-2.2-5.3M19.5 4.5v4h-4',
  table: 'M4 5.5h16v13H4zM4 10h16M4 14.2h16M10 10v8.5',
  chart: 'M4 19.5h16M5 15l4.5-5 4 3L19 6.5',
  window: 'M4 5.5h16v13H4zM4 9.5h16',
  git: 'M12 7.5v9M12 3.5a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM12 16.5a2 2 0 1 0 0 4 2 2 0 0 0 0-4z',
};

/** @param options label names the icon when it stands alone. */
export type IconName = keyof typeof PATHS;

export function icon(name: IconName, { size = 18, weight = '', label = '', cls = '' }: { size?: number; weight?: '' | 'bold' | 'heavy'; label?: string; cls?: string } = {}) {
  return html`<svg class="icon ${weight} ${cls}" width=${size} height=${size} viewBox="0 0 24 24" role=${label ? 'img' : nothing} aria-label=${label || nothing} aria-hidden=${label ? nothing : 'true'}>${svg`<path d=${PATHS[name]}></path>`}</svg>`;
}

/** The arbetern mark; onPage draws it for the page surface instead of the menu. */
export function logo(size = 30, onPage = false) {
  return html`<svg class="logo ${onPage ? 'on-page' : ''}" width=${size} height=${size} viewBox="0 0 34 34" aria-hidden="true">${svg`<path class="logo-frill" d="M17 18L24.75 4.58Q19.45 6.46 15.38 2.58Q12.2 7.23 6.63 6.48Q6.79 12.1 1.84 14.78Q5.27 19.23 2.84 24.3Q8.24 25.89 9.25 31.42z"></path><path class="logo-cut" d="M17 18L15.17 0.6M17 18L5.29 4.99M17 18L-0.12 14.36M17 18L1.01 25.12"></path><path class="logo-head" d="M13.4 14.7 20.5 11.4l9 2.7 2.2 1.9-.7 2-10.4 3.2-5.9 7.9-3.1-6.5z"></path><circle class="logo-eye" cx="21" cy="15.5" r="1.35"></circle>`}</svg>`;
}
