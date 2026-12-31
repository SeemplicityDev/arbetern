# Desktop app

Arbetern Desktop is a macOS app that shows the console of a deployment in a window of its own. It ships no second interface: the window loads the console that the server it is connected to serves, so the app always matches that server. What it adds is being there when the browser tab is not: it keeps a person present in the sessions they follow, tells them when a write waits for their approval or a session is shared with them, and opens session links from Slack.

This guide covers installing the app, connecting it, what it does, how it is put together, and how a release is made. Sharing a session is in [SESSIONS.md](SESSIONS.md#shared-sessions); how a device signs in is in [ACCESS.md](ACCESS.md#desktop-devices).

## Install

```sh
brew tap justmike1/arbetern https://github.com/justmike1/arbetern
brew install --cask justmike1/arbetern/arbetern
```

- The tap takes two arguments because this repository is not named `homebrew-…`.
- Homebrew 6 and later ask for explicit trust of a tap outside Homebrew's own. Installing by the full name trusts this one cask and nothing else in the tap.
- The app needs macOS 14 or later. It is a universal build for Apple silicon and Intel.
- A release built without an Apple Developer ID is signed ad hoc, and Gatekeeper does not open such an app from a download. The cask therefore clears the quarantine of `Arbetern.app` once it is installed; the cask's `sha256` is what vouches for the file.

Update it with `brew upgrade --cask arbetern` (see [Updates](#updates)). To remove it: `brew uninstall --cask arbetern`, or with `--zap` to also remove its settings. Sign out in the app first, or remove the device under **Your devices** on the console's **Profile** page, so that no sign-in outlives the app.

## Connect and sign in

1. Open the app and enter the address of the deployment, the one the console is opened at, such as `ai.example.com`. The address of any console page, copied from the browser, works too.
2. The app reads `/api/settings` there to check that an arbetern answers and accepts the app. It then opens the default browser.
3. The browser shows a console page that names this Mac and asks to let it sign in. Sign in to the console as usual if the browser is not signed in already, and choose **Allow**.
4. The browser hands over to the app, which is now signed in as that person.

Until the browser hands back, the app's window says to finish signing in there; closing the window or choosing **Cancel** abandons the sign-in. At an address this Mac is already signed in to, the app offers **Open the console**, and **Sign in again**, which first ends the earlier sign-in: the server removes that device, and its windows and live updates close.

The app never sees a password or the browser's session. It receives a token for this one Mac and keeps it in the Keychain. The sign-in lasts 30 days without use and 90 days at most; after that the app asks to sign in again, which is the same single click while the browser is still signed in.

What the deployment needs:

- `DESKTOP_ENABLED` on, which is the default (`desktop.enabled` in the chart).
- An auth proxy that lets `/api/` through to arbetern without a session, as API keys need too. The bundled oauth2-proxy does that by default.
- `DESKTOP_MIN_VERSION`, optionally, to turn away apps older than a version.

A deployment is reached over https. `http://` is accepted only for `localhost` and `127.0.0.1`, for a local run.

## What the app adds to the console

| | |
|---|---|
| **Presence** | While a session's window is open, the people in that session see you as here, away or drafting, and see that you are on the desktop app. |
| **Notifications** | A write waits for your approval, a session was shared with you, your request was answered. A notification is held back while that session is the window in front. Clicking one opens the session. Approving happens on the session's page, where the call is shown whole, never from the notification. |
| **Dock badge** | The number of approvals and shares you have not opened yet. |
| **Menu bar item** | The live sessions you opened and those shared with you, each once, with a mark on the ones that wait for you; **Ask something…**; the deployment and person the app is signed in as; and the settings below. The app keeps running there when its windows are closed. |
| **Session windows** | **Open in new window** on a session's page puts that session in a compact window of its own, so two sessions can sit side by side. |
| **Links** | `arbetern://<host>/ui/session/<id>` opens that session in the app. A link to a deployment the app is not connected to is shown and must be confirmed before anything connects. In a browser, a session's page offers **Open in the desktop app** to people who have linked a device. |

The app takes no downloads. A [file a session handed over](SESSIONS.md#attachments) therefore opens in your browser, like every link that leads out of the console.

Settings, in the menu bar item under **Settings**:

| Setting | Default | |
|---|---|---|
| Open at login | off | Starts the app in the menu bar when you log in. If the deployment cannot be reached yet, as before the network or a VPN is up, the app keeps trying, from every 5 seconds to every 5 minutes, until it connects or you open something yourself. |
| Quick ask with ⌥Space | off | A system-wide shortcut that brings the app to the front on the Sessions page, with the cursor in the box that starts a session. |
| Update automatically | on | Only in a release built with the updater key. See [Updates](#updates). |

**Sign out** removes the device on the server and the token from the Keychain.

## How it is put together

```
desktop/
  core/     a Rust library with no interface: connections, sign-in, tokens, the API client, streams, notices
  shell/    a Tauri 2 app: windows, the page handler, the bridge, the menu bar item, notifications, updates
```

- **The page handler.** A console window loads `arbetern-console://<host>/ui/…`. The app answers every request for that address itself: `/ui/…` is fetched from `https://<host>/api/desktop/ui/…`, where the server serves the console's own files to a signed-in device, and `/api/…` is forwarded to `https://<host>/api/…`. The app adds the device token and drops cookies. Anything else is refused, and a link to another site opens in the default browser. The page therefore holds no credential and reaches nothing but its own deployment.
- **The bridge.** The app injects `window.arbetern.desktop` into console pages: `info`, `subscribe`, `viewing`, `theme`, `openWindow`, `openExternal`, `copy`, and `onNavigate` for links and notifications. These are requests to reserved paths of the page's own address (`/__desktop/…`), which the page handler answers; console windows get no other access to the machine. The console works without the bridge, which is what a browser gives it.
- **Streams.** The core holds the connection for live updates (`/api/me/stream` always, `/api/sessions/{id}/stream` for the sessions that are open in a window) and passes frames to the pages, so notifications keep arriving with every window closed. When a stream drops, the core tells the session's page, reconnects by itself and resumes after the last event it passed on.
- **The theme.** A console window wears the theme the person picked in the console's profile menu. The server keeps that pick for the person, so the app and their browsers wear the same one; the app holds a copy in its own page storage, so a window opens in it. The top of the console's menu is where the window is dragged; a window with a single session has a bar of its own for that. The two screens the app shows before a deployment is connected wear the default theme, light or dark as the Mac is. They are built from `ui/css/tokens.css` and the fonts in `ui/vendor/fonts` when the app is compiled.
- **The scripts.** Three scripts are part of the app as they are written, with no build step: `shell/src/bridge.js` (the bridge), `shell/local/connect.js` (the screens before a deployment is connected) and `shell/src/smoke.js` (the self-test of debug builds). They are JavaScript with their types in JSDoc, and `shell/jsconfig.json` checks them as strictly as the console's TypeScript: `npx -p typescript tsc -p desktop/shell/jsconfig.json` from the repository's root lists the findings. The bridge has to give what `DesktopBridge` in `ui/js/lib/desktop.ts` declares. `shell/contract.d.ts` describes what the connect screens and the app's commands in `shell/src/commands.rs` exchange; it is kept in step with the Rust types by hand.

Nothing of a session is kept on the Mac. The console's static files are held in memory to make reloads fast; transcripts are not stored.

### Building it

```sh
cd desktop
cargo build                    # the core and the app, for this machine
cargo test                     # local tests, kept out of git
cargo tauri dev                # run the app (cargo install tauri-cli --version "^2" --locked)
```

The Rust toolchain is pinned in `desktop/rust-toolchain.toml`. The app's identifier, `io.github.justmike1.arbetern`, is what the Keychain entry, the settings and the cask are keyed to: changing it after a release signs everyone out.

## Updates

- **Through Homebrew**, always: `brew upgrade --cask arbetern` installs the latest release. A release built without the updater key has no other way, and its **Check for updates…** says so.
- **By itself**, in a release built with the updater key: the app reads `latest.json` from this repository's releases, checks the update's signature against the public key it was built with, downloads it and installs it when the app quits, or at once with **Restart to update** in the menu bar item. If **Restart to update** cannot install it, the app says so and keeps running the version it has. **Check for updates…** in the menu checks at once, and **Update automatically** turns the regular check off. The signature is made with a key of its own, separate from Apple's, so a release that someone else notarized cannot pass as an update.

A deployment can require a minimum version with `DESKTOP_MIN_VERSION`. An older app then shows how to update where the console would be.

## Releasing

A release is one script, `desktop/scripts/release <version>`. CI runs it when a tag `desktop-v<version>` is pushed ([.github/workflows/desktop-release.yml](../.github/workflows/desktop-release.yml)), with no secrets: it publishes with the workflow's own token. It can be run on a Mac the same way. App versions are independent of the server's.

1. Builds a universal binary and packs `Arbetern-<version>-universal.dmg`. Without a Developer ID the app is signed ad hoc; with one, it is signed under the hardened runtime, notarized and stapled.
2. With the updater key, it also builds the updater bundle `Arbetern-<version>-universal.app.tar.gz` with its signature, and `latest.json`.
3. Publishes the GitHub release `desktop-v<version>` with those files and, with the updater key, replaces `latest.json` on the release `desktop-latest`, which is where installed apps look.
4. Writes the new `version` and `sha256` into [Casks/arbetern.rb](../Casks/arbetern.rb) on the machine that ran it. CI changes nothing on the default branch: its summary says to run `desktop/scripts/cask <version>` in an up-to-date checkout of the default branch, which writes the published release's version and the checksum of its DMG into the cask, and you commit and push that. Homebrew offers the release once the cask on the default branch names it.

`--dry-run` builds and packs, signed ad hoc, without publishing.

The compiled dependencies come from a cache that [desktop-cache.yml](../.github/workflows/desktop-cache.yml) keeps on the default branch. It builds as a release does, without publishing, when the desktop's Cargo files change there, every Monday so that the cache is neither evicted nor stale, and when started by hand. A release tag can read the default branch's caches but no other tag's, so release runs only restore that cache and save none. The app's own crates are always compiled from the tag. A release without a usable cache compiles everything, which takes about a quarter of an hour.

A run that failed after publishing can be run again: it takes the published DMG and goes on from there. A draft release, which an interrupted upload leaves, is deleted and built again. Push one release tag at a time and let its run finish: while a release runs, only the newest of the tags pushed after it waits, and the ones in between are cancelled.

| Variable | What it is |
|---|---|
| `GH_TOKEN` | Publishes the release. CI uses the workflow's own token. |
| `ARBETERN_REPOSITORY` | `owner/name` of the repository the release, its download addresses and the update feed belong to. CI sets it to the repository the workflow runs in; by hand it defaults to `justmike1/arbetern`. |

Two more sets are optional. Each is all or nothing, and the script refuses one given in part:

| To | Variables |
|---|---|
| Sign with a Developer ID and notarize | `APPLE_SIGNING_IDENTITY` (`Developer ID Application: … (TEAMID)`); `APPLE_API_ISSUER`, `APPLE_API_KEY` and `APPLE_API_KEY_PATH`, an App Store Connect API key and the path of its `.p8` file; and, where the Keychain does not hold the certificate, `APPLE_CERTIFICATE` (a base64 `.p12`) with `APPLE_CERTIFICATE_PASSWORD`. Takes an Apple Developer Program membership. |
| Let installed apps update themselves | `TAURI_SIGNING_PRIVATE_KEY` with `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`, made once with `cargo tauri signer generate`, and `ARBETERN_UPDATER_PUBKEY`, the matching public key, which is compiled into the app. |

The workflow passes neither set. To sign or ship updates from CI, add them as repository secrets and pass them to its **Build and publish** step, with a step before it that writes the `.p8` to a file. Whoever holds the updater's private key and its password can ship an update to every installed app; losing it means the next version has to be installed by hand.

### The tap

The repository root is the tap. Homebrew reads `Casks/`, files placed directly in `cmd/`, and `.rb` files at the root, and treats the last two as commands and formulae. This repository has neither, and should stay that way. `brew update` fetches the whole repository for everyone who tapped it; a separate `homebrew-arbetern` repository holding the same cask file would make that a small clone and the tap a one-argument command.

## When something does not work

| What you see | Why, and what to do |
|---|---|
| "No arbetern answers at this address" | The address is wrong, or the deployment is not reachable from this network. The app needs the same network access as the console, `UI_ALLOWED_CIDRS` included. |
| "This deployment does not accept the desktop app" | `DESKTOP_ENABLED` is `false` there. |
| "This app is too old for this deployment" | The deployment sets `DESKTOP_MIN_VERSION`. Update the app. |
| The browser shows the console's sign-in and then "Sign in to continue" | The auth proxy does not pass the identity on. That is a console problem: see [ACCESS.md](ACCESS.md#console-identity). |
| The app asks to sign in again right after signing in | The proxy does not let `/api/` through without a session, so the token exchange never reaches arbetern. Keep `"^/api/"` in the proxy's `skip_auth_routes`. |
| "Live updates stopped at …" on a session | The stream was cut and is being re-established; the page catches up once it is back. A stream that delivers nothing within a few seconds of connecting, as behind a proxy that buffers responses, is given up, and the page asks every two seconds instead. |
| A notification does nothing when clicked | macOS delivers the click to the app; if it was quit meanwhile, open the session from the menu bar item. |
| "Arbetern" cannot be opened, or Apple cannot check it for malicious software | A release signed ad hoc is still quarantined: it was downloaded by hand, or the cask could not clear it. Run `xattr -dr com.apple.quarantine /Applications/Arbetern.app`, or choose **Open Anyway** under **System Settings → Privacy & Security**. |
| After an update, macOS asks to let Arbetern use its keychain item | A release signed ad hoc has a new signature with every version, so the Keychain asks once more. Choose **Always Allow**. A release signed with a Developer ID keeps its access across versions. |
