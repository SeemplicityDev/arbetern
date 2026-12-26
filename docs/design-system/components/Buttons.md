Three kinds of button: the main one, the second one and delete.

- One main button (`button primary`) for each page or pane. It takes `action` and `action-ink`. Every other button is the second kind, with an `edge` border.
- A delete button (`button danger`) is asked about again, in place, before anything goes: see ConfirmDelete.
- A button says what it does: "Run now", "Delete workflow". While it works it says so ("Starting") and takes `aria-busy="true"`, which shows the turning mark.
- The keyboard's place is a 2 px `focus` ring, 2 px away from the button.

You provide the words and what a click does. The classes are `button`, with `primary` or `danger`, and `small` or `quiet` where a row needs a lighter one.
