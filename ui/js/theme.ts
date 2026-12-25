export type ThemeName = 'petrol' | 'chalk' | 'workwear' | 'copper' | 'canary';
export type ModeName = 'light' | 'dark' | 'system';

export interface ThemeStore {
  readonly themes: readonly ThemeName[];
  readonly modes: readonly ModeName[];
  readonly theme: ThemeName;
  readonly mode: ModeName;
  /** The mode on screen. */
  readonly shown: 'light' | 'dark';
  /** Picks a theme; a name that is not one is ignored. */
  setTheme: (name: string) => void;
  setMode: (name: string) => void;
  onChange: (listener: () => void) => void;
}

declare global {
  interface Window {
    arbeternTheme: ThemeStore;
  }
}

/** The theme the page is drawn in; theme-boot.js made it before the first paint. */
export const theme = window.arbeternTheme;

export const THEME_NAMES: Record<ThemeName, string> = { petrol: 'Petrol', chalk: 'Chalk', workwear: 'Workwear', copper: 'Copper', canary: 'Canary' };
export const MODE_NAMES: Record<ModeName, string> = { light: 'Light', dark: 'Dark', system: 'System' };

const root = document.documentElement;
const colours = new Map<string, string>();
let styles: CSSStyleDeclaration | null = null;

theme.onChange(() => {
  colours.clear();
  styles = null;
});

/** The value of a colour token, such as --ink, in the theme on screen. */
export function colour(token: string) {
  let value = colours.get(token);
  if (value === undefined) {
    styles ||= getComputedStyle(root);
    value = styles.getPropertyValue(token).trim();
    colours.set(token, value);
  }
  return value;
}
