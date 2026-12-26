The sheet holds a form, or a longer text to read, over the page.

- It stands at the right with a 1.5 px line in `ink` at its edge, and the page behind it is dimmed. It has no shadow.
- The first field takes the focus. When the sheet closes, the focus goes back to what opened it.
- Escape and the close button close it. A press outside closes only a sheet that has nothing to save.
- A save that fails keeps the sheet open, with the reason beside the buttons.
- The button that saves says what it does: "Create workflow".

You provide the title, the fields and what saving does: `openSheet` from `ui/js/lib/sheet.ts`.
