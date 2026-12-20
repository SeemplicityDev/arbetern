use std::{
    sync::{
        Mutex,
        atomic::{AtomicBool, Ordering},
    },
    time::Duration,
};

use tauri::AppHandle;
use tauri_plugin_dialog::{DialogExt as _, MessageDialogKind};
use tauri_plugin_updater::{Update, UpdaterExt as _};

use crate::{
    hub::{hub, lock},
    tray,
};

const EVERY: Duration = Duration::from_secs(6 * 60 * 60);

/// An update that is downloaded and waits for the app to quit.
#[derive(Default)]
pub struct Pending {
    configured: AtomicBool,
    checking: AtomicBool,
    ready: Mutex<Option<(Update, Vec<u8>)>>,
}

// The release build passes the key and the feed with --config; a build without them has no updates.
pub fn configured(app: &AppHandle) -> bool {
    let Some(config) = app.config().plugins.0.get("updater") else {
        return false;
    };
    let key = config
        .get("pubkey")
        .and_then(|v| v.as_str())
        .unwrap_or_default();
    let feeds = config
        .get("endpoints")
        .and_then(|v| v.as_array())
        .map_or(0, Vec::len);
    !key.trim().is_empty() && feeds > 0
}

/// Registers the updater when this build was given a key and a feed; says whether it was.
pub fn register(app: &AppHandle) -> bool {
    if !configured(app) {
        log::info!("this build has no update feed");
        return false;
    }
    if let Err(e) = app.plugin(tauri_plugin_updater::Builder::new().build()) {
        log::warn!("the updater could not start: {e}");
        return false;
    }
    hub(app).update.configured.store(true, Ordering::SeqCst);
    true
}

/// Starts the updater when this build has one, and checks now and every six hours.
pub fn init(app: &AppHandle) {
    if !register(app) {
        return;
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        loop {
            if hub(&app).prefs.get().auto_update {
                check(&app, false).await;
            }
            tokio::time::sleep(EVERY).await;
        }
    });
}

/// The version that is ready to install, if one is.
pub fn ready(app: &AppHandle) -> Option<String> {
    lock(&hub(app).update.ready)
        .as_ref()
        .map(|(update, _)| update.version.clone())
}

fn say(app: &AppHandle, kind: MessageDialogKind, text: String) {
    app.dialog()
        .message(text)
        .title("Arbetern")
        .kind(kind)
        .show(|_| {});
}

/// Looks for a newer version and downloads it; `asked` reports the outcome in a dialog.
pub async fn check(app: &AppHandle, asked: bool) {
    let pending = &hub(app).update;
    let version = hub(app).version.clone();
    if !pending.configured.load(Ordering::SeqCst) {
        if asked {
            say(
                app,
                MessageDialogKind::Info,
                format!(
                    "Arbetern {version} does not update itself. If you installed it with Homebrew, update it with: brew upgrade --cask arbetern"
                ),
            );
        }
        return;
    }
    if let Some(ready) = ready(app) {
        if asked {
            say(
                app,
                MessageDialogKind::Info,
                format!(
                    "Arbetern {ready} is downloaded. It is installed when you quit, or choose Restart to update in the menu bar item."
                ),
            );
        }
        return;
    }
    if pending.checking.swap(true, Ordering::SeqCst) {
        return;
    }
    let outcome = download(app).await;
    pending.checking.store(false, Ordering::SeqCst);
    match outcome {
        Ok(Some(found)) => {
            tray::refresh(app);
            if asked {
                say(
                    app,
                    MessageDialogKind::Info,
                    format!(
                        "Arbetern {found} is downloaded. It is installed when you quit, or choose Restart to update in the menu bar item."
                    ),
                );
            }
        }
        Ok(None) if asked => say(
            app,
            MessageDialogKind::Info,
            format!("Arbetern {version} is the newest version."),
        ),
        Ok(None) => {}
        Err(e) => {
            log::warn!("update check: {e}");
            if asked {
                say(
                    app,
                    MessageDialogKind::Warning,
                    "The check for updates failed. Try again later.".to_owned(),
                );
            }
        }
    }
}

/// One check as the self-test wants it: what the feed answered, in a word.
#[cfg(debug_assertions)]
pub async fn probe(app: &AppHandle) -> String {
    if !hub(app).update.configured.load(Ordering::SeqCst) {
        return "not configured".to_owned();
    }
    let updater = match app.updater() {
        Ok(updater) => updater,
        Err(e) => return format!("error: {e}"),
    };
    match updater.check().await {
        Ok(Some(update)) => format!("found {}", update.version),
        Ok(None) => "up to date".to_owned(),
        Err(e) => format!("error: {e}"),
    }
}

async fn download(app: &AppHandle) -> tauri_plugin_updater::Result<Option<String>> {
    let Some(update) = app.updater()?.check().await? else {
        return Ok(None);
    };
    log::info!("downloading version {}", update.version);
    let bytes = update.download(|_, _| {}, || {}).await?;
    let version = update.version.clone();
    *lock(&hub(app).update.ready) = Some((update, bytes));
    Ok(Some(version))
}

/// Installs the downloaded update, if there is one. Runs once, when the app quits.
pub fn install(app: &AppHandle) -> bool {
    let Some((update, bytes)) = lock(&hub(app).update.ready).take() else {
        return false;
    };
    match update.install(&bytes) {
        Ok(()) => {
            log::info!("installed version {}", update.version);
            true
        }
        Err(e) => {
            log::warn!("version {} could not be installed: {e}", update.version);
            false
        }
    }
}

pub fn restart(app: &AppHandle) {
    if install(app) {
        hub(app).quitting.store(true, Ordering::SeqCst);
        app.restart();
    } else {
        tray::refresh(app);
        say(
            app,
            MessageDialogKind::Warning,
            "The update could not be installed, so this version keeps running. Choose Check for updates… to try again.".to_owned(),
        );
    }
}

pub fn quit(app: &AppHandle) {
    hub(app).quitting.store(true, Ordering::SeqCst);
    install(app);
    app.exit(0);
}
