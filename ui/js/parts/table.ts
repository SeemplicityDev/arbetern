import { html, nothing, repeat } from '../view.js';
import { icon } from './icons.js';

export interface Column<T> {
  /** The column's heading. */
  name: string;
  cell: (row: T) => unknown;
  /** A CSS width such as 30% or 120px; columns without one share what is left. */
  width?: string;
  /** Right-aligned figures. */
  num?: boolean;
  /** The cell that names the row. */
  head?: boolean;
  /** The key this column sorts by; without it the heading is plain text. */
  sort?: string;
  /** Names the column for a screen reader only. */
  quiet?: boolean;
}

export interface Sort {
  key: string;
  down: boolean;
}

/** Columns as a page lists them; one left out by a condition is skipped. */
type Columns<T> = (Column<T> | false | null | undefined)[];

/** The sort after a heading is pressed: a new column starts ascending, the same one turns round. */
export const nextSort = (sort: Sort | null, key: string): Sort => ({ key, down: sort && sort.key === key ? !sort.down : false });

/** Rows in the order a sort asks for; values maps a sort key to what it compares. */
export function sortRows<T>(rows: T[], sort: Sort | null, values: Record<string, (row: T) => string | number>) {
  const value = sort && values[sort.key];
  if (!sort || !value) return rows;
  const out = rows.slice().sort((a, b) => {
    const x = value(a), y = value(b);
    return typeof x === 'number' && typeof y === 'number' ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true, sensitivity: 'base' });
  });
  return sort.down ? out.reverse() : out;
}

function heading<T>(column: Column<T>, sort: Sort | null, onSort?: (key: string) => void) {
  const cls = column.num ? 'num' : nothing;
  if (column.quiet) return html`<th scope="col"><span class="visually-hidden">${column.name}</span></th>`;
  const key = column.sort;
  if (!key || !onSort) return html`<th scope="col" class=${cls}><span class="column-name">${column.name}</span></th>`;
  const on = sort && sort.key === key;
  return html`<th scope="col" class=${cls} aria-sort=${on ? (sort.down ? 'descending' : 'ascending') : 'none'}>
    <button type="button" class="sort" @click=${() => onSort(key)}>${column.name}${on ? icon(sort.down ? 'up' : 'down', { size: 14, weight: 'bold' }) : nothing}</button>
  </th>`;
}

const cols = <T>(columns: Column<T>[]) => html`<colgroup>${columns.map(c => html`<col .style=${c.width ? `width: ${c.width}` : ''}>`)}</colgroup>`;

function cell<T>(column: Column<T>, row: T) {
  const cls = column.num ? 'num' : nothing;
  return column.head ? html`<th scope="row" class=${cls}>${column.cell(row)}</th>` : html`<td class=${cls}>${column.cell(row)}</td>`;
}

/** A table of facts to read. across puts one thing, such as a question about a row, over every column after the row's first. */
export function table<T>({ columns, rows, label, key, sort = null, onSort, foot, across }: {
    columns: Columns<T>; rows: T[]; label: string; key?: (row: T, index: number) => unknown; sort?: Sort | null; onSort?: (key: string) => void;
    foot?: unknown; across?: (row: T) => unknown;
  }) {
  const shown = columns.filter(c => !!c);
  const [first] = shown;
  const line = (row: T) => {
    const over = across ? across(row) : nothing;
    return over === nothing || !first
      ? html`<tr>${shown.map(c => cell(c, row))}</tr>`
      : html`<tr class="asking">${cell(first, row)}<td colspan=${shown.length - 1}>${over}</td></tr>`;
  };
  return html`<table class="table" aria-label=${label}>
    ${cols(shown)}
    <thead><tr>${shown.map(c => heading(c, sort, onSort))}</tr></thead>
    <tbody>${repeat(rows, key || ((_row, i) => i), line)}</tbody>
    ${foot ? html`<tfoot>${foot}</tfoot>` : nothing}
  </table>`;
}

/** A list to pick from, next to a pane that shows the picked row. The first column names the row and carries the button. */
export function pickTable<T>({ columns, rows, label, key, name, note, picked, onPick, sort = null, onSort }: {
    columns: Columns<T>; rows: T[]; label: string; key: (row: T) => unknown; name: (row: T) => unknown; note?: (row: T) => unknown;
    picked: unknown; onPick: (row: T) => void; sort?: Sort | null; onSort?: (key: string) => void;
  }) {
  const shown = columns.filter(c => !!c);
  const pick = (event: Event, row: T) => {
    if (event.target instanceof Element && event.target.closest('a, button:not(.pick), input, select, label')) return;
    onPick(row);
  };
  return html`<div class="table-bleed"><table class="pick-table" aria-label=${label}>
    ${cols(shown)}
    <thead><tr>${shown.map(c => heading(c, sort, onSort))}</tr></thead>
    <tbody>${repeat(rows, key, row => {
      const on = key(row) === picked;
      return html`<tr class=${on ? 'picked' : nothing} @click=${(e: Event) => pick(e, row)}>${shown.map((c, i) => (i === 0
        ? html`<th scope="row"><button type="button" class="pick" aria-pressed=${on ? 'true' : 'false'}>${name(row)}</button>${note ? html`<div class="dim small">${note(row)}</div>` : nothing}</th>`
        : html`<td class=${c.num ? 'small num' : 'small'}>${c.cell(row)}</td>`))}</tr>`;
    })}</tbody>
  </table></div>`;
}
