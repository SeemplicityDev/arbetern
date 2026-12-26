A form has a label above each field, a hint under it, and the reason under a value that was not accepted.

- Two short fields can share a row.
- Code, IDs and paths are typed in the `code` family.
- A checkbox has its label beside it. One that cannot be changed is dimmed.
- A wrong value keeps what was typed, takes a `failure` border and gets the reason under it: WrongInput.

You provide each field's name, label and value: `textField`, `textArea`, `selectField` and `checkField` from `ui/js/parts/fields.ts`. `formValues` from the same file reads what a form holds when it is saved.
