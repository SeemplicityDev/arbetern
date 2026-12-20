use tauri::{
    AppHandle, Manager,
    menu::{
        AboutMetadata, Menu, MenuBuilder, MenuEvent, MenuItemBuilder, PredefinedMenuItem,
        SubmenuBuilder,
    },
};

use crate::{
    conn,
    hub::{hub, lock},
    prefs, tray, update, windows,
};

/// The app menu: the standard macOS menus, so that copy, paste and the window commands work in the web view.
pub fn build(app: &AppHandle) -> tauri::Result<Menu<tauri::Wry>> {
    let about = AboutMetadata {
        name: Some("Arbetern".into()),
        version: Some(app.package_info().version.to_string()),
        ..Default::default()
    };
    let item = |id: &str, text: &str, keys: &str| {
        MenuItemBuilder::with_id(id, text)
            .accelerator(keys)
            .build(app)
    };
    let application = SubmenuBuilder::new(app, "Arbetern")
        .about(Some(about))
        .separator()
        .text("update-check", "Check for updates…")
        .text("connections", "Connections…")
        .separator()
        .services()
        .separator()
        .hide()
        .hide_others()
        .show_all()
        .separator()
        .item(&item("quit", "Quit Arbetern", "CmdOrCtrl+Q")?)
        .build()?;
    let file = SubmenuBuilder::new(app, "File")
        .item(&item("new-window", "New Window", "CmdOrCtrl+N")?)
        .separator()
        .close_window()
        .build()?;
    let edit = SubmenuBuilder::new(app, "Edit")
        .undo()
        .redo()
        .separator()
        .cut()
        .copy()
        .paste()
        .select_all()
        .build()?;
    let view = SubmenuBuilder::new(app, "View")
        .item(&item("reload", "Reload", "CmdOrCtrl+R")?)
        .separator()
        .item(&item("back", "Back", "CmdOrCtrl+[")?)
        .item(&item("forward", "Forward", "CmdOrCtrl+]")?)
        .separator()
        .fullscreen()
        .build()?;
    let window = SubmenuBuilder::with_id(app, tauri::menu::WINDOW_SUBMENU_ID, "Window")
        .minimize()
        .item(&PredefinedMenuItem::maximize(app, Some("Zoom"))?)
        .separator()
        .bring_all_to_front()
        .build()?;
    MenuBuilder::new(app)
        .items(&[&application, &file, &edit, &view, &window])
        .build()
}

fn focused(app: &AppHandle) -> Option<tauri::WebviewWindow> {
    let label = lock(&hub(app).focused).clone()?;
    app.get_webview_window(&label)
}

fn toggle(app: &AppHandle, change: impl FnOnce(&mut prefs::Prefs)) {
    hub(app).prefs.change(change);
    prefs::apply(app);
    tray::refresh(app);
}

/// Handles the items of the app menu and of the menu bar item.
pub fn on_event(app: &AppHandle, event: MenuEvent) {
    let id = event.id().as_ref();
    if let Some(session) = id.strip_prefix("session:") {
        match hub(app).current() {
            Some(conn) => windows::open_path(app, &conn, &format!("/ui/session/{session}")),
            None => windows::reopen(app),
        }
        return;
    }
    match id {
        "console" => windows::reopen(app),
        "sessions" => match hub(app).current() {
            Some(conn) => windows::open_path(app, &conn, "/ui/sessions"),
            None => windows::reopen(app),
        },
        "ask" => windows::ask(app),
        "new-window" => match hub(app).current() {
            Some(conn) => windows::open_console(app, &conn, "/ui/"),
            None => windows::reopen(app),
        },
        "connections" => windows::show_connect(app, None),
        "reload" => {
            if let Some(window) = focused(app) {
                let _ = window.reload();
            }
        }
        "back" | "forward" => {
            if let Some(window) = focused(app).filter(|w| w.label() != windows::CONNECT) {
                let _ = window.eval(format!("history.{id}()"));
            }
        }
        "pref:open_at_login" => toggle(app, |p| p.open_at_login = !p.open_at_login),
        "pref:quick_ask" => toggle(app, |p| p.quick_ask = !p.quick_ask),
        "pref:auto_update" => toggle(app, |p| p.auto_update = !p.auto_update),
        "update-check" => {
            let app = app.clone();
            tauri::async_runtime::spawn(async move { update::check(&app, true).await });
        }
        "update-restart" => update::restart(app),
        "sign-out" => {
            let app = app.clone();
            tauri::async_runtime::spawn(async move { conn::sign_out(&app).await });
        }
        "quit" => update::quit(app),
        _ => {}
    }
}
