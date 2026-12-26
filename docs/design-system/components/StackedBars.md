Stacked bars show parts that add up, over time.

- The parts take the series colours in their order, each with its `slot`.
- A 2 px gap keeps the parts apart, so that they do not rely on colour alone.
- A legend names the parts.

You provide the label, the x values and the series: `plot({ kind: 'bars', stacked: true, … })` from `ui/js/parts/figures.ts`.
