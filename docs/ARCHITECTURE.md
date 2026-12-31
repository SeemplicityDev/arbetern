# Architecture guide

How arbetern is built is written down in three places, each for a different reader.

| Where | What it is |
|---|---|
| [README.md](../README.md) | The overview in prose: what a session is, how a request runs, what a session knows, access, unattended work and the parts |
| The architecture guide, at `/ui/architecture/` | The same as something to walk through: a tour that follows one request through a drawing of the whole system, then a section for each area with its limits, its tables and a worked example |
| The other files in `docs/` | The whole of each topic. Every section of the guide names the ones it sums up |

This file is about the guide: where it opens, what it covers, which files it is made of and how to keep it true.

![The tour in the architecture guide](../assets/architecture-guide.png)

## Open the guide

| Where | How |
|---|---|
| A deployment | **Architecture guide** in the profile menu, or `https://<console address>/ui/architecture/`. **Ask or find** lists it too. It is behind the same sign-in as the console |
| A checkout | `go run . design`, then `http://127.0.0.1:8790/ui/architecture/`. The command serves both guides without the API and needs no configuration |

The guide is a document of its own beside the console, as the [design guide](DESIGN.md) is, and the two link to each other in their menus. It wears the theme the person picked, and the switch at the bottom of its menu changes it. It asks nothing of the API, so it reads the same in every deployment and for every person.

## What it covers

| Section | What it shows | The whole of it |
|---|---|---|
| Six ideas | The choices the rest follows from | [README.md](../README.md) |
| The tour | One request in 15 chapters, from a mention to its answer, stepped through with **Back** and **Next**, the chapter bar or the arrow keys. The words of every chapter are under the drawing and in **Show the script** | |
| A request, end to end | The same path as numbered steps, and what a session is | [SESSIONS.md](SESSIONS.md), [SLACK_BOT.md](SLACK_BOT.md) |
| Context | The four kinds of context a session is handed, a made-up message with what each kind adds to it, and which one wins where they differ | [README.md](../README.md), [PLANNER.md](PLANNER.md), [GITOPS.md](GITOPS.md) |
| What is remembered | What outlasts a session and who is given it: a person's requests and profile, channels and the organization, threads, a project's memory, and other sessions | [STATE.md](STATE.md), [PROJECTS.md](PROJECTS.md), [SESSIONS.md](SESSIONS.md) |
| The planner | What the route and the plan decide, and what happens when the planner is slow or down | [PLANNER.md](PLANNER.md), [CONFIGURATION.md](CONFIGURATION.md) |
| Access and safety | The policy, the checks on every call, sensitive integrations and databases, the gateway, the roles and the audit log | [ACCESS.md](ACCESS.md), [SENSITIVE.md](SENSITIVE.md), [DATABASES.md](DATABASES.md), [SESSIONS.md](SESSIONS.md), [GATEWAY.md](GATEWAY.md) |
| Sessions and limits | The states of a session, the limits a deployment gets where it sets nothing, how a session ends, what a code session has, sharing one, and the files it hands over | [SESSIONS.md](SESSIONS.md), [CONFIGURATION.md](CONFIGURATION.md), [BROWSER.md](BROWSER.md), [DOWNLOADS.md](DOWNLOADS.md), [CONTAINERS.md](CONTAINERS.md) |
| Unattended work | Workflows, dashboards and projects, a project tick by tick, how its pull requests stand, what else shapes it, and definitions from git | [WORKFLOWS.md](WORKFLOWS.md), [PROJECTS.md](PROJECTS.md), [GITOPS.md](GITOPS.md) |
| Parts and code | Each part with its folders in the repository, the file that documents each topic, the integrations, what is in the state bucket, and what happens to the work when a replica goes away | [README.md](../README.md), [STATE.md](STATE.md) |
| Glossary | The words the guide and the other files use | |

## Files

| File | What is in it |
|---|---|
| `ui/architecture/index.html` | The document: the menu and the heading of each section |
| `ui/architecture/guide.ts` | Starts the guide and draws each section into its place |
| `ui/architecture/sections/` | One module for each section |
| `ui/architecture/parts.ts` | What the sections share: the short version at the top, a list of terms, numbered steps, a part that opens when asked, and the line that names the files in `docs/` |
| `ui/architecture/tour.ts` | The tour: the camera, the moving dot, the buttons and the chapter bar |
| `ui/architecture/tour-data.ts` | The tour's drawing and its chapters, as data |
| `ui/architecture/facts.gen.ts` | Generated. What the guide quotes from the code and the repository: default limits, the folders of each part and the files in `docs/` |
| `ui/architecture/quick-theme.ts` | The theme switch at the bottom of the menu |
| `ui/architecture/architecture.css` | What only this guide needs |
| `cmd/codegen/facts.go` | Where `facts.gen.ts` comes from |
| `ui/design/guide.css`, `ui/design/place.ts` | Shared by the two guides: their layout, and the mark on the menu entry of the section in view |

Tables, the parts that open, the list to pick from and the buttons are the console's own parts from `ui/js/parts/`, so the guide follows the console's [design](DESIGN.md) by itself. The profile menu's entry is in `PROFILE_LINKS` in `ui/js/shell/menu.ts`, and the guide's address is `ARCHITECTURE_PATH` in `ui/js/format.ts`.

## Keep it true

A guide that falls behind the code is worse than none. Three things keep this one from doing so.

**Numbers and names come from the code.** The guide writes no limit, timeout or folder by hand. It reads them from `facts.gen.ts`, which `go generate .` writes from `cmd/codegen/facts.go`:

- `DEFAULTS` are the limits a deployment gets where it sets nothing, taken from the constants the server itself uses, such as `config.DefaultSessionsIdleTimeout`.
- `PATHS` are the folders and files of each part, and `DOCS` the file that documents each topic. The command checks that every one of them is in the repository and stops with its name when one is not.

The pre-commit hook `guide-facts` runs the same command with `-check` on a commit that changes a Go file, a file in `docs/` or the guide. It fails when `facts.gen.ts` is behind the code, and when a folder or a document the guide names was moved or removed. To quote a new number, add it to `cmd/codegen/facts.go` from the constant the code uses, run `go generate .`, and read it from `DEFAULTS` in the section.

**Each section names its sources.** A section sums up the files in the table above and says so at its foot. When a change makes one of those files say something new, read the section that sums it up and change it in the same commit. The words of the tour are in `tour-data.ts`, one `says` for each chapter.

**The type check covers it.** `tsconfig.json` includes `ui/architecture/`, so the `console-types` hook reports a section that reads a fact which is no longer generated, or uses a part of the console in a way that part no longer allows.

### Change the tour

The drawing is 1,200 by 600 units. In `tour-data.ts`:

| List | What an entry is |
|---|---|
| `BOXES` | A box: where it is, its title and its lines |
| `FRAMES` | A dashed border around the boxes that run together |
| `EDGES` | An arrow from one box to the next as an SVG path, with an optional label |
| `CHAPTERS` | A chapter: its title, where the camera looks (the centre and how wide a part of the drawing it shows), the boxes it is about, the arrows a dot runs along, and what is said |

A new chapter is one more entry in `CHAPTERS`; the chapter bar, the count and the script follow. After moving a box, change the arrows that end at it, then look at the first chapter, which shows the whole drawing, and at each chapter that shows the box: a label must stay clear of every box, border and other arrow.

### What stays out

The guide describes arbetern as this repository has it, which is the same for every deployment. Nothing about one deployment belongs in it: not an organization's name, its teams, channels, repositories, ticket keys or accounts, and not how many workflows it runs. The worked example is made up, like the samples of the design guide. What an organization wants to say about its own set-up belongs in a skill or in its own documents.

### Check a change

- Look at the section in a light and a dark theme, at window widths from 1,024 to 1,920 px.
- Step through the tour once with the buttons and once with the arrow keys.
- Use the section once with the keyboard alone.
- Run `go generate .`, and keep the type check at no findings ([DESIGN.md](DESIGN.md#check-a-page) has the commands).
- When the tour's drawing changed, take the picture of this file again: `go run ./cmd/design-pictures architecture-guide`.
