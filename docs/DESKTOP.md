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

The app updates itself (see [Updates](#updates)), so `brew upgrade` leaves it alone unless run with `--greedy`. To remove it: `brew uninstall --cask arbetern`, or with `--zap` to also remove its settings. Sign out in the app first, or remove the device under **Profile → Devices** in the console, so that no sign-in outlives the app.

## Connect and sign in

1. Open the app and enter the address of the deployment, the one the console is opened at, such as `ai.example.com`.
2. The app reads `/api/settings` there to check that an arbetern answers and accepts the app. It then opens the default browser.
3. The browser shows a console page that names this Mac and asks to let it sign in. Sign in to the console as usual if the browser is not signed in already, and choose **Allow**.
4. The browser hands over to the app, which is now signed in as that person.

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
| **Menu bar item** | The sessions that are live for you, with a mark on the ones that wait for you, **Ask something…**, the deployment and person the app is signed in as, and the settings below. The app keeps running there when its windows are closed. |
| **Session windows** | **Open in new window** on a session's page puts that session in a compact window of its own, so two sessions can sit side by side. |
| **Links** | `arbetern://<host>/ui/session/<id>` opens that session in the app. A link to a deployment the app is not connected to is shown and must be confirmed before anything connects. In a browser, a session's page offers **Open in the desktop app** to people who have linked a device. |

Settings, in the menu bar item under **Settings**:

| Setting | Default | |
|---|---|---|
| Open at login | off | Starts the app in the menu bar when you log in. |
| Quick ask with ⌥Space | off | A system-wide shortcut that brings the app to the front on the Sessions page with the composer focused. |
| Update automatically | on | See [Updates](#updates). |

**Sign out** removes the device on the server and the token from the Keychain.

## How it is put together

```
desktop/
  core/     a Rust library with no interface: connections, sign-in, tokens, the API client, streams, notices
  shell/    a Tauri 2 app: windows, the page handler, the bridge, the menu bar item, notifications, updates
```

- **The page handler.** A console window loads `arbetern-console://<host>/ui/…`. The app answers every request for that address itself: `/ui/…` is fetched from `https://<host>/api/desktop/ui/…`, where the server serves the console's own files to a signed-in device, and `/api/…` is forwarded to `https://<host>/api/…`. The app adds the device token and drops cookies. Anything else is refused, and a link to another site opens in the default browser. The page therefore holds no credential and reaches nothing but its own deployment.
- **The bridge.** The app injects `window.arbetern.desktop` into console pages: `info`, `subscribe`, `viewing`, `theme`, `openWindow`, `openExternal`, `copy`, and `onNavigate` for links and notifications. These are requests to reserved paths of the page's own address (`/__desktop/…`), which the page handler answers; console windows get no other access to the machine. The console works without the bridge, which is what a browser gives it.
- **Streams.** The core holds the connection for live updates (`/api/me/stream` always, `/api/sessions/{id}/stream` for the sessions that are open in a window) and passes frames to the pages, so notifications keep arriving with every window closed.
- **The theme.** There is one: the console's. The top bar of the console is the window's title bar. The two screens the app shows before a deployment is connected are built from the token block of `ui/app.css` and the fonts in `ui/vendor/fonts` when the app is compiled.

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

The app reads `latest.json` from this repository's releases, checks the update's signature against the public key it was built with, downloads it and installs it when the app quits. **Check for updates…** in the menu does it at once. The signature is made with a key of its own, separate from Apple's, so a release that someone else notarized cannot pass as an update.

A deployment can require a minimum version with `DESKTOP_MIN_VERSION`. An older app then shows how to update where the console would be.

## Releasing

A release is one script, `desktop/scripts/release <version>`. CI runs it when a tag `desktop-v<version>` is pushed ([.github/workflows/desktop-release.yml](../.github/workflows/desktop-release.yml)); it can be run on a Mac the same way. App versions are independent of the server's.

1. Builds a universal binary, signs it with the Developer ID certificate under the hardened runtime, notarizes and staples it, and packs `Arbetern-<version>-universal.dmg`.
2. Builds the updater bundle `Arbetern-<version>-universal.app.tar.gz` with its signature, and `latest.json`.
3. Publishes the GitHub release `desktop-v<version>` with those files, and replaces `latest.json` on the release `desktop-latest`, which is where installed apps look.
4. Writes the new `version` and `sha256` into [Casks/arbetern.rb](../Casks/arbetern.rb). CI commits that change; run by hand, the script leaves it for you to commit.

`--dry-run` builds and packs without signing with a real identity, notarizing or publishing.

What it needs, as environment variables (repository secrets in CI):

| Variable | What it is |
|---|---|
| `APPLE_CERTIFICATE`, `APPLE_CERTIFICATE_PASSWORD` | The Developer ID Application certificate as a base64 `.p12`, and its password. On a Mac that has the certificate in its Keychain, leave these out. |
| `APPLE_SIGNING_IDENTITY` | The certificate's name, `Developer ID Application: … (TEAMID)`. |
| `APPLE_API_ISSUER`, `APPLE_API_KEY`, `APPLE_API_KEY_PATH` | An App Store Connect API key for notarization: issuer id, key id and the path of the `.p8` file. In CI the file's content is the secret `APPLE_API_KEY_P8`, which the workflow writes to a temporary file. |
| `TAURI_SIGNING_PRIVATE_KEY`, `TAURI_SIGNING_PRIVATE_KEY_PASSWORD` | The updater's signing key and its password. |
| `ARBETERN_UPDATER_PUBKEY` | The matching public key, compiled into the app. It is not a secret: in CI it is a repository variable. |
| `ARBETERN_REPOSITORY` | `owner/name` of the repository the release, its download addresses and the update feed belong to. CI sets it to the repository the workflow runs in; by hand it defaults to `justmike1/arbetern`. |
| `GH_TOKEN` | Publishes the release. CI uses the workflow's own token. |

In CI the secrets belong to an environment named `desktop-release`. Give that environment required reviewers, so that pushing a tag cannot ship an app by itself.

The updater key is made once with `cargo tauri signer generate`. Keep the private key and its password only in the secrets: whoever holds them can ship an update to every installed app. Losing it means the next version has to be installed by hand.

Homebrew quarantines what a cask downloads, so the app must be signed and notarized to open at all. That takes an Apple Developer Program membership, and it is the one thing a release needs that is not in this repository.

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
| "Live updates paused" on a session | The stream was cut and is being re-established. If it stays, something between the app and arbetern buffers responses. The page falls back to asking every two seconds. |
| A notification does nothing when clicked | macOS delivers the click to the app; if it was quit meanwhile, open the session from the menu bar item. |
