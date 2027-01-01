# Console design

The console has one layout, six themes that each person chooses from, and a fixed set of parts. All of it is in this repository as plain stylesheets and TypeScript modules, with no build step. Every page of the console is built from these parts, and a guide draws each part from the same files. Open the guide to see the design, to check a change in every theme, or to copy the markup of a part.

![The Overview page in the Petrol theme](../assets/design-overview.png)

## Open the guide

| Where | How |
|---|---|
| A deployment | **Design guide** in the profile menu, under the themes, or `https://<console address>/ui/design/`. It is behind the same sign-in as the console |
| A checkout | `go run . design`, then `http://127.0.0.1:8790/ui/design/`. It serves the console's files without the API and needs no configuration. `go run . design 127.0.0.1:9000` picks another address |

The same command serves the [architecture guide](ARCHITECTURE.md) at `/ui/architecture/`, and the two guides link to each other in their menus.

From a checkout, a changed stylesheet or page shows on the next load. A changed `.ts` module shows after the command is started again, because the types are removed once, at the start.

The guide has a section for each of these: layout with the menu and the sizes, themes, colours, type, status marks, icons, buttons, fields with the dropdown, page parts, states and messages, charts, the rules, every page of the console, and how to build with it. Its samples hold made-up data. The menu, the theme picker, the page parts, the charts and the pages are drawn by the console's own templates and modules, so they work as they do there: a table sorts, a row can be picked, the sheet opens, a link leads on. The samples of buttons, fields, states and messages are markup in the guide's own page, written to match what the templates draw. On a deployment its menu also opens the console's own Overview, Sessions and Workflows pages.

The theme switch at the bottom of the guide's menu repaints the whole guide, so every part can be checked in every theme, light and dark. The guide and the console share the pick.

![The design guide](../assets/design-guide.png)

## Layout

Three columns, built for windows 1,024 px wide and up. There is no phone layout.

| Part | What it holds |
|---|---|
| Menu | Every page, **Ask or find**, and the profile button with the theme picker and the ways to the design guide and the architecture guide. It is 232 px wide and stays in view while the page scrolls. In a window under 780 px high its rows sit closer, so every page still fits. |
| Page | What you work on. It never gets narrower than 560 px. |
| Pane | Details of what you picked, or what comes next. It is 328 to 460 px wide. In a window narrower than 1,120 px it moves below the page, and on a list to pick from, such as Connections, it takes the page's place, with a button back to the list. |
| Sheet | Opens at the right, over the page, for a form or for a long text. It closes when you move to another page. |
| Ask or find | Opens from the menu over the page, also with ⌘K or Ctrl K. It starts a session, or jumps to a session, workflow, dashboard, project, skill or page. |

![A workflow's page in the Chalk theme, with its facts in the pane](../assets/design-workflow.png)

## Themes

Six themes are built in. Each person picks one in the profile menu, together with Light, Dark or System, which follows the computer. Petrol is the default. The server keeps the pick for the person, so it follows them to every browser and to the desktop app. The browser keeps a copy, so a page is drawn in the right theme from the start.

| Theme | Menu | Signal colour |
|---|---|---|
| Petrol | Dark teal | Yellow |
| Chalk | Pale grey | Orange |
| Workwear | Navy | Yellow |
| Copper | Dark brown | Turquoise |
| Canary | Pale yellow | Blue |
| House | Near black | Mint |

![The Overview page in each theme, light and dark](../assets/design-themes.png)

A theme sets 23 colours for light and 23 for dark, and nothing else. Sizes, spacing, type and shapes are the same in all of them. A page names its theme and mode on the root element:

```html
<html data-theme="petrol" data-mode="dark">
```

To add a theme, add two blocks to `ui/css/tokens.css` with the same 23 names, and one row to the picker. The Colours table in the guide reads the values from the stylesheet as you look at it and works out the contrast of each text and border colour against every surface it sits on. A colour that falls short is marked "below" there. Text needs 4.5 to 1; borders, the focus ring and today's chart column need 3 to 1.

## Pages

Every page of the console, each in one of the themes. The Overview is at the top of this file. The data is made up: these are the pages of the [guide](#pages-in-the-guide), where they can be used too.

| | |
|---|---|
| ![Sessions, in Workwear light](../assets/design-sessions.png)<br>**Sessions**, in Workwear light. What is open, what was shared with you, and what ended on each day, 100 at a time. | ![Pull requests, in Canary dark](../assets/design-pulls.png)<br>**Pull requests**, in Canary dark. The open pull requests that arbetern opened, and for whom. |
| ![Tickets, in Copper dark](../assets/design-tickets.png)<br>**Tickets**, in Copper dark. The unresolved Jira issues that are assigned to arbetern or were reported by it. | ![Workflows, in House light](../assets/design-workflows.png)<br>**Workflows**, in House light. Each workflow with how its last runs ended, when it starts and its team. |
| ![A workflow, in Chalk light](../assets/design-workflow.png)<br>**A workflow**, in Chalk light. Its status, its runs with the failed one open, and its facts in the pane. | ![Projects, in Workwear dark](../assets/design-projects.png)<br>**Projects**, in Workwear dark. Each standing goal with its sessions, its pull requests and how many were merged. |
| ![A project, in Petrol dark](../assets/design-project.png)<br>**A project**, in Petrol dark. A pull request that waits for a person, and the open tasks with their sessions and rounds. | ![A project across repositories, in Copper light](../assets/design-project-repositories.png)<br>**A project across repositories**, in Copper light. The fix of the second task needed two of them, so it has a pull request in each. |
| ![Dashboards, in Canary light](../assets/design-dashboards.png)<br>**Dashboards**, in Canary light. What each one shows, when it was refreshed and how often that happens. | ![A dashboard, in Chalk dark](../assets/design-dashboard.png)<br>**A dashboard**, in Chalk dark. The data of its sources, as charts and tables. |
| ![Skills, in House dark](../assets/design-skills.png)<br>**Skills**, in House dark. The skills stored here or kept in git and the built-in ones, and who is offered each. | ![A skill, in Petrol light](../assets/design-skill.png)<br>**A skill**, in Petrol light. Its instructions, who is offered it and what it needs. |
| ![Connections, integrations, in Workwear light](../assets/design-integrations.png)<br>**Connections, integrations**, in Workwear light. What arbetern is connected to. The pane shows the permissions of the picked one. | ![Connections, connectors, in Canary dark](../assets/design-connectors.png)<br>**Connections, connectors**, in Canary dark. The MCP servers whose tools sessions can be offered. |
| ![Subscription, in Chalk light](../assets/design-subscriptions.png)<br>**Subscription**, in Chalk light. A person’s own plan, how far its limits are used and what their sessions took from it. | ![Context, in Petrol dark](../assets/design-context.png)<br>**Context**, in Petrol dark. What arbetern remembers of the organization. |
| ![Gateway, in Petrol light](../assets/design-gateway.png)<br>**Gateway**, in Petrol light. A person's own AI clients and what they read, then how to connect one and what it can read. | ![Access, gateways, in Canary dark](../assets/design-access-gateways.png)<br>**Access, gateways**, in Canary dark. Who connected a client, when it was last used and what it reads. |
| ![A channel, in Copper light](../assets/design-channel.png)<br>**A channel**, in Copper light. What is asked in it, by whom and about which repositories. | ![A person’s profile, in House light](../assets/design-person.png)<br>**A person’s profile**, in House light. What arbetern remembers of one person. |
| ![Usage, cost, in Workwear dark](../assets/design-usage-cost.png)<br>**Usage, cost**, in Workwear dark. What the models cost, by team, entry path, person and workflow. | ![Usage, performance, in Copper dark](../assets/design-usage-performance.png)<br>**Usage, performance**, in Copper dark. How long requests take and how turns end. |
| ![Usage, Git, in Chalk light](../assets/design-usage-git.png)<br>**Usage, Git**, in Chalk light. How many of its pull requests were merged, and how fast. | ![Access, policy, in Petrol light](../assets/design-access.png)<br>**Access, policy**, in Petrol light. Who may do what, as boxes to tick. |
| ![Access, API keys, in House dark](../assets/design-access-keys.png)<br>**Access, API keys**, in House dark. The keys that scripts use. The pane shows what the picked one may do. | ![Access, devices, in Chalk dark](../assets/design-access-devices.png)<br>**Access, devices**, in Chalk dark. Every desktop app that is linked to the console. |
| ![Access, subscriptions, in House light](../assets/design-access-subscriptions.png)<br>**Access, subscriptions**, in House light. Whose AI plan is connected and how it is used. | ![Access, audit, in Canary light](../assets/design-access-audit.png)<br>**Access, audit**, in Canary light. Every tool call and every refusal of a day. |
| ![Stored state, in Copper light](../assets/design-state.png)<br>**Stored state**, in Copper light. What the bucket holds, one folder at a time. | ![Profile, in House dark](../assets/design-profile.png)<br>**Profile**, in House dark. Who arbetern takes you for, your roles and what you can reach. |
| ![What’s new, in Workwear dark](../assets/design-changelog.png)<br>**What’s new**, in Workwear dark. The latest commits to arbetern. | ![API reference, in Petrol light](../assets/design-api.png)<br>**API reference**, in Petrol light. Every endpoint, to read about and to try. |
| ![Link the desktop app, in House light](../assets/design-desktop-link.png)<br>**Link the desktop app**, in House light. The one question of the app’s first sign-in. | ![Sign in, in Chalk dark](../assets/design-sign-in.png)<br>**Sign in**, in Chalk dark. What someone sees whom the sign-in proxy did not name. |

**A session**, in Petrol dark and as tall as its page: what was asked, the steps and the answer, a write that waits for approval, and in the pane the files it handed over, who is in it, what it can reach and how it was set up.

![A session, in Petrol dark](../assets/design-session.png)

### Take the pictures again

```sh
go run ./cmd/design-pictures
```

It takes every picture of this file, the one in [ARCHITECTURE.md](ARCHITECTURE.md) and those of the [design system](#share-it-as-a-design-system), and writes them to `assets/`. It serves the console with the guide's sample answers and opens each page in the Chrome or Chromium of the computer it runs on. To take only some, name them by their files without `design-` and `.png`, as in `go run ./cmd/design-pictures sessions projects`.

The pictures are listed in `docs/design-system/catalogue.json`, in the group Pages: each with the address of its page, its theme and mode, and how much of the page shows, where `0` is all of it. Give a new one another theme than its neighbours in the table above. The clock of the pictures stands still, so a picture changes only when its page or its samples do. The command stops when a page could not be drawn, and when a page of the console has no picture.

## Files

| File | What is in it |
|---|---|
| `ui/index.html` | The one document the server answers every console address with. It loads the stylesheets and `js/main.js`, which the server makes from `ui/js/main.ts` |
| `ui/css/tokens.css` | The typefaces, the sizes and the colours of every theme |
| `ui/css/base.css` | Text, status marks, buttons, fields, tables and messages |
| `ui/css/shell.css` | The menu, the profile menu with the theme picker, Ask or find, the page and the pane |
| `ui/css/parts.css` | What pages share: tabs, tables you pick from, the sheet's form, the question asked in place |
| `ui/css/chart.css` | Charts and the small figures |
| `ui/css/<page>.css` | What only one page or one family of pages needs, such as `overview.css`, `session.css`, or `context.css` for Context, a channel and a person's profile |
| `ui/js/` | The console's modules; [How a page is built](#how-a-page-is-built) names its folders |
| `ui/design/index.html` | The guide |
| `ui/design/guide.css`, `ui/design/*.ts` | Used by the guides only. `guide.css` is their layout and `place.ts` marks the menu entry of the section in view; the architecture guide uses these two as well. `theme-picker.ts` is behind this guide's theme switch, and the other modules draw its samples: `part-samples.ts` the page parts and the theme picker, `chart-samples.ts` the charts, `shell-sample.ts` the menu and `page-samples.ts` the pages |
| `ui/architecture/` | The architecture guide; [ARCHITECTURE.md](ARCHITECTURE.md) names its files |
| `ui/design/sample-api.ts`, `ui/design/samples/` | The made-up answers the guide's pages are drawn from; [Pages in the guide](#pages-in-the-guide) has how |
| `ui/vendor/fonts/` | Atkinson Hyperlegible Next and Mono, served by the console itself |
| `tsconfig.json` | The rules of the type check for `ui/js/`, `ui/design/`, `ui/architecture/` and `docs/design-system/` |
| `docs/design-system/` | What the design system page adds to the console's own files: its brand book, the guidelines of each part and the list of what it shows |
| `cmd/design-system`, `internal/designsystem/` | The command that writes the design system's files |
| `cmd/design-pictures` | The command that takes the [pictures of the pages](#take-the-pictures-again) |

Everything under `ui/` is embedded in the server binary and served under `/ui/`, which is how the guide reaches a deployment. The server adds a version to each stylesheet and module address in `ui/index.html`, so a browser never mixes files of two releases.

## Share it as a design system

The same design can be published as a Design System artifact in Claude: one page with the brand book, every colour of every theme, the type styles, a live preview of each part with its guidelines, and the icons, the logo and pictures of pages to download. It is for people who do not run the console, and Claude reads it when it builds something that should look like arbetern.

Nothing is written by hand twice. One command writes every file of it from what the console itself loads:

```sh
go run ./cmd/design-system <new folder>
```

| It reads | It writes, under `<new folder>/project/` |
|---|---|
| `ui/css/tokens.css` | `tokens.json`, with each colour of the six themes for light and for dark, the sizes and the typefaces; `themes.md`, with every value and the contrast it reaches; `fonts/` |
| The colour table and the theme list of `ui/design/index.html` | The note on each colour and the name of each theme |
| The samples of `ui/design/index.html`, the page parts of `ui/design/part-samples.ts` and the chart examples of `ui/design/chart-samples.ts` | `components/<Name>/preview.html` |
| The stylesheets the guide loads | `components/bundle.css` |
| The console's templates and chart modules, through `docs/design-system/preview.ts` | `components/bundle.js` |
| `ui/js/parts/icons.ts` and the logo in the guide's menu | `assets/Icons/`, `assets/Logo/` |
| `docs/design-system/` | The brand book, the guidelines of each part, the notes on each group of assets and the cover |
| The [pictures](#take-the-pictures-again) in `assets/` | `assets/Pages/` |

`docs/design-system/catalogue.json` lists what the page shows, in order: each part with the sample it comes from, each text style with the rule it is read from, and the groups of assets. To add a part, add its sample to the guide, an entry to the catalogue and its guidelines as `docs/design-system/components/<Name>.md`. A sample is markup in `ui/design/index.html`, which the entry names by `id` or `labelledBy`, or it is drawn by a template: then it goes into `ui/design/part-samples.ts`, and the entry names it by `part`. A drawn sample must not load a module that calls the API, because the previews have no server to ask. That is also why the pages are not in it as previews: the design system has pictures of them, and the guide has the pages themselves. The command stops when a sample, a rule, the note on a colour or a guidelines file is missing, and it prints each colour that falls short of the contrast the guide asks of it.

The command only writes files. To publish them, ask Claude Code to publish the folder as a Design System artifact, and it answers with the link. For a later version, give Claude Code that link. It reads the artifact's `design-system.json`, runs the command with `-index <that file>`, which keeps what the page wrote into it, and publishes over the same artifact. The link is not kept in this repository.

A change made on the artifact's page is lost at the next publish. Change the code or `docs/design-system/` instead.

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
| `ui/js/main.ts`, `router.ts`, `routes.ts` | The start of the console, the moves between its pages, and the list of pages with their addresses |
| `ui/js/pages/` | One module for each page |
| `ui/js/parts/` | Templates that pages share: page head, tables, the pager of a long list, fields, states, status marks, people, figures, the question asked in place, what is remembered, what is kept in git |
| `ui/js/elements/` | Custom elements that keep themselves up to date: `arb-person`, `arb-time`, `arb-plot` |
| `ui/js/lib/` | Logic without a page of its own: the sheet, toasts, the transcript of a session, schedules, charts, Markdown, the access policy |
| `ui/js/shell/` | The menu, the profile menu and Ask or find |
| `ui/js/api.ts`, `cache.ts`, `state.ts`, `format.ts`, `view.ts` | Requests, what the browser keeps of their answers, who is signed in, how numbers and times are written, and the template functions |
| `ui/js/theme.ts`, `theme-boot.ts` | The theme a page is drawn in: the pick, and the script that applies it before the first paint |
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

To add a page, write its module, add it to `PAGES` and its address to `ROUTES` in `ui/js/routes.ts`, and add the address to `pages` in `console/console.go`, or, for an address with an id, to the handler below that list, so the server answers it with `ui/index.html`. Styles of its own go into the stylesheet of its family or into a `ui/css/<page>.css` of its own, which `ui/index.html` and `ui/design/index.html` have to load. Then add the page to the guide, as [Pages in the guide](#pages-in-the-guide) says, and [its picture](#take-the-pictures-again) to the table above.

### Types

The server describes every endpoint from its own Go types, and `go generate .` writes those into `ui/js/api.gen.ts`. The console takes every record of the API from that file. A field that changes in Go then fails the console's type check until the page that reads it has changed too.

- Run `go generate .` after a change to a Go type that the API reads or answers with, or to an operation in an `APIOps` list, and commit `ui/js/api.gen.ts` with it. The same command writes `ui/architecture/facts.gen.ts`, which changes when a default limit does ([ARCHITECTURE.md](ARCHITECTURE.md#keep-it-true)). `go run ./cmd/codegen api-types -check ui/js/api.gen.ts` fails when that file is out of date, and the `api-types` pre-commit hook runs it on every commit that changes a Go file. Never declare an API record by hand: import it, as in `import type { WorkflowsWorkflow } from '../api.gen.js'`.
- Call the API through `ui/js/api.ts`. `api.get('/api/me')` and `api.patch(to('/api/workflows/{label}/{id}', w), changes)` check the path, the parts it names, the query and the body against the server's operations, and give the answer its Go type. `to()` fills in the parts and escapes them. An address put together from strings is refused.
- When a page needs a field, a query or a body that the generated type lacks, read the handler. Some handlers write their answer as a map, and the types in `api/apidoc.go` and in each package's `apidoc.go` only describe it. If the handler does send or read the field, correct that declaration and run `go generate .`. If it does not, the page was wrong.
- A table with one entry for each value the server names is a `Record` over the generated type, such as `Record<SessionsState, string>`. A new constant in Go then fails the check until the table has a word for it.
- No `any`, no cast with `as` or `<T>`, no `!` and no comment that silences the check. `as const` is fine. A value from outside the types is `unknown` until it is narrowed with `typeof`, `instanceof` or one of the helpers below: parsed JSON, storage, a caught error, the target of an event.
- JSON that the server sent outside an operation's answer, such as a frame of a live stream or the body of a refusal, takes its Go type through `api.fromServer<T>()`. So does an answer that the API describes only as an object, such as the OpenAPI document, which the API page reads into a type of its own. That is the one place where the console trusts a shape it cannot check, so read the Go that writes the value first, and declare a frame in `api/apidoc.go` as the stream's answer.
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
| A short word for a kind, a link that leaves the console | `tag`, `outLink` in `parts/layout.ts` |
| A table, with sorting or with a row to pick | `table`, `pickTable` in `parts/table.ts` |
| A list that can run to hundreds of rows, a page at a time | `pageOf`, `pager` in `parts/pager.ts` |
| Form fields, a list's search box, and the fields a person changed | `textField`, `textArea`, `checkField`, `search`, `changedFields` in `parts/fields.ts` |
| What a list's search box finds | `finder` in `lib/search.ts` |
| A dropdown, for every choice from a list | `select` in a row of filters, `selectField` in a form, both in `parts/fields.ts` |
| A form | `openSheet` in `lib/sheet.ts` |
| A question before a step that cannot be undone | `confirmer` in `parts/confirm.ts`; in a table, the row's `across` |
| The box that starts a session | `asker` in `parts/ask.ts` |
| A status | `status`, `statusBlock` in `parts/marks.ts` |
| A person, a group of people, a moment | `person`, `faces`, `ago` in `parts/people.ts` |
| A write that waits for the person's answer, asked where they are | `questionBand` in `parts/question.ts` |
| What is kept in git: the notice on an item, where its kind is read from, what the last reading said | `managedNote`, `sourceFile`, `gitopsFacts`, `gitopsProblems` in `parts/gitops.ts` |
| A person's desktop devices | `devicesPanel` in `parts/devices.ts` |
| An icon, the logo | `icon`, `logo` in `parts/icons.ts` |
| What arbetern remembers: the summary it wrote, and the list of remembered requests | `writtenProse`, `turnsList` in `parts/memory.ts` |
| The Slack threads arbetern wrote in, a link to a Slack channel | `slackThreads`, `slackChannel` in `parts/slack.ts` |
| Loading, empty, failed and no-match states | `parts/states.ts` |
| What an action did | `toast`, `act` in `lib/toast.ts` |
| A chart or a small figure | `plot`, `splitBar`, `rankBars`, `spark` in `parts/figures.ts` |

These rules keep the pages alike:

- Text from the server goes into a template as a value, which escapes it. `trusted()` is only for markup the console made itself, such as rendered Markdown.
- The `Content-Security-Policy` allows no `style` attributes and no inline scripts. A size that comes from data is set as a class, an SVG attribute or a `.style` property.
- A choice from a list is the `select` part, never a `<select>` written by hand. The part keeps the control as wide as its longest choice and gives the open list the theme. Chrome and Edge from version 135 and Safari from 27 draw that list; any other browser opens its own.
- A list's search box searches the list the browser already holds, with `finder`, and asks the server nothing while the person types. A page names the parts of an item the search reads and how much each counts, a name most and long text least. A word of the query is found as a word, as the start of one, inside one, as initials, shortened, or mistyped by a letter or two, and the best match comes first until the person sorts by a column.
- A list that can run to hundreds of rows, such as the sessions that ended on one day, shows 100 of them at a time with `pager`. The pager belongs to its list: it stands at the end of the list's heading and again under its rows, and a press changes neither the address nor anything else on the page. A search or a filter still looks through the whole list and starts at the first page.
- A form opens in the sheet at the right and sends only the fields that changed. A step that cannot be undone is asked about where its button was. What an action did is told in a toast.
- A write that waits for a person's approval shows the server's description of it whole, never shortened.
- A page's own styles are in the stylesheet of its family, such as `ui/css/context.css` for Context, a channel and a person's profile, and each selector starts with `[data-page="<page>"]`. A sheet opened with `page: '<page>'` gets the same styles.
- Text that has to keep its line breaks, such as a prompt or a tool's output, takes the class `as-written`.
- A vendor's logo keeps its own colours. Everything else takes its colours from the theme.

### Charts

`plot(spec)` draws lines over time or bars, with a legend, a readout under the pointer or the arrow keys, and a table of the same numbers. `splitBar`, `rankBars` and `spark` draw the small figures.

- One series takes the theme's own ink. Several take the eight series colours in `tokens.css`, in their order. Those eight are the same in every theme, with one set for light and one for dark.
- A series keeps its colour when a filter removes its neighbours. There is no ninth colour: the smallest series turn grey.
- One axis for the numbers. Two measures of different size get two charts.
- The order of the eight colours keeps neighbours apart for colour-blind readers. Check a change to them with a palette validator before it ships.
- Words and numbers are never drawn in a series colour.

### Pages in the guide

The guide's Pages section shows every page of the console, drawn by the page's own module, so a page cannot look one way in the console and another in the guide. Two modules of the guide stand in for what a page needs around it:

- `ui/design/page-samples.ts` stands in for the router. It gives a page the same `ctx`, and leaves the browser's address, title and scroll position alone. The list at its top names the pages it shows.
- `ui/design/sample-api.ts` stands in for the server. Once it has started, every request of the guide's page to `/api/` is answered from `ui/design/samples/`, and none of them reaches a server, also on a deployment. A request that would change something is refused, so a page shows there what it says when a save, a run or a delete fails.

| File in `ui/design/samples/` | What it answers |
|---|---|
| `account.ts` | Who is signed in, the settings, what waits for the person, their memory, their devices and the directory |
| `sessions.ts` | The lists of sessions, and each session with its steps, what the inference model did, its questions, its people, who it is shared with, the files it handed over and its live stream |
| `activity.ts` | Pull requests, tickets and the latest commits |
| `automation.ts` | Workflows, projects and dashboards |
| `setup.ts` | Skills, the instructions, integrations and connectors |
| `context.ts` | What is remembered of the organization, its channels, its people and their requests |
| `subscriptions.ts` | A connected plan with its limits and its usage, and everyone's for the Access page |
| `gateway.ts` | What a person's own MCP client can read and what it read, and everyone's for the Access page |
| `usage.ts` | The figures for cost, performance and pull requests |
| `access.ts` | The access policy, its catalogue, API keys and the audit log |
| `state.ts` | The stored state |
| `api-doc.ts` | A short description of the API |

An answer has the type `Made<…>` of the API's own type from `api.gen.ts`, which means any part of what the server sends. The type check reports a sample that names a field the API no longer has. It stays quiet when the API gains a field, so a change to the server never has to touch the samples. Times are written from now with the helpers of `clock.ts`, `at(-90)` for ninety minutes ago, so the samples do not age.

When a page reads a new address, add the answer to the file of that area, and its path to `reads` there. An address that no file answers is "nothing at this address", which the page shows as a failure to load. A new page goes into the list in `page-samples.ts`.

### Check a page

Before a page is done:

- Look at it in the six themes, light and dark, at window widths from 1,024 to 1,920 px.
- Use it once with the keyboard alone.
- Look at its loading, empty and failed states, not only at the full one.
- Open it in the guide, under Pages. It is drawn there from made-up answers, and a new address it reads needs one.
- [Take its picture again](#take-the-pictures-again) when it looks different.
- When a shared template changes what it draws, change its sample in `ui/design/index.html` too. The menu, the theme picker, the page parts, the charts and the pages follow by themselves; the samples of buttons, fields, states and messages are written out.
- Keep the type check at no findings. An editor that reads `tsconfig.json`, such as VS Code, shows the findings as you type. `npx -p typescript tsc -p tsconfig.json` lists them all, and `npx -p typescript tsc -p desktop/shell/jsconfig.json` lists those of the desktop app's scripts. The pre-commit hooks `console-types` and `desktop-types` run the two checks on a commit that changes a module, a desktop script or their settings. They need `node` on the `PATH`, and the `api-types` and `guide-facts` hooks need `go`; pre-commit keeps the compiler in its own cache, so the repository itself installs nothing.
