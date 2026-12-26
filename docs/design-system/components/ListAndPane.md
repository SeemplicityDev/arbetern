A list to pick from stands beside the pane that shows what is picked.

- The search box and the filters sit above the list, with the count at their end: "1 of 4" while something narrows it.
- A press anywhere on a row picks it. The picked row takes `pane` and touches the pane.
- The row's first cell names it, with a `dim` line under the name. The other cells are small.
- The pane starts with the name in `type-details`, then the status, the buttons and the facts.
- When nothing matches, the list shows NoMatch. In a window narrower than 1,120 px the page shows the list or the pane, not both.

You provide the columns, the rows, the picked row's key and what a pick does: `pickTable` from `ui/js/parts/table.ts`, with `search` and `select` from `ui/js/parts/fields.ts` above it. The pane is an `aside` with the classes `pane picks`.
