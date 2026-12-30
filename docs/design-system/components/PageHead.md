The page head starts every page: its name, one line about it and the page's main buttons.

- The name is the page's only `type-page` title. The line under it is `dim`.
- The buttons sit at the end of the head and move under the text in a narrow page. One of them is the main button.
- A page that is reached from a list has a way back above its name, with the back icon and "All" before the list's name, such as "All workflows".
- A section head rules off each section with a 1.5 px line in `ink`. It can carry a short note beside the title, and a link or a control at its end.

You provide the title, the note, the buttons and where the way back leads: `pageHead` and `sectionHead` from `ui/js/parts/layout.ts`.
