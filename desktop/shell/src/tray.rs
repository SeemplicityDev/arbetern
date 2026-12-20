use std::collections::HashSet;

use tauri::{
    AppHandle,
    image::Image,
    menu::{CheckMenuItemBuilder, Menu, MenuBuilder, MenuItemBuilder, SubmenuBuilder},
    tray::TrayIconBuilder,
};

use crate::{
    hub::{hub, lock},
    update,
};

const TRAY: &str = "arbetern";
const ICON: &[u8] = include_bytes!("../icons/tray@2x.png");
const MAX_ROWS: usize = 15;
const MAX_TITLE: usize = 60;

/// Everything the menu bar item shows; the menu is rebuilt only when this changes.
#[derive(Debug, Default, PartialEq)]
struct Model {
    rows: Vec<(String, String)>,
    more: usize,
    who: Option<String>,
    open_at_login: bool,
    quick_ask: bool,
    auto_update: bool,
    updates: bool,
    update: Option<String>,
}

fn clip(text: &str) -> String {
    let text = text.split_whitespace().collect::<Vec<_>>().join(" ");
    if text.chars().count() <= MAX_TITLE {
        return text;
    }
    let mut short: String = text.chars().take(MAX_TITLE - 1).collect();
    short.push('…');
    short
}

fn model(app: &AppHandle) -> Model {
    let hub = hub(app);
    let prefs = hub.prefs.get();
    let mut model = Model {
        open_at_login: prefs.open_at_login,
        quick_ask: prefs.quick_ask,
        auto_update: prefs.auto_update,
        updates: update::configured(app),
        update: update::ready(app),
        ..Model::default()
    };
    let saved = lock(&hub.connections).current().cloned();
    let Some(saved) = saved else { return model };
    let host = saved.host.authority();
    let person = if saved.person.is_empty() {
        saved.email.clone()
    } else {
        saved.person.clone()
    };
    let Some(conn) = hub.current() else {
        model.who = Some(format!("{host} · not connected"));
        return model;
    };
    model.who = Some(if person.is_empty() {
        host
    } else {
        format!("{person} · {host}")
    });
    let waiting: HashSet<String> = lock(&conn.inbox)
        .waiting()
        .map(|w| w.session.clone())
        .collect();
    let rows = lock(&conn.rows).clone();
    model.more = rows.len().saturating_sub(MAX_ROWS);
    for row in rows.iter().take(MAX_ROWS) {
        let mut text = if row.title.trim().is_empty() {
            "Untitled session".to_owned()
        } else {
            clip(&row.title)
        };
        if row.shared && !row.opener_name.is_empty() {
            text = format!("{text} — {}", row.opener_name);
        }
        if waiting.contains(&row.id) {
            text = format!("● {text}");
        }
        model.rows.push((row.id.clone(), text));
    }
    model
}

fn menu(app: &AppHandle, model: &Model) -> tauri::Result<Menu<tauri::Wry>> {
    let connected = hub(app).current().is_some();
    let mut menu = MenuBuilder::new(app);
    if connected {
        if model.rows.is_empty() {
            menu = menu.item(
                &MenuItemBuilder::with_id("none", "No live sessions")
                    .enabled(false)
                    .build(app)?,
            );
        }
        for (id, text) in &model.rows {
            menu = menu.text(format!("session:{id}"), text);
        }
        if model.more > 0 {
            menu = menu.text("sessions", format!("{} more…", model.more));
        }
        menu = menu.separator().text("ask", "Ask something…");
    }
    menu = menu.text(
        "console",
        if model.who.is_some() {
            "Open the console"
        } else {
            "Connect…"
        },
    );
    if let Some(who) = &model.who {
        menu = menu.separator().item(
            &MenuItemBuilder::with_id("who", who)
                .enabled(false)
                .build(app)?,
        );
    }
    let mut settings = SubmenuBuilder::new(app, "Settings")
        .item(
            &CheckMenuItemBuilder::with_id("pref:open_at_login", "Open at login")
                .checked(model.open_at_login)
                .build(app)?,
        )
        .item(
            &CheckMenuItemBuilder::with_id("pref:quick_ask", "Quick ask with ⌥Space")
                .checked(model.quick_ask)
                .build(app)?,
        );
    if model.updates {
        settings = settings.item(
            &CheckMenuItemBuilder::with_id("pref:auto_update", "Update automatically")
                .checked(model.auto_update)
                .build(app)?,
        );
    }
    let settings = settings.build()?;
    menu = menu
        .separator()
        .item(&settings)
        .text("update-check", "Check for updates…");
    if let Some(version) = &model.update {
        menu = menu.text("update-restart", format!("Restart to update to {version}"));
    }
    if model.who.is_some() {
        menu = menu.text("sign-out", "Sign out");
    }
    menu.separator().text("quit", "Quit Arbetern").build()
}

pub fn build(app: &AppHandle) -> tauri::Result<()> {
    let model = model(app);
    TrayIconBuilder::with_id(TRAY)
        .icon_templated(Image::from_bytes(ICON)?)
        .tooltip("Arbetern")
        .menu(&menu(app, &model)?)
        .show_menu_on_left_click(true)
        .build(app)?;
    *lock(&hub(app).tray) = format!("{model:?}");
    Ok(())
}

/// Rebuilds the menu bar item's menu when what it shows has changed.
pub fn refresh(app: &AppHandle) {
    let Some(tray) = app.tray_by_id(TRAY) else {
        return;
    };
    let model = model(app);
    let signature = format!("{model:?}");
    {
        let mut shown = lock(&hub(app).tray);
        if *shown == signature {
            return;
        }
        *shown = signature;
    }
    match menu(app, &model) {
        Ok(menu) => {
            if let Err(e) = tray.set_menu(Some(menu)) {
                log::warn!("the menu bar item could not be updated: {e}");
            }
        }
        Err(e) => log::warn!("the menu bar item could not be built: {e}"),
    }
}
