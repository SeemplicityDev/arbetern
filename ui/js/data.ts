/** What a table holds under a key that came from outside the console: its own entry, never one it inherits. */
export function own<V>(table: Readonly<Record<string, V>>, key: string | null | undefined): V | undefined {
  return key != null && Object.hasOwn(table, key) ? table[key] : undefined;
}

/** The keys of a table the console's own code wrote out in full, as its type names them. */
export function keysOf<T extends object>(table: T) {
  return Object.keys(table) as (keyof T & string)[];
}

/** Whether a value read from JSON or from storage is an object with named fields. */
export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}
