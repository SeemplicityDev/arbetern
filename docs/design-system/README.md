arbetern is an engineering assistant that people reach from Slack and from its console. The console is where a team sees what arbetern works on, what it finished, what it cost, and what waits for a person. This is the design of that console: one layout, six themes that each person picks from, and a fixed set of parts.

It is a working tool for people at a desk. Keep it dense, calm and plain, and keep one colour for one thing: arbetern waits for a person's answer.

## Words

- Write in sentence case everywhere: "Run now", "Stored state", "3 things need you". No capitals for effect.
- Write the name as "arbetern", in lower case, also at the start of a sentence: "arbetern cannot read this time."
- Speak to the reader as "you", and name arbetern as the one that acts: "You had until 09:55 UTC to answer. arbetern went on without the write it asked about."
- A button says what it does: "Run now", "Delete workflow", "Start session". The button that backs out says so too: "Keep it", "Discard".
- An error says what happened, what still works and what to do next: "The server did not answer in time. Your workflows still run." It comes with a button, "Try again".
- A wrong value gets an example of a right one: "Write it like “Mondays 07:00”."
- Say who and when: "Paused by Lin Chen, 18 Dec". Show people by name, never by an ID.
- Write times in UTC, and have a schedule say so.
- A question shows the time it can be answered until: "Without an answer by 09:55 UTC, arbetern goes on without it."
- Show a write that waits for approval whole and in the server's words. Never shorten it.
- Use no emoji in the console's own words. A status is drawn as a mark.
- Fill samples with made-up data: the organisation is "acme", the people are "Dana Kim" and "Lin Chen".

## Colour

Name a colour by its token, never by a value. Every theme sets the same 23 names for light and for dark. "Themes and contrast" lists each value with the contrast it reaches.

- **Surfaces.** The menu is `frame`. What opens on it is `frame-2`: Ask or find, the profile menu, a row under the pointer. The page is `page`. The pane, a request box and a box of code are `pane`.
- **Text.** Set text in `ink` on `page` and `pane`. Set second lines and labels in `dim`. Use `link` for links and for work in progress. In the menu, set text in `frame-text` and second text in `frame-dim`.
- **Lines.** Use `line` between rows, `edge` for the border of a button or a field, and `frame-line` in the menu.
- **The main button** is `action` with `action-ink` text, and `action-hover` under the pointer. Give each page or pane one.
- **The signal.** `signal` means that arbetern waits for a person's answer. Fill the question band and the "Waiting on you" mark with it, and nothing else. Text on it is `signal-ink`. The approve button in the band is `signal-ink` with `signal-action-ink` text.
- **Failure.** Use `failure` for what failed, for what paused itself and for delete. Done stays grey, in `dim`: only exceptions get colour.
- **Focus.** The ring around what the keyboard is on is `focus`, 2 px wide and 2 px away.
- **Charts.** A lone series takes `bar`, and `bar-now` for today's column. Several series take `series-1` to `series-8`, in that order. Never make a ninth.
- **The logo's frill** is `frill` in the menu and `link` on a page.

### Themes and modes

- The themes are Petrol, Chalk, Workwear, Copper, Canary and House. Petrol is what someone who never picked sees.
- A theme changes colours and nothing else. Sizes, type and shapes are the same in all six.
- Name the theme and the mode on the root element: `<html data-theme="petrol" data-mode="light">`.
- Each colour has a second token for dark, with `-dark` at the end of its name: `ink` and `ink-dark`. With `data-mode="dark"` on the root element, `components/bundle.css` gives each name its dark value. Write `var(--ink)` and never pick a dark value by hand.

## Type

- Set everything in Atkinson Hyperlegible Next, the `ui` family. Set code, commands, IDs and file paths in Atkinson Hyperlegible Mono, the `code` family. The faces keep look-alike characters apart: 0 and O, 1, l and I.
- Give each page one title in `type-page`. Use `type-details` for the title of what is picked and of an empty page, `type-section` for a section, and `type-row` for a row, a message and a group of fields.
- Set text in `text-body`. Set what arbetern answers in a session in `text-answer`, second lines in `text-small` and `dim`, and code in `text-code`.
- Set the one number a section is about in `text-figure`.
- Align numbers in a column to the right, with figures of equal width: the class `num`.
- Use no letter-spacing except the page title's own, and no capitals for effect.

## Shape and depth

- Surfaces and lines give depth. Use no shadows, glows, gradients or blur.
- Round a band or a box with `radius-band`, a control with `radius-control` and a small mark with `radius-mark`.
- What a person picks takes the colour of the surface it opens on, and touches it: the picked page in the menu is `page`, the picked row of a list is `pane`.
- A strip above or below the page, such as the notice and the bar of unsaved changes, takes a 1.5 px line in `ink` on the side that meets the page, not a box around it.

## Layout

- Every page is a menu, a page and, where there is something to show beside it, a pane.
- The menu is `menu-width` wide, on `frame`, and stays in view while the page scrolls.
- The page never gets narrower than 560 px. The pane is 328 to 460 px wide, and in a window narrower than 1,120 px it moves below the page.
- Build for windows 1,024 px wide and up. Do not draw a phone layout.
- Open a form in the Sheet at the right, over the page. Ask about a step that cannot be undone where its button was: ConfirmDelete. Tell what an action did in a toast: AfterAnAction.

## Page parts

- Start every page with PageHead: its name in `type-page`, one line about it and the page's main buttons. A page reached from a list gets a way back above its name.
- Rule off each section with a section head, a 1.5 px line in `ink` under its title.
- Show the views of one page as Tabs, each with an address of its own.
- Show a list to pick from beside the pane that holds the picked row: ListAndPane. Put the search box and the filters above the list, with the count at their end.
- Use Table for facts to read, with numbers to the right. A heading that sorts is a button.
- Show a list that can run to hundreds of rows with a Pager, 100 rows at a time. It moves its own list and nothing else on the page.
- Show names and their values as Facts, and leave out a row that has no value.
- Mark a kind with Tags, never with a colour.
- A link that leaves the console says so with its icon: Links.
- Keep what is long behind a Fold, closed at first.
- Lay a form out as Form: a label above each field, a hint under it, the reason under a wrong value.
- Show People by name. An avatar holds the first letters of the name on a round ground in `dim`.

## States

- Give every list its loading, empty, failed and no-match state: Loading, FirstUse, CouldNotLoad and NoMatch.
- Where a first step would be too much, say that there is nothing in one line: NothingHere.
- A message in the page carries an icon, never a status mark: alert for what went wrong, lock for what is out of reach, clock for what waits or ran out.
- A status is a shape and a word, never colour alone: Status.
- Explain a wrong value under its field, and never lose what a person typed: WrongInput and NoCapacity.
- Every control works with the keyboard and shows the `focus` ring.

## Motion

- Almost nothing moves. The working mark and a busy button's ring turn, and that is all.
- Loading bars do not pulse. Nothing slides or fades.
- With reduced motion, the marks stand still too.

## Icons and the logo

- Use the console's own line icons, under `assets/Icons`: a 24 px grid, a 1.7 px line, round ends, no fill. Use no icon font and no emoji.
- An icon takes the colour of the text beside it, and is 18 px in text and menus.
- Put a word next to an icon. An icon that stands alone needs a label.
- The mark is the frill of a frilled lizard, drawn flat so that it holds at small sizes; the menu shows it at 30 px. Use `assets/Logo/mark.svg` on a page and `assets/Logo/mark-on-menu.svg` on the menu's colour. Set the name beside it as plain text in the `ui` family, bold.
- Keep the illustrated logo, `assets/Logo/arbetern-logo.png`, for a README, an app icon and a bot's avatar. Do not use it inside the console.
- A vendor's logo keeps its own colours. Everything else takes its colours from the theme.

## Charts

- Use one axis for the numbers. Two measures of different size get two charts.
- A series keeps its colour wherever it is drawn. A filter never repaints the series that stay.
- Name the series in a legend when there are two or more.
- Keep words and numbers in the text colours. Only the marks carry a series colour.
- Keep red for failures: a chart about failures uses `failure`.
- Offer the same numbers as a table. Write days and times on an axis in UTC.

## Build with it

- Every token is a CSS variable of the same name: `var(--ink)`, `var(--radius-band)`. Load the tokens first, then `components/bundle.css`. That stylesheet is the console's own, so the classes in a component's markup work as they are written.
- Copy a component's markup from its preview. Its guidelines name the template that draws it in the console, under `ui/js/parts/`.
- `components/bundle.js` serves the previews only: it draws the theme picker, the page parts and the chart examples with the console's own templates, and keeps the Light and Dark switch above each preview. It is not a component library.
- The pictures under `assets/Pages` show every page of the console, across the six themes, with what belongs to one page only and has no card here. The guide that is served beside the console, at `/ui/design/`, has every page itself: drawn by the page's own code from made-up answers, so it can be used.

## Not synced

This system is written from the console's code by `go run ./cmd/design-system`, so a change is made in the code and not on this page. It leaves out: spacing, which the stylesheets set in px where it is used and not as tokens, and which the guide lists under Layout as it reads them; what belongs to one page only, such as a session's steps, the files it handed over, an answer's formatted text and a dashboard's widgets, which show in the pictures under `assets/Pages` and, in use, in the guide's Pages; two parts that several pages share and whose templates read the API, so that no preview here can draw them: what arbetern remembers (`ui/js/parts/memory.ts`, on Context, a channel, a person's profile and Profile) and what is kept in git (`ui/js/parts/gitops.ts`, on workflows, dashboards, projects and skills), both of which the guide's Pages show in use; the menu with Ask or find, which the guide draws under Layout; and the status marks as files, which are drawn by `ui/js/parts/marks.ts`. The previews are the guide's own markup with the console's stylesheets. The theme picker, the page parts and the chart examples run code: the console's own templates and chart modules draw them. In the People preview the names are written out, because a preview has no directory to ask.
