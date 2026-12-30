A pager shows a long list a page at a time and moves nothing else on the page.

- It says which rows are on screen, such as "1 to 100 of 241", and has a button to the rows before them and one to the rows after. A button that leads nowhere is off.
- A page holds 100 rows. A list that fits one page has no pager.
- Put it at the end of the list's heading and again under its last row. Where a page has several lists, such as the days of the sessions that ended, each one that needs a pager has its own.
- A press under the list brings its heading back into view, so reading goes on from the first of the new rows.
- A search or a filter shows the first page again.

You provide the rows, the page they are on, a label, the id of the list's heading and what a press does: `pageOf` and `pager` from `ui/js/parts/pager.ts`.
