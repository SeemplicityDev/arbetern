Line icons on a 24 px grid with one line weight and round ends.

- An icon takes the colour of the text beside it (`currentColor`). It is 18 px beside text and in the menu.
- An icon stands for a place or an action, and has a word next to it. Alone it needs a label: pass `label`.
- `bold` and `heavy` thicken the line for small sizes, such as the plus in a button and a tick.

You provide the name: `icon(name, { size, weight, label })` from `ui/js/parts/icons.ts`. The files under Assets are the same drawings with the text colour written in, for places that cannot run the template.
