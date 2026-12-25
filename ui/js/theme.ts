export type ThemeName = 'petrol' | 'chalk' | 'workwear' | 'copper' | 'canary' | 'house';
export type ModeName = 'light' | 'dark' | 'system';
/** What a person picks: the theme, and the mode it is shown in. */
export type PickField = 'theme' | 'mode';

export interface ThemeStore {
  readonly themes: readonly ThemeName[];
  readonly modes: readonly ModeName[];
  /** What someone who never picked is shown. */
  readonly defaults: { readonly theme: ThemeName; readonly mode: ModeName };
  readonly theme: ThemeName;
  readonly mode: ModeName;
  /** The mode on screen. */
  readonly shown: 'light' | 'dark';
  /** The picks made in this browser that the server does not keep yet. */
  readonly unsent: readonly PickField[];
  /** Picks a theme; a name that is not one is ignored. */
  setTheme: (name: string) => void;
  setMode: (name: string) => void;
  /** Takes the pick the server keeps for the person; unlike a pick made here, it is not sent back. */
  adopt: (pick: { theme?: string; mode?: string }) => void;
  /** Notes that the server keeps every pick made here. */
  sent: () => void;
  onChange: (listener: () => void) => void;
  /** Hears a pick made on this page. */
  onPick: (listener: () => void) => void;
}

declare global {
  interface Window {
    arbeternTheme: ThemeStore;
  }
}

/** The theme the page is drawn in; theme-boot.js made it before the first paint. */
export const theme = window.arbeternTheme;

export const THEME_NAMES: Record<ThemeName, string> = { petrol: 'Petrol', chalk: 'Chalk', workwear: 'Workwear', copper: 'Copper', canary: 'Canary', house: 'House' };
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
