A text field has a label above it and, when something is wrong, the reason below it.

- The border is `edge`. The keyboard's place is the `focus` ring. A wrong value takes a `failure` border and `aria-invalid="true"`.
- A field that is off says why in its value or beside it, such as "Kept in git".
- A placeholder is an example or a hint, never the label.

You provide the label, the value and what a change does: `textField`, `textArea` and `checkField` from `ui/js/parts/fields.ts`. A form sends only the fields a person changed: `changedFields`.
