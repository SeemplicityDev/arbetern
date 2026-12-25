# Console design

The console has one layout, five themes that each person chooses from, and a fixed set of parts. All of it is in this repository as plain stylesheets and TypeScript modules, with no build step. Every page of the console is built from these parts, and a guide draws each part from the same files. Open the guide to see the design, to check a change in every theme, or to copy the markup of a part.

![The Overview page in the Petrol theme](../assets/design-overview.png)

## Open the guide

| Where | How |
|---|---|
| A deployment | `https://<console address>/ui/design/`, behind the same sign-in as the console |
| A checkout | `go run . design`, then `http://127.0.0.1:8790/ui/design/`. It serves the console's files without the API and needs no configuration. `go run . design 127.0.0.1:9000` picks another address |

From a checkout, a changed stylesheet or page shows on the next load. A changed `.ts` module shows after the command is started again, because the types are removed once, at the start.

The guide has a section for each of these: layout, themes, colours, type, status marks, icons, buttons, fields, states and messages, charts, and the rules. Its samples hold made-up data. On a deployment its menu also opens the console's own Overview, Sessions and Workflows pages.

The theme switch at the bottom of the guide's menu repaints the whole guide, so every part can be checked in every theme, light and dark. The guide and the console share the pick.

![The design guide](../assets/design-guide.png)

## Layout

Three columns, built for windows 1,024 px wide and up. There is no phone layout.

| Part | What it holds |
|---|---|
| Menu | Every page, **Ask or find**, and the profile button with the theme picker. It is 232 px wide and stays in view while the page scrolls. In a window under 780 px high its rows sit closer, so every page still fits. |
| Page | What you work on. It never gets narrower than 560 px. |
| Pane | Details of what you picked, or what comes next. It is 328 to 460 px wide. In a window narrower than 1,120 px it moves below the page, and on a list such as Workflows it takes the page's place, with a button back to the list. |
| Sheet | Opens at the right, over the page, for a form or for a long text. It closes when you move to another page. |
| Ask or find | Opens from the menu over the page, also with ⌘K or Ctrl K. It starts a session, or jumps to a session, pull request, workflow or page. |

![The Workflows page in the Chalk theme, with the picked workflow in the pane](../assets/design-workflows.png)

## Themes

Five themes are built in. Each person picks one in the profile menu, together with Light, Dark or System, which follows the computer. Petrol is the default. The pick is kept in the browser.

| Theme | Menu | Signal colour |
|---|---|---|
| Petrol | Dark teal | Yellow |
| Chalk | Pale grey | Orange |
| Workwear | Navy | Yellow |
| Copper | Dark brown | Turquoise |
| Canary | Pale yellow | Blue |

![The Overview page in each theme, light and dark](../assets/design-themes.png)

A theme sets 23 colours for light and 23 for dark, and nothing else. Sizes, spacing, type and shapes are the same in all of them. A page names its theme and mode on the root element:

```html
<html data-theme="petrol" data-mode="dark">
```

![A session in the Petrol theme, dark](../assets/design-session.png)

To add a theme, add two blocks to `ui/css/tokens.css` with the same 23 names, and one row to the picker. The Colours table in the guide reads the values from the stylesheet as you look at it and works out the contrast of each text and border colour against every surface it sits on. A colour that falls short is marked "below" there. Text needs 4.5 to 1; borders, the focus ring and today's chart column need 3 to 1.

## Files

| File | What is in it |
|---|---|
| `ui/index.html` | The one document the server answers every console address with. It loads the stylesheets and `js/main.js`, which the server makes from `ui/js/main.ts` |
| `ui/css/tokens.css` | The typefaces, the sizes and the colours of every theme |
| `ui/css/base.css` | Text, status marks, buttons, fields, tables and messages |
| `ui/css/shell.css` | The menu, the profile menu with the theme picker, Ask or find, the page and the pane |
| `ui/css/parts.css` | What pages share: tabs, tables you pick from, the sheet's form, the question asked in place |
| `ui/css/chart.css` | Charts and the small figures |
| `ui/css/<page>.css` | What only that page needs, such as `overview.css` or `session.css` |
| `ui/js/` | The console's modules; [How a page is built](#how-a-page-is-built) names its folders |
| `ui/design/index.html` | The guide |
| `ui/design/guide.css`, `ui/design/*.ts` | Used by the guide only: its own layout, the made-up data of the samples, and the theme switch |
| `ui/vendor/fonts/` | Atkinson Hyperlegible Next and Mono, served by the console itself |
| `tsconfig.json` | The rules of the type check for `ui/js/` and `ui/design/` |

Everything under `ui/` is embedded in the server binary and served under `/ui/`, which is how the guide reaches a deployment. The server adds a version to each stylesheet and module address in `ui/index.html`, so a browser never mixes files of two releases.

## Rules

The guide lists them all under **Rules**. These decide most reviews:

- Surfaces and lines give depth. No shadows, glows, gradients or blur.
- The signal colour means one thing: arbetern waits for a person's answer. Nothing else uses it.
- A status is a shape and a word, never colour alone. Done stays grey, and only exceptions get colour.
- A button says what it does, such as "Run now" or "Delete workflow". Text is in sentence case.
- An error says what happened, what still works and what to do next.
- People are shown by name, times are in UTC, and a question shows its deadline.
- Every control works with the keyboard and shows a ring when it has the focus.
- Nothing moves for people whose computer asks for reduced motion.

## How a page is built

The console is written in TypeScript and has no build step. When the server starts, it removes the types from every module and serves the JavaScript that is left under the module's name with `.js`; a browser is never sent a `.ts` file. A module the server cannot read stops it from starting. An import therefore names the file the browser asks for, such as `./api.js`, and an editor finds `api.ts` behind it. Two small libraries are kept in the repository: [lit-html](https://lit.dev/docs/libraries/standalone-templates/) draws the templates and [uPlot](https://github.com/leeoniya/uPlot) draws the charts.

| Folder or file | What is in it |
|---|---|
| `ui/js/main.ts`, `router.ts` | The start of the console, and the list of pages with their addresses |
| `ui/js/pages/` | One module for each page |
| `ui/js/parts/` | Templates that pages share: page head, tables, fields, states, status marks, people, figures, the question asked in place |
| `ui/js/elements/` | Custom elements that keep themselves up to date: `arb-person`, `arb-time`, `arb-plot` |
| `ui/js/lib/` | Logic without a page of its own: the sheet, toasts, the transcript of a session, schedules, charts, Markdown, the access policy |
| `ui/js/shell/` | The menu, the profile menu and Ask or find |
| `ui/js/api.ts`, `cache.ts`, `state.ts`, `format.ts`, `view.ts` | Requests, what the browser keeps of their answers, who is signed in, how numbers and times are written, and the template functions |
| `ui/js/api.gen.ts` | The API's operations and records as types, written by `go generate .` from the server's Go types. Never edited by hand |
| `ui/js/dom.ts`, `data.ts` | The checked ways to reach an element, a field's value, or a value of a shape the types cannot know |
| `ui/js/vendor/` | lit-html and uPlot, with a note on their versions |

### The shape of a page

A page module exports `{ mount(ctx) }` and nothing else. `ui/js/pages/workflows.ts` is the one to copy from. It follows this shape, and so does every other page:

1. The module declares `State`, what the page holds, and `Handlers`, what a person can do on it. `mount` makes one state object and a `draw()` that calls `ctx.render` with the whole page.
2. Views are plain functions from the state to a template, `(s: State, on: Handlers)`. They read, and never fetch or change anything.
3. Handlers live in one object, `const on: Handlers`. A handler changes the state or calls the API, then calls `draw()`.
4. Data comes through `api.swr`, which shows what the browser already holds and then the fresh answer.
5. After every `await`, a handler checks `ctx.alive()`, because the person may have left the page.
6. Timers come from `ctx.every` and `ctx.later`, which stop when the page is left.

`ctx` also carries what the address names (`params`, `query`), `title`, `go` to open another address, `onRoute` for a move between two addresses of the same page, such as its tabs, and `show` to pick the list or the pane in a narrow window. `PageContext` in `ui/js/router.ts` describes each of them.

### Where a module goes

| What it is | Where it lives |
|---|---|
| A page | `ui/js/pages/<page>.ts` |
| What only one family of pages uses, such as the Projects list and a project's own page | `ui/js/pages/<page>/`: `model.ts` reads the API's records, `form.ts` holds the form, and the other modules hold views |
| A view that two families use | `ui/js/parts/` |
| Logic that two families use | `ui/js/lib/` |

To add a page, write its module, add it to `PAGES` and its address to `ROUTES` in `ui/js/router.ts`, and add the address to `uiPages` in `main.go`, so the server answers it with `ui/index.html`. Styles of its own go into `ui/css/<page>.css`, which `ui/index.html` has to load.

### Types

The server describes every endpoint from its own Go types, and `go generate .` writes those into `ui/js/api.gen.ts`. The console takes every record of the API from that file. A field that changes in Go then fails the console's type check until the page that reads it has changed too.

- Run `go generate .` after a change to a Go type that the API reads or answers with, or to an operation in an `APIOps` list, and commit `ui/js/api.gen.ts` with it. `go run . api-types -check ui/js/api.gen.ts` fails when that file is out of date, and the `api-types` pre-commit hook runs it on every commit that changes a Go file. Never declare an API record by hand: import it, as in `import type { WorkflowsWorkflow } from '../api.gen.js'`.
- Call the API through `ui/js/api.ts`. `api.get('/api/me')` and `api.patch(to('/api/workflows/{label}/{id}', w), changes)` check the path, the parts it names, the query and the body against the server's operations, and give the answer its Go type. `to()` fills in the parts and escapes them. An address put together from strings is refused.
- When a page needs a field, a query or a body that the generated type lacks, read the handler. Some handlers write their answer as a map, and the types in `apidocs.go` and in each package's `apidoc.go` only describe it. If the handler does send or read the field, correct that declaration and run `go generate .`. If it does not, the page was wrong.
- A table with one entry for each value the server names is a `Record` over the generated type, such as `Record<SessionsState, string>`. A new constant in Go then fails the check until the table has a word for it.
- No `any`, no cast with `as` or `<T>`, no `!` and no comment that silences the check. `as const` is fine. A value from outside the types is `unknown` until it is narrowed with `typeof`, `instanceof` or one of the helpers below: parsed JSON, storage, a caught error, the target of an event.
- JSON that the server sent outside an operation's answer, such as a frame of a live stream or the body of a refusal, takes its Go type through `api.fromServer<T>()`. So does an answer that the API describes only as an object, such as the OpenAPI document, which the API page reads into a type of its own. That is the one place where the console trusts a shape it cannot check, so read the Go that writes the value first, and declare a frame in `apidocs.go` as the stream's answer.
- Only syntax that can be removed without changing what runs: no `enum`, no `namespace`, no constructor parameter properties. `import type` brings in a type.

| Need | Use |
|---|---|
| An element of the document, an element a form's own markup holds, the form of a submit event | `byId`, `find`, `formOf` in `dom.ts`. Each checks the kind of the element |
| What a field or a checkbox holds, from its event | `valueOf`, `checkedOf` in `dom.ts` |
| A field of a form that was saved | `textOf`, `tickOf` in `parts/fields.ts` |
| A look-up by a key that came from the server or from a person | `own(table, key)` in `data.ts` |
| The keys of a table the console wrote out itself | `keysOf` in `data.ts` |
| Whether parsed JSON is an object with named fields | `isRecord` in `data.ts` |
| Whether the API gave a real moment, and that moment as a number to sort by | `hasTime`, `millisOf` in `format.ts` |

The desktop app's three scripts stay JavaScript, because the app compiles them in as they are written: `desktop/shell/src/bridge.js`, `desktop/shell/src/smoke.js` and `desktop/shell/local/connect.js`. `desktop/shell/jsconfig.json` checks them as strictly as the console, from types written in JSDoc. `bridge.js` has to give what `DesktopBridge` in `ui/js/lib/desktop.ts` declares, so a change to the bridge on one side fails the check on the other.

### Parts to reach for

| Need | Part |
|---|---|
| Page head, section head, a list of facts, tabs | `pageHead`, `sectionHead`, `facts`, `tabs` in `parts/layout.ts` |
| A button that opens and closes a part of the page | `fold` in `parts/layout.ts` |
| A table, with sorting or with a row to pick | `table`, `pickTable` in `parts/table.ts` |
| Form fields, and the fields a person changed | `textField`, `select`, `checkField`, `changedFields` in `parts/fields.ts` |
| A form | `openSheet` in `lib/sheet.ts` |
| A question before a step that cannot be undone | `confirmer` in `parts/confirm.ts`; in a table, the row's `across` |
| The box that starts a session | `asker` in `parts/ask.ts` |
| A status | `status`, `statusBlock` in `parts/marks.ts` |
| A person, a group of people, a moment | `person`, `faces`, `ago` in `parts/people.ts` |
| Loading, empty, failed and no-match states | `parts/states.ts` |
| What an action did | `toast`, `act` in `lib/toast.ts` |
| A chart or a small figure | `plot`, `splitBar`, `rankBars`, `spark` in `parts/figures.ts` |

These rules keep the pages alike:

- Text from the server goes into a template as a value, which escapes it. `trusted()` is only for markup the console made itself, such as rendered Markdown.
- The `Content-Security-Policy` allows no `style` attributes and no inline scripts. A size that comes from data is set as a class, an SVG attribute or a `.style` property.
- A form opens in the sheet at the right and sends only the fields that changed. A step that cannot be undone is asked about where its button was. What an action did is told in a toast.
- A write that waits for a person's approval shows the server's description of it whole, never shortened.
- A page's own styles are in `ui/css/<page>.css`, and each selector starts with `[data-page="<page>"]`. A sheet opened with `page: '<page>'` gets the same styles.
- Text that has to keep its line breaks, such as a prompt or a tool's output, takes the class `as-written`.
- A vendor's logo keeps its own colours. Everything else takes its colours from the theme.

### Charts

`plot(spec)` draws lines over time or bars, with a legend, a readout under the pointer or the arrow keys, and a table of the same numbers. `splitBar`, `rankBars` and `spark` draw the small figures.

- One series takes the theme's own ink. Several take the eight series colours in `tokens.css`, in their order. Those eight are the same in every theme, with one set for light and one for dark.
- A series keeps its colour when a filter removes its neighbours. There is no ninth colour: the smallest series turn grey.
- One axis for the numbers. Two measures of different size get two charts.
- The order of the eight colours keeps neighbours apart for colour-blind readers. Check a change to them with a palette validator before it ships.
- Words and numbers are never drawn in a series colour.

### Check a page

Before a page is done:

- Look at it in the five themes, light and dark, at window widths from 1,024 to 1,920 px.
- Use it once with the keyboard alone.
- Look at its loading, empty and failed states, not only at the full one.
- Keep the type check at no findings. An editor that reads `tsconfig.json`, such as VS Code, shows the findings as you type. `npx -p typescript tsc -p tsconfig.json` lists them all, and `npx -p typescript tsc -p desktop/shell/jsconfig.json` lists those of the desktop app's scripts. The pre-commit hooks `console-types` and `desktop-types` run the two checks on a commit that changes a module, a desktop script or their settings. They need `node` on the `PATH`, and the `api-types` hook needs `go`; pre-commit keeps the compiler in its own cache, so the repository itself installs nothing.

## Still open

These need a change on the server, so the console works around them today:

- The theme pick is kept in the browser. A pick that follows the person to another browser needs a setting kept on the server.
- The questions that wait for a person are gathered by asking that person's six newest open sessions one by one. One list of them would make the count on the Overview exact.
- The API does not say until when a question can be answered. The console adds the gateway's 10 minutes to the time the question was asked.
- The list of workflows carries each workflow's last run only, so the strip of recent runs is drawn in the pane and not in the list.
- The list of projects has no count of pull requests that wait for a person, so only a project's own page says so.
