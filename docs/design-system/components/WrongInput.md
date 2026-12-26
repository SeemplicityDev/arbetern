A wrong value is explained under its field, with an example of a right one.

- The field takes a `failure` border and `aria-invalid="true"`, and points at the reason with `aria-describedby`.
- The reason says what the console could not read and how to write it: "Write it like “Mondays 07:00”."

You provide the reason as the field's `error`: `textField` from `ui/js/parts/fields.ts`.
