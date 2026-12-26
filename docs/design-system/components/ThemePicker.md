The theme picker sits in the profile menu, where each person picks a theme and light, dark or System for themselves.

- A pick applies at once and for that person only. The server keeps it, so it follows them to every browser and to the desktop app.
- System follows the computer's setting.
- Design guide, under the modes, opens the guide that is served beside the console at `/ui/design/`. In this preview it leads nowhere.
- The picker here is drawn by the console's own template and works: it changes this preview. The theme switch of this page stays as it was.

You provide nothing: `themePicker()` in `ui/js/shell/menu.ts` draws it, and the console puts it into its profile menu. A drawing that needs a colour's value reads it with `colour(token)` from `ui/js/theme.ts`, and draws again when `theme.onChange` says that the pick changed.
