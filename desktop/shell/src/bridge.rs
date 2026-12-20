use std::sync::Arc;

use arbetern_core::{BRIDGE_VERSION, Link, PLATFORM, PageRequest, PageResponse, Topic};
use serde::Deserialize;
use serde_json::json;
use tauri::{AppHandle, Manager, Theme};
use tauri_plugin_clipboard_manager::ClipboardExt as _;

use crate::{
    conn::Conn,
    hub::{hub, lock},
    notify, tray, windows,
};

/// Injected into console windows before the page's own scripts.
pub const SCRIPT: &str = include_str!("bridge.js");

const MAX_BODY: usize = 1024 * 1024;

#[derive(Deserialize)]
struct Subscribe {
    topic: String,
    #[serde(default)]
    after: i64,
    #[serde(default)]
    sub: u64,
}

#[derive(Deserialize)]
struct Viewing {
    session: Option<String>,
}

#[derive(Deserialize)]
struct Named {
    #[serde(alias = "theme", alias = "path", alias = "url", alias = "text")]
    value: String,
}

fn body<T: for<'de> Deserialize<'de>>(request: &PageRequest) -> Result<T, PageResponse> {
    if request.method != "POST" || request.body.len() > MAX_BODY {
        return Err(PageResponse::error(
            400,
            "a POST with a small JSON body is expected",
        ));
    }
    serde_json::from_slice(&request.body)
        .map_err(|_| PageResponse::error(400, "the body is not what this call takes"))
}

/// Answers a call from a console page to the app (`/__desktop/<name>`).
pub async fn handle(
    app: &AppHandle,
    label: &str,
    conn: &Arc<Conn>,
    name: &str,
    request: PageRequest,
) -> PageResponse {
    match call(app, label, conn, name, &request) {
        Ok(answer) | Err(answer) => answer,
    }
}

fn call(
    app: &AppHandle,
    label: &str,
    conn: &Arc<Conn>,
    name: &str,
    request: &PageRequest,
) -> Result<PageResponse, PageResponse> {
    let done = PageResponse::empty(204);
    let window = || {
        app.get_webview_window(label)
            .ok_or_else(|| PageResponse::error(404, "the window is gone"))
    };
    match name {
        "info" => Ok(PageResponse::json(
            200,
            &json!({ "app_version": hub(app).version, "bridge": BRIDGE_VERSION, "host": conn.authority(), "platform": PLATFORM }),
        )),
        "subscribe" => {
            let call: Subscribe = body(request)?;
            let topic = Topic::parse(&call.topic)
                .ok_or_else(|| PageResponse::error(400, "unknown topic"))?;
            conn.subscribe(app, label, topic, call.after, call.sub);
            Ok(done)
        }
        "unsubscribe" => {
            let call: Subscribe = body(request)?;
            let topic = Topic::parse(&call.topic)
                .ok_or_else(|| PageResponse::error(400, "unknown topic"))?;
            conn.unsubscribe(label, &topic, call.sub);
            Ok(done)
        }
        "viewing" => {
            let call: Viewing = body(request)?;
            let session = call.session.filter(|id| !id.is_empty() && id.len() <= 64);
            if let Some(shown) = lock(&hub(app).shown).get_mut(label) {
                shown.viewing = session.clone();
            }
            if let Some(session) = session
                && lock(&conn.inbox).opened(&session)
            {
                notify::badge(app);
                tray::refresh(app);
            }
            Ok(done)
        }
        "theme" => {
            let call: Named = body(request)?;
            let theme = if call.value == "light" {
                Theme::Light
            } else {
                Theme::Dark
            };
            let _ = window()?.set_theme(Some(theme));
            hub(app).prefs.change(|p| p.theme = Some(theme.to_string()));
            Ok(done)
        }
        "open-window" => {
            let call: Named = body(request)?;
            let link = Link::parse(&format!("arbetern://{}{}", conn.authority(), call.value))
                .map_err(|_| PageResponse::error(400, "not a console path"))?;
            windows::open_session(app, conn, &link.path);
            Ok(done)
        }
        "open-external" => {
            let call: Named = body(request)?;
            if windows::open_external(app, &call.value) {
                Ok(done)
            } else {
                Err(PageResponse::error(
                    400,
                    "only http and https links are opened",
                ))
            }
        }
        "copy" => {
            let call: Named = body(request)?;
            app.clipboard()
                .write_text(call.value)
                .map(|()| done)
                .map_err(|_| PageResponse::error(500, "the clipboard refused the text"))
        }
        "drag" => {
            let _ = window()?.start_dragging();
            Ok(done)
        }
        "zoom" => {
            let window = window()?;
            let _ = if window.is_maximized().unwrap_or(false) {
                window.unmaximize()
            } else {
                window.maximize()
            };
            Ok(done)
        }
        #[cfg(debug_assertions)]
        "smoke" if hub(app).smoke.is_some() => {
            crate::smoke::finish(app, &request.body);
            Ok(done)
        }
        _ => Err(PageResponse::error(404, "the desktop app has no such call")),
    }
}
