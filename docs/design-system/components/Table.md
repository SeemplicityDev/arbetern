A table holds facts to read, one thing in each row.

- Headings are `dim`. The cell that names the row is heavier. Numbers stand to the right, with figures of equal width.
- A heading that sorts is a button. A press sorts by its column from the lowest, a second press turns the order round, and an arrow shows that the column sorts the table.
- A foot row carries the totals, under a 1.5 px line in `ink`.
- One thing about a row, such as the question before a delete, can take the place of the row's other cells.

You provide the columns, the rows and a label: `table` from `ui/js/parts/table.ts`. `nextSort` and `sortRows` from the same file keep the order.
