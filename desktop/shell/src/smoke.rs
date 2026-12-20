//! The self-test of debug builds: one hidden console window on a fake server, probed from inside the page.

use std::{path::PathBuf, sync::Arc};

use arbetern_core::{Host, MemoryStore, Secret, TokenStore};

#[cfg(debug_assertions)]
pub use run::{finish, probe, start};

pub struct Smoke {
    pub report: PathBuf,
    pub scratch: PathBuf,
    pub host: Host,
    token: String,
}

impl Smoke {
    pub fn store(&self) -> arbetern_core::Result<Arc<dyn TokenStore>> {
        let store = MemoryStore::new();
        store.save(&self.host, &Secret::new(self.token.clone()))?;
        Ok(Arc::new(store))
    }
}

/// The self-test's settings, when a debug build's environment asks for it.
pub fn from_env() -> Option<Smoke> {
    if !cfg!(debug_assertions) {
        return None;
    }
    let report = PathBuf::from(std::env::var_os("ARBETERN_DESKTOP_SMOKE")?);
    let host = std::env::var("ARBETERN_DESKTOP_SMOKE_HOST").ok()?;
    let host =
        Host::parse(&host).expect("ARBETERN_DESKTOP_SMOKE_HOST is not a host the app accepts");
    let token = std::env::var("ARBETERN_DESKTOP_SMOKE_TOKEN").unwrap_or_default();
    let scratch = report.with_extension("state");
    Some(Smoke {
        report,
        scratch,
        host,
        token,
    })
}

#[cfg(debug_assertions)]
mod run {
    use std::time::Duration;

    use arbetern_core::Host;
    use serde_json::{Value, json};
    use tauri::{AppHandle, Manager, WebviewWindow};
    use tauri_plugin_clipboard_manager::ClipboardExt as _;

    use crate::{
        conn,
        hub::{hub, lock},
        update, windows,
    };

    const PROBE: &str = include_str!("smoke.js");
    const LIMIT: Duration = Duration::from_secs(30);

    fn write(app: &AppHandle, report: &Value) {
        let Some(file) = &hub(app).smoke else { return };
        let body = serde_json::to_vec_pretty(report).unwrap_or_default();
        if let Err(e) = std::fs::write(file, body) {
            eprintln!("smoke: the report could not be written: {e}");
        }
    }

    /// Opens the window under test the way Quick ask opens it from a closed app, and gives the whole run thirty seconds.
    pub fn start(app: &AppHandle, host: Host) {
        let handle = app.clone();
        tauri::async_runtime::spawn(async move {
            match conn::activate(&handle, &host, None, false).await {
                Ok(()) => windows::ask(&handle),
                Err(failure) => {
                    write(
                        &handle,
                        &json!({ "ok": false, "stage": "connect", "failure": failure }),
                    );
                    handle.exit(1);
                }
            }
        });
        let handle = app.clone();
        tauri::async_runtime::spawn(async move {
            tokio::time::sleep(LIMIT).await;
            write(
                &handle,
                &json!({ "ok": false, "stage": "timeout", "detail": "the page did not report within 30 s" }),
            );
            handle.exit(1);
        });
    }

    /// Runs the probe in a console page that has finished loading.
    pub fn probe(window: &WebviewWindow) {
        if hub(window.app_handle()).smoke.is_none()
            || !window.label().starts_with(windows::CONSOLE_PREFIX)
        {
            return;
        }
        if let Err(e) = window.eval(PROBE) {
            eprintln!("smoke: the probe could not be started: {e}");
        }
    }

    /// Takes the page's findings, adds what only the app can see, writes the report and quits.
    pub fn finish(app: &AppHandle, body: &[u8]) {
        let page: Value = serde_json::from_slice(body).unwrap_or(Value::Null);
        let app = app.clone();
        // The answer to the page's request goes out first.
        tauri::async_runtime::spawn(async move {
            tokio::time::sleep(Duration::from_millis(300)).await;
            let mut windows: Vec<String> = app.webview_windows().keys().cloned().collect();
            windows.sort();
            let streams = hub(&app).current().map(|conn| conn.stream_seats());
            let rows = hub(&app).current().map(|conn| {
                lock(&conn.rows)
                    .iter()
                    .map(|row| json!({ "id": row.id, "shared": row.shared }))
                    .collect::<Vec<_>>()
            });
            let report = json!({
                "ok": page.is_object(),
                "app_version": hub(&app).version,
                "windows": windows,
                "clipboard_read_back": app.clipboard().read_text().ok(),
                "opened_in_browser": lock(&hub(&app).smoke_opened).clone(),
                "streams_after_probe": streams,
                "menu_bar_sessions": rows,
                "updater": update::probe(&app).await,
                "page": page,
            });
            write(&app, &report);
            app.exit(0);
        });
    }
}
