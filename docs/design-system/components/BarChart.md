Bars show one number for each day.

- A lone series is given the theme's own bar colours, `bar` and `bar-now`, not a series colour: `tone: 'now'`, and `tone: 'quiet'` for the columns before today.
- The axis starts at zero.
- "Table" shows the same numbers as rows.

You provide the label, the x values, the series with their tone and how a number is written: `plot({ kind: 'bars', format, … })` from `ui/js/parts/figures.ts`.
