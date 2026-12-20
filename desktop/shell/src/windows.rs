use std::sync::Arc;

use arbetern_core::{CONSOLE_SCHEME, Host};
use tauri::{
    AppHandle, LogicalPosition, Manager, Theme, TitleBarStyle, Url, WebviewUrl, WebviewWindow,
    WebviewWindowBuilder, WindowEvent,
    webview::{DownloadEvent, NewWindowResponse, PageLoadEvent},
    window::Color,
};
use tauri_plugin_opener::OpenerExt as _;

use crate::{
    bridge,
    conn::Conn,
    hub::{Offer, Shown, hub, lock},
    notify, tray,
};

pub const CONNECT: &str = "connect";
pub const CONSOLE_PREFIX: &str = "console-";
pub const SESSION_PREFIX: &str = "session-";

const DARK: Color = Color(12, 14, 19, 255);
const LIGHT: Color = Color(232, 234, 237, 255);
// The console's top bar is 58 points high and leaves 86 points on its left for these.
const TRAFFIC_LIGHTS: LogicalPosition<f64> = LogicalPosition { x: 18.0, y: 27.0 };

/// The connection a console window belongs to.
pub fn conn_of(app: &AppHandle, label: &str) -> Option<Arc<Conn>> {
    let hub = hub(app);
    let authority = lock(&hub.shown).get(label)?.authority.clone();
    lock(&hub.conns).get(&authority).cloned()
}

/// The session in the window the person is looking at, when it belongs to this connection.
pub fn front_session(app: &AppHandle, authority: &str) -> Option<String> {
    let hub = hub(app);
    let label = lock(&hub.focused).clone()?;
    let shown = lock(&hub.shown);
    shown
        .get(&label)
        .filter(|s| s.authority == authority)?
        .viewing
        .clone()
}

/// Opens an http or https address in the default browser; anything else is refused.
pub fn open_external(app: &AppHandle, address: &str) -> bool {
    let Ok(url) = Url::parse(address) else {
        return false;
    };
    if !matches!(url.scheme(), "http" | "https") || url.host_str().is_none() {
        return false;
    }
    if hub(app).smoke.is_some() {
        lock(&hub(app).smoke_opened).push(url.to_string());
        return true;
    }
    match app.opener().open_url(url.as_str(), None::<&str>) {
        Ok(()) => true,
        Err(e) => {
            log::warn!("the browser could not be opened: {e}");
            false
        }
    }
}

fn inside(host: &Host, url: &Url) -> bool {
    url.scheme() == CONSOLE_SCHEME && url.authority().eq_ignore_ascii_case(&host.authority())
}

fn path_of(url: &Url) -> String {
    match url.query() {
        Some(query) => format!("{}?{query}", url.path()),
        None => url.path().to_owned(),
    }
}

fn console_window(
    app: &AppHandle,
    conn: &Arc<Conn>,
    label: String,
    path: &str,
    compact: bool,
    ask: bool,
) -> Option<WebviewWindow> {
    let host = conn.client.host().clone();
    let url = match Url::parse(&host.console_url(path)) {
        Ok(url) if inside(&host, &url) => url,
        _ => {
            log::warn!("a window was asked for a path outside the console");
            return None;
        }
    };
    let shown = Shown {
        authority: host.authority(),
        viewing: None,
        ask,
    };
    lock(&hub(app).shown).insert(label.clone(), shown);

    let (width, height, min_width, min_height) = if compact {
        (560.0, 760.0, 420.0, 480.0)
    } else {
        (1280.0, 840.0, 720.0, 480.0)
    };
    let theme = hub(app).prefs.get().theme;
    let mut builder = WebviewWindowBuilder::new(app, &label, WebviewUrl::CustomProtocol(url))
        .title("Arbetern")
        .inner_size(width, height)
        .min_inner_size(min_width, min_height)
        .title_bar_style(TitleBarStyle::Overlay)
        .hidden_title(true)
        .traffic_light_position(TRAFFIC_LIGHTS)
        .visible(hub(app).smoke.is_none())
        .initialization_script(bridge::SCRIPT)
        .on_navigation({
            let (app, host) = (app.clone(), host.clone());
            move |url| {
                if inside(&host, url) {
                    return true;
                }
                open_external(&app, url.as_str());
                false
            }
        })
        .on_new_window({
            let (app, host, conn) = (app.clone(), host.clone(), Arc::clone(conn));
            move |url, _features| {
                if inside(&host, &url) {
                    let (app, conn, path) = (app.clone(), Arc::clone(&conn), path_of(&url));
                    tauri::async_runtime::spawn(async move { open_console(&app, &conn, &path) });
                } else {
                    open_external(&app, url.as_str());
                }
                NewWindowResponse::Deny
            }
        })
        .on_download(|_webview, event| !matches!(event, DownloadEvent::Requested { .. }))
        .on_document_title_changed(|window, title| {
            let _ = window.set_title(&title);
        })
        .on_page_load({
            let conn = Arc::clone(conn);
            move |window, payload| match payload.event() {
                // A page that starts loading has lost whatever it subscribed to before.
                PageLoadEvent::Started => {
                    conn.drop_window(window.label());
                    if let Some(shown) =
                        lock(&hub(window.app_handle()).shown).get_mut(window.label())
                    {
                        shown.viewing = None;
                    }
                }
                PageLoadEvent::Finished => loaded(&window),
            }
        });
    match theme.as_deref() {
        Some("light") => builder = builder.theme(Some(Theme::Light)).background_color(LIGHT),
        Some(_) => builder = builder.theme(Some(Theme::Dark)).background_color(DARK),
        None => {}
    }
    match builder.build() {
        Ok(window) => {
            if hub(app).smoke.is_none() {
                let _ = window.set_focus();
            }
            Some(window)
        }
        Err(e) => {
            log::error!("a console window could not be opened: {e}");
            lock(&hub(app).shown).remove(&label);
            None
        }
    }
}

fn loaded(window: &WebviewWindow) {
    let app = window.app_handle();
    let ask = lock(&hub(app).shown)
        .get_mut(window.label())
        .is_some_and(|shown| std::mem::take(&mut shown.ask));
    if ask {
        let _ = window.eval("window.__arbeternDesktop&&window.__arbeternDesktop.ask()");
    }
    #[cfg(debug_assertions)]
    crate::smoke::probe(window);
}

/// Opens a console window on a path of the connection's console.
pub fn open_console(app: &AppHandle, conn: &Arc<Conn>, path: &str) {
    let label = format!("{CONSOLE_PREFIX}{}", hub(app).next());
    console_window(app, conn, label, path, false, false);
}

/// Opens a compact window for one session, as the console's "Open in new window" asks.
pub fn open_session(app: &AppHandle, conn: &Arc<Conn>, path: &str) {
    let path = if path.contains("window=session") {
        path.to_owned()
    } else {
        format!(
            "{path}{}window=session",
            if path.contains('?') { '&' } else { '?' }
        )
    };
    let label = format!("{SESSION_PREFIX}{}", hub(app).next());
    console_window(app, conn, label, &path, true, false);
}

fn labels(app: &AppHandle, authority: &str, prefix: &str) -> Vec<String> {
    let mut labels: Vec<String> = lock(&hub(app).shown)
        .iter()
        .filter(|(label, shown)| shown.authority == authority && label.starts_with(prefix))
        .map(|(label, _)| label.clone())
        .collect();
    labels.sort();
    labels
}

fn main_window(app: &AppHandle, conn: &Conn) -> Option<WebviewWindow> {
    let authority = conn.authority();
    let focused = lock(&hub(app).focused).clone();
    let labels = labels(app, &authority, CONSOLE_PREFIX);
    let label = focused
        .filter(|label| labels.contains(label))
        .or_else(|| labels.into_iter().next())?;
    app.get_webview_window(&label)
}

fn bring_forward(window: &WebviewWindow) {
    let _ = window.unminimize();
    let _ = window.show();
    let _ = window.set_focus();
}

/// Shows the connection's console, opening a window when none is open.
pub fn ensure_console(app: &AppHandle, conn: &Arc<Conn>) {
    match main_window(app, conn) {
        Some(window) => bring_forward(&window),
        None => open_console(app, conn, "/ui/"),
    }
}

/// Shows a console path: in the window that already shows that session, else in the main window, else in a new one.
pub fn open_path(app: &AppHandle, conn: &Arc<Conn>, path: &str) {
    let session = path
        .strip_prefix("/ui/session/")
        .map(|rest| rest.split(['?', '/']).next().unwrap_or(rest));
    let showing = session.and_then(|id| {
        let authority = conn.authority();
        let shown = lock(&hub(app).shown);
        shown
            .iter()
            .find(|(_, s)| s.authority == authority && s.viewing.as_deref() == Some(id))
            .map(|(label, _)| label.clone())
    });
    if let Some(window) = showing.and_then(|label| app.get_webview_window(&label)) {
        bring_forward(&window);
        return;
    }
    match main_window(app, conn) {
        Some(window) => {
            let script = format!(
                "window.__arbeternDesktop&&window.__arbeternDesktop.navigate({})",
                serde_json::Value::from(path)
            );
            let _ = window.eval(script);
            bring_forward(&window);
        }
        None => open_console(app, conn, path),
    }
}

/// Brings the app forward on the Sessions page with the composer focused.
pub fn ask(app: &AppHandle) {
    let Some(conn) = hub(app).current() else {
        reopen(app);
        return;
    };
    match main_window(app, &conn) {
        Some(window) => {
            let _ = window.eval("window.__arbeternDesktop&&window.__arbeternDesktop.ask()");
            bring_forward(&window);
        }
        None => {
            let label = format!("{CONSOLE_PREFIX}{}", hub(app).next());
            console_window(app, &conn, label, "/ui/sessions", false, true);
        }
    }
}

/// What a click on the dock icon or "Open the console" does.
pub fn reopen(app: &AppHandle) {
    if let Some(conn) = hub(app).current() {
        ensure_console(app, &conn);
        return;
    }
    match hub(app).current_host() {
        Some(host) => {
            let app = app.clone();
            tauri::async_runtime::spawn(async move {
                if let Err(failure) = crate::conn::activate(&app, &host, None, true).await {
                    show_connect(&app, Some(failure.offer()));
                }
            });
        }
        None => show_connect(app, None),
    }
}

pub fn close_all(app: &AppHandle, authority: &str) {
    for label in labels(app, authority, "") {
        // Forgotten before the window is gone, so a connection opened meanwhile neither serves nor reuses it.
        lock(&hub(app).shown).remove(&label);
        if let Some(window) = app.get_webview_window(&label) {
            let _ = window.close();
        }
    }
}

/// Shows the app's own window, with what it should say when there is something to say.
pub fn show_connect(app: &AppHandle, offer: Option<Offer>) {
    if hub(app).smoke.is_some() {
        return;
    }
    if offer.is_some() {
        *lock(&hub(app).offer) = offer;
    }
    if let Some(window) = app.get_webview_window(CONNECT) {
        let _ = window.eval("window.__connect&&window.__connect.refresh()");
        bring_forward(&window);
        return;
    }
    let built = WebviewWindowBuilder::new(app, CONNECT, WebviewUrl::App("index.html".into()))
        .title("Arbetern")
        .inner_size(600.0, 680.0)
        .min_inner_size(480.0, 520.0)
        .center()
        // The window that holds the app's commands shows the app's own pages and nothing else.
        .on_navigation(|url| url.scheme() == "tauri" && url.host_str() == Some("localhost"))
        .on_new_window(|_url, _features| NewWindowResponse::Deny)
        .build();
    match built {
        Ok(window) => {
            let _ = window.set_focus();
        }
        Err(e) => log::error!("the connect window could not be opened: {e}"),
    }
}

/// Closes the connect window unless it still waits for a sign-in or has a question for the person.
pub fn close_connect(app: &AppHandle) {
    let Some(window) = app.get_webview_window(CONNECT) else {
        return;
    };
    let hub = hub(app);
    if lock(&hub.sign_in).is_some() {
        return;
    }
    if lock(&hub.link).is_some() || lock(&hub.offer).is_some() {
        bring_forward(&window);
        return;
    }
    let _ = window.close();
}

// What the connect window asked or waited for is out of context once it is gone.
fn connect_closed(app: &AppHandle) {
    let hub = hub(app);
    *lock(&hub.link) = None;
    *lock(&hub.offer) = None;
    *lock(&hub.after_sign_in) = None;
    if let Some((_, attempt)) = lock(&hub.sign_in).take() {
        attempt.cancel();
    }
}

/// Keeps track of the window in front and of windows that are gone.
pub fn on_event(app: &AppHandle, label: &str, event: &WindowEvent) {
    let hub = hub(app);
    match event {
        WindowEvent::Focused(true) => {
            *lock(&hub.focused) = Some(label.to_owned());
            let Some(conn) = conn_of(app, label) else {
                return;
            };
            let viewing = lock(&hub.shown)
                .get(label)
                .and_then(|shown| shown.viewing.clone());
            if let Some(session) = viewing
                && lock(&conn.inbox).opened(&session)
            {
                notify::badge(app);
                tray::refresh(app);
            }
        }
        WindowEvent::Focused(false) => {
            let mut focused = lock(&hub.focused);
            if focused.as_deref() == Some(label) {
                *focused = None;
            }
        }
        WindowEvent::Destroyed if label == CONNECT => connect_closed(app),
        WindowEvent::Destroyed => {
            let conn = conn_of(app, label);
            lock(&hub.shown).remove(label);
            if let Some(conn) = conn {
                conn.drop_window(label);
            }
        }
        _ => {}
    }
}
