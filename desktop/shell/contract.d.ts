import type { BridgeFrame } from '../../ui/js/lib/desktop.js';

/** A saved connection; src/commands.rs writes it. */
export interface Saved {
  host: string;
  label: string;
  person: string;
  email: string;
  current: boolean;
}

/** What the app asks the connect window to show next; src/hub.rs writes it. */
export interface Offer {
  kind: 'link' | 'unreachable' | 'signed_out' | 'failure';
  host: string;
  title: string;
  detail: string;
}

export interface ConnectState {
  version: string;
  connections: Saved[];
  offer: Offer | null;
}

export interface Checked {
  host: string;
  name: string;
  signed_in: boolean;
}

export interface Reason {
  title: string;
  detail?: string;
}

/** Why a command did not happen; src/conn.rs writes it, and the window makes its own with kind "error". */
export interface Failure extends Reason {
  kind: 'cancelled' | 'error' | 'invalid' | 'refused' | 'signed_out' | 'timed_out' | 'too_old' | 'unreachable';
  host?: string;
}

/** The commands the connect window may call; build.rs lists them and src/commands.rs holds them. */
export interface Commands {
  connect_state: { args: Record<string, never>; answer: ConnectState };
  check_host: { args: { address: string }; answer: Checked };
  sign_in: { args: { host: string }; answer: null };
  cancel_sign_in: { args: Record<string, never>; answer: null };
  open_connection: { args: { host: string }; answer: null };
  forget_connection: { args: { host: string }; answer: null };
}

export interface TauriInternals {
  invoke<C extends keyof Commands>(command: C, args: Commands[C]['args']): Promise<Commands[C]['answer']>;
  invoke(command: string, args: Record<string, unknown>): Promise<unknown>;
}

export interface View {
  screen: 'address' | 'waiting' | 'unreachable';
  address: string;
  note: Reason | null;
  failure: Failure | null;
  checked: Checked | null;
  busy: boolean;
  connections: Saved[];
  version: string;
}

export type Listeners = Record<string, (event: Event) => unknown>;
export type Attrs = Record<string, string | boolean | Listeners | null | undefined>;
export type Child = Node | string | false | null | undefined;

/** What the app calls in a console window; src/bridge.js makes it. */
export interface AppCalls {
  emit: (topic: string, frame: BridgeFrame) => void;
  navigate: (path: unknown) => void;
  ask: () => void;
}

declare global {
  interface Window {
    __arbeternDesktop?: Readonly<AppCalls>;
    __arbeternSmoke?: boolean;
    __arbeternSmokeInline?: boolean;
    __TAURI_INTERNALS__?: TauriInternals;
    __TAURI__?: unknown;
    __connect?: { refresh: () => Promise<void> };
  }
}
