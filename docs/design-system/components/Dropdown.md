One part for every choice from a list.

- A dropdown is as wide as its longest choice and keeps that width, so a row of filters does not jump.
- Its list takes the theme and marks the chosen one with a tick. It opens below the control, or above when it only fits there, and scrolls after ten choices.
- Arrow keys move through it, a letter jumps to a choice, Enter picks and Escape closes.
- A browser that cannot style the list opens its own instead.

You provide the label, the choices and the picked one: `select` in a row of filters and `selectField` in a form, both from `ui/js/parts/fields.ts`. Never write a `<select>` by hand.
