Lines show several numbers over time.

- One axis for the numbers. Two measures of different size get two charts.
- A series keeps its colour wherever it is drawn: give each one its `slot`, 1 to 8, and a filter never repaints the ones that stay.
- With two or more series a legend names them. "Table" shows the same numbers as rows, and with the keyboard the arrow keys read out one point after another.
- Days and times on the axis are in UTC.

You provide the label, the x values and the series: `plot({ kind: 'line', … })` from `ui/js/parts/figures.ts`.
