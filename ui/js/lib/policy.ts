import type { AccessPolicy, AccessRule } from '../api.gen.js';
import { keysOf, own } from '../data.js';

export const EVERYONE = '*';

const GROUP_RE = /^S[A-Z0-9]{2,}$/;
const USER_RE = /^[UW][A-Z0-9]{2,}$/;
const DOMAIN_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/;
const LOCAL_RE = /^[^\s@*]+$/;
const SERVICE_RE = /^[a-z0-9][a-z0-9._:/-]{0,126}$/;
export const SERVICE_PREFIX = 'svc:';

const asciiLower = (s: string) => s.replace(/[A-Z]/g, c => c.toLowerCase());

function lastSegment(url: string) {
  try {
    return new URL(url).pathname.split('/').filter(Boolean).pop() || '';
  } catch (e) {
    return '';
  }
}

function guessKind(value: string) {
  if (value.startsWith('@')) return 'domain';
  if (value.includes('@')) return 'email';
  if (/^S[A-Z0-9]{2,}$/i.test(value)) return 'group';
  if (/^[UW][A-Z0-9]{2,}$/i.test(value)) return 'user';
  return value.includes('.') ? 'domain' : '';
}

/** The subject one typed line names: an email address, a domain, a Slack group or user id, or a Slack link to one; throws when it is none. */
export function subjectOf(text: unknown) {
  const raw = String(text || '').trim();
  if (raw === EVERYONE) return EVERYONE;
  const prefixed = /^(group|user|email|domain):(.*)$/i.exec(raw);
  const value = prefixed ? (prefixed[2] ?? '').trim() : /^https?:\/\//i.test(raw) ? lastSegment(raw) : raw;
  const kind = prefixed ? (prefixed[1] ?? '').toLowerCase() : guessKind(value);
  if (kind === 'group' && GROUP_RE.test(value.toUpperCase())) return 'group:' + value.toUpperCase();
  if (kind === 'user' && USER_RE.test(value.toUpperCase())) return 'user:' + value.toUpperCase();
  if (kind === 'domain' && DOMAIN_RE.test(asciiLower(value.replace(/^@/, '')))) return 'domain:' + asciiLower(value.replace(/^@/, ''));
  if (kind === 'email') {
    const [local = '', domain, extra] = asciiLower(value).split('@');
    if (extra === undefined && LOCAL_RE.test(local) && DOMAIN_RE.test(domain || '')) return 'email:' + asciiLower(value);
  }
  throw new Error(`“${raw}” is not an email address, an email domain or a Slack group or user id.`);
}

/** Why a service name would be refused, or '' when it is fine. */
export function serviceError(name: string) {
  return name.startsWith(SERVICE_PREFIX) || !SERVICE_RE.test(name)
    ? 'A service name is up to 127 lowercase letters, digits and . _ : / -, and does not start with svc:.'
    : '';
}

/** What a fact holds: true for a tick, read or write for a level, the mode of a derived check. */
export type FactValue = true | string;

/** What a policy grants, by fact key. */
export type Facts = Map<string, FactValue>;

/** One fact whose value differs between two sets; undefined means not granted. */
export interface Op {
  key: string;
  from: FactValue | undefined;
  to: FactValue | undefined;
}

const key = (...parts: string[]) => JSON.stringify(parts);

/** Keys of the single grants a policy is made of. */
export const fact = {
  use: (subject: string) => key('use', subject),
  role: (role: string, subject: string) => key('role', role, subject),
  grant: (integration: string, subject: string) => key('grant', integration, subject),
  start: (service: string, subject: string) => key('start', service, subject),
  service: (name: string) => key('service', name),
  reach: (service: string, integration: string) => key('reach', service, integration),
  channel: (service: string, channel: string) => key('channel', service, channel),
  confirm: (tool: string) => key('confirm', tool),
  derived: (integration: string) => key('derived', integration),
};

/** The kind and names a fact key was built from. */
export function partsOf(k: string): [kind: string, a: string, b: string] {
  const parts: unknown = JSON.parse(k);
  const [kind = '', a = '', b = ''] = Array.isArray(parts) ? parts.map(String) : [];
  return [kind, a, b];
}

const SUBJECT_AT: Readonly<Record<string, 1 | 2>> = { use: 1, role: 2, grant: 2, start: 2 };
const SERVICE_KINDS = ['service', 'reach', 'start', 'channel'];

/** The subject a fact grants something to, or '' for facts about services, tools and checks. */
export function subjectIn(k: string) {
  const p = partsOf(k);
  const at = own(SUBJECT_AT, p[0]);
  return at ? p[at] : '';
}

/** The service a fact belongs to, or ''. */
export function serviceIn(k: string) {
  const p = partsOf(k);
  return SERVICE_KINDS.includes(p[0]) ? p[1] : '';
}

const entries = <V>(o: Record<string, V> | undefined) => Object.entries<V>(o || {});

function addLevels(facts: Facts, rule: AccessRule, at: (name: string) => string) {
  for (const v of rule.read || []) if (!facts.has(at(v))) facts.set(at(v), 'read');
  for (const v of rule.write || []) facts.set(at(v), 'write');
}

/** Every grant a policy document makes; a level is 'read' or 'write', which includes read. */
export function factsOf(doc: AccessPolicy) {
  const f: Facts = new Map();
  for (const s of doc.use || []) f.set(fact.use(s), true);
  for (const [id, rule] of entries(doc.integrations)) addLevels(f, rule, s => fact.grant(id, s));
  for (const [role, list] of entries(doc.roles)) for (const s of list || []) f.set(fact.role(role, s), true);
  for (const [name, rule] of entries(doc.services)) {
    f.set(fact.service(name), true);
    addLevels(f, rule, id => fact.reach(name, id));
    for (const s of rule.trigger || []) f.set(fact.start(name, s), true);
    for (const c of rule.channels || []) f.set(fact.channel(name, c), true);
  }
  for (const tool of doc.confirm || []) f.set(fact.confirm(tool), true);
  for (const [id, mode] of entries(doc.derived)) f.set(fact.derived(id), mode);
  return f;
}

/** Subjects the facts grant anything to, in the order they first appear. */
export function subjectsOf(facts: Facts) {
  const out = new Set<string>();
  for (const k of facts.keys()) {
    const s = subjectIn(k);
    if (s) out.add(s);
  }
  return [...out];
}

export function servicesOf(facts: Facts) {
  return [...facts.keys()].map(partsOf).filter(p => p[0] === 'service').map(p => p[1]);
}

export function integrationsOf(facts: Facts) {
  const out = new Set<string>();
  for (const k of facts.keys()) {
    const p = partsOf(k);
    if (p[0] === 'grant' || p[0] === 'derived') out.add(p[1]);
    else if (p[0] === 'reach') out.add(p[2]);
  }
  return out;
}

export function dropSubject(facts: Facts, subject: string) {
  for (const k of [...facts.keys()]) if (subjectIn(k) === subject) facts.delete(k);
}

export function dropService(facts: Facts, name: string) {
  for (const k of [...facts.keys()]) if (serviceIn(k) === name) facts.delete(k);
}

/** The Slack channels a service may post in; empty means any. */
export function channelsOf(facts: Facts, service: string) {
  return [...facts.keys()].map(partsOf).filter(p => p[0] === 'channel' && p[1] === service).map(p => p[2]);
}

/** Replaces a service's Slack channels with the ids one typed line names, separated by commas or spaces. */
export function setChannels(facts: Facts, service: string, text: unknown) {
  for (const c of channelsOf(facts, service)) facts.delete(fact.channel(service, c));
  for (const c of String(text || '').toUpperCase().split(/[\s,]+/).filter(Boolean)) facts.set(fact.channel(service, c), true);
}

/** Every fact whose value differs between two sets, as {key, from, to}; undefined means not granted. */
export function diff(before: Facts, after: Facts) {
  const out: Op[] = [];
  for (const [k, v] of before) if (after.get(k) !== v) out.push({ key: k, from: v, to: after.get(k) });
  for (const [k, v] of after) if (!before.has(k)) out.push({ key: k, from: undefined, to: v });
  return out;
}

/** Applies changes made against an older policy to a newer one; a change the newer one made differently is skipped. */
export function rebase(fresh: Facts, ops: Op[]) {
  const facts: Facts = new Map(fresh);
  const skipped: Op[] = [];
  for (const op of ops) {
    const now = facts.get(op.key);
    if (now === op.to) continue;
    if (now !== op.from) { skipped.push(op); continue }
    if (op.to === undefined) facts.delete(op.key);
    else facts.set(op.key, op.to);
  }
  return { facts, skipped };
}

interface LevelLists {
  read: string[];
  write: string[];
}

interface ServiceLists extends LevelLists {
  trigger: string[];
  channels: string[];
}

/** The facts sorted into the lists a policy document is made of. */
interface Shape {
  use: string[];
  roles: Record<string, string[]>;
  grants: Record<string, LevelLists>;
  services: Record<string, ServiceLists>;
  confirm: string[];
  derived: Record<string, string>;
}

// Only read and write are ever set on a grant or a reach, so any other value is a bug and nothing is built from it.
function listAt(lists: LevelLists, level: FactValue) {
  if (level !== 'read' && level !== 'write') throw new Error('A permission holds a level that is neither read nor write.');
  return lists[level];
}

function shapeOf(facts: Facts) {
  const s: Shape = { use: [], roles: {}, grants: {}, services: {}, confirm: [], derived: {} };
  for (const name of servicesOf(facts)) s.services[name] = { read: [], write: [], trigger: [], channels: [] };
  for (const [k, v] of facts) {
    const [kind, a, b] = partsOf(k);
    switch (kind) {
      case 'use': s.use.push(a); break;
      case 'role': (s.roles[a] || (s.roles[a] = [])).push(b); break;
      case 'grant': listAt(s.grants[a] || (s.grants[a] = { read: [], write: [] }), v).push(b); break;
      case 'confirm': s.confirm.push(a); break;
      case 'derived': s.derived[a] = String(v); break;
      case 'reach': if (s.services[a]) listAt(s.services[a], v).push(b); break;
      case 'start': if (s.services[a]) s.services[a].trigger.push(b); break;
      case 'channel': if (s.services[a]) s.services[a].channels.push(b); break;
    }
  }
  return s;
}

function keepOrder(old: string[] | null | undefined, list: string[]) {
  const left = new Set(list);
  const kept = (old || []).filter(v => left.delete(v));
  return [...kept, ...left];
}

function compact<T extends object>(o: T) {
  const out: Partial<T> = {};
  for (const name of keysOf(o)) {
    const v = o[name];
    if (Array.isArray(v) ? v.length : v) out[name] = v;
  }
  return out;
}

function mapOf<Old, Now>(old: Record<string, Old> = {}, now: Record<string, Now>, touched: (name: string) => boolean, build: (old: Old | undefined, now: Now, name: string) => Old | undefined) {
  const out: Record<string, Old> = {};
  for (const name of new Set([...Object.keys(old), ...Object.keys(now)])) {
    const made = own(now, name);
    const value = !touched(name) ? old[name] : made !== undefined ? build(old[name], made, name) : undefined;
    if (value !== undefined) out[name] = value;
  }
  return Object.keys(out).length ? out : undefined;
}

const levels = (old: AccessRule = {}, now: LevelLists) => ({ read: keepOrder(old.read, now.read), write: keepOrder(old.write, now.write) });

/** The document to store: what changed is rebuilt from the facts, everything else is kept exactly as it was loaded. */
export function docOf(base: AccessPolicy, facts: Facts) {
  const changed = diff(factsOf(base), facts).map(op => partsOf(op.key));
  const touched = (kinds: string[], name?: string) => changed.some(p => kinds.includes(p[0]) && (name === undefined || p[1] === name));
  const now = shapeOf(facts);
  return compact({
    use: touched(['use']) ? keepOrder(base.use, now.use) : base.use,
    integrations: mapOf(base.integrations, now.grants, id => touched(['grant'], id), (old, g) => compact(levels(old, g))),
    confirm: touched(['confirm']) ? keepOrder(base.confirm, now.confirm) : base.confirm,
    roles: mapOf(base.roles, now.roles, role => touched(['role'], role), keepOrder),
    services: mapOf(base.services, now.services, name => touched(SERVICE_KINDS, name), (old = {}, s, name) => compact({
      ...old,
      ...(touched(['reach'], name) ? levels(old, s) : { read: old.read, write: old.write }),
      channels: touched(['channel'], name) ? keepOrder(old.channels, s.channels) : old.channels,
      trigger: touched(['start'], name) ? keepOrder(old.trigger, s.trigger) : old.trigger,
    })),
    derived: mapOf(base.derived, now.derived, id => touched(['derived'], id), (_old, mode) => mode),
  });
}
