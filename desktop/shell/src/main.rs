#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod bridge;
mod commands;
mod conn;
mod hub;
mod links;
mod menu;
mod notify;
mod origin;
mod prefs;
mod smoke;
mod streams;
mod tray;
mod update;
mod windows;

use std::sync::atomic::Ordering;

use tauri::{App, Manager, RunEvent};
use tauri_plugin_global_shortcut::ShortcutState;
use tauri_plugin_log::{Target, TargetKind};
use tauri_plugin_window_state::StateFlags;

use crate::hub::{Hub, hub};

fn window_state() -> tauri::plugin::TauriPlugin<tauri::Wry> {
    tauri_plugin_window_state::Builder::new()
        .with_state_flags(
            StateFlags::SIZE
                | StateFlags::POSITION
                | StateFlags::MAXIMIZED
                | StateFlags::FULLSCREEN,
        )
        .with_denylist(&[windows::CONNECT])
        // Every console window shares one remembered frame, and every session window another.
        .map_label(|label| {
            if label.starts_with(windows::SESSION_PREFIX) {
                "session"
            } else if label.starts_with(windows::CONSOLE_PREFIX) {
                "console"
            } else {
                label
            }
        })
        .build()
}

fn logging() -> tauri::plugin::TauriPlugin<tauri::Wry> {
    let mut targets = vec![Target::new(TargetKind::LogDir {
        file_name: Some("arbetern".into()),
    })];
    if cfg!(debug_assertions) {
        targets.push(Target::new(TargetKind::Stdout));
    }
    tauri_plugin_log::Builder::new()
        .targets(targets)
        .level(log::LevelFilter::Info)
        .max_file_size(2 * 1024 * 1024)
        .build()
}

fn setup(app: &mut App, smoke: Option<smoke::Smoke>) -> Result<(), Box<dyn std::error::Error>> {
    let handle = app.handle().clone();
    let smoke_host = smoke.as_ref().map(|smoke| smoke.host.clone());
    app.manage(Hub::new(&handle, smoke)?);
    log::info!("Arbetern {} started", hub(&handle).version);
    #[cfg(debug_assertions)]
    if let Some(host) = smoke_host {
        app.set_activation_policy(tauri::ActivationPolicy::Accessory);
        update::register(&handle);
        smoke::start(&handle, host);
        return Ok(());
    }
    #[cfg(not(debug_assertions))]
    let _ = smoke_host;
    tray::build(&handle)?;
    notify::init(&handle);
    prefs::apply(&handle);
    update::init(&handle);
    links::init(&handle);
    let background = std::env::args().any(|argument| argument == prefs::BACKGROUND_ARG);
    tauri::async_runtime::spawn(conn::start_up(handle, background));
    Ok(())
}

fn main() {
    let smoke = smoke::from_env();
    let mut builder = tauri::Builder::default();
    if smoke.is_none() {
        builder = builder
            .plugin(tauri_plugin_single_instance::init(
                |app, arguments, _directory| links::second_instance(app, &arguments),
            ))
            .plugin(window_state());
    }
    let app = builder
        .plugin(logging())
        .plugin(tauri_plugin_deep_link::init())
        .plugin(
            tauri_plugin_opener::Builder::new()
                .open_js_links_on_click(false)
                .build(),
        )
        .plugin(tauri_plugin_clipboard_manager::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_dialog::init())
        .plugin(
            tauri_plugin_autostart::Builder::new()
                .arg(prefs::BACKGROUND_ARG)
                .build(),
        )
        .plugin(
            tauri_plugin_global_shortcut::Builder::new()
                .with_handler(|app, shortcut, event| {
                    if event.state() == ShortcutState::Pressed
                        && *shortcut == prefs::quick_ask_shortcut()
                    {
                        windows::ask(app);
                    }
                })
                .build(),
        )
        .register_asynchronous_uri_scheme_protocol(arbetern_core::CONSOLE_SCHEME, origin::handle)
        .invoke_handler(tauri::generate_handler![
            commands::connect_state,
            commands::check_host,
            commands::sign_in,
            commands::cancel_sign_in,
            commands::open_connection,
            commands::forget_connection,
        ])
        .menu(menu::build)
        .on_menu_event(menu::on_event)
        .setup(move |app| setup(app, smoke))
        .build(tauri::generate_context!())
        .expect("the app could not start");

    app.run(|app, event| match event {
        // Closing the last window leaves the app in the menu bar.
        RunEvent::ExitRequested {
            code: None, api, ..
        } => {
            if !hub(app).quitting.load(Ordering::SeqCst) && hub(app).smoke.is_none() {
                api.prevent_exit();
            }
        }
        RunEvent::Reopen {
            has_visible_windows: false,
            ..
        } => windows::reopen(app),
        RunEvent::WindowEvent { label, event, .. } => windows::on_event(app, &label, &event),
        RunEvent::Exit => {
            update::install(app);
        }
        _ => {}
    });
}
