use arbetern_core::Notification;
use objc2::MainThreadMarker;
use objc2_app_kit::NSApplication;
use objc2_foundation::NSString;
use tauri::AppHandle;
use tauri_plugin_notification::NotificationExt as _;

use crate::{
    hub::{hub, lock},
    windows,
};

const KEPT_TAPS: usize = 64;

/// Opens the session of a notification when the person clicks it.
pub fn init(app: &AppHandle) {
    let handle = app.clone();
    let listening = app.notification().on_action(move |action| {
        if action.action_id() != "tap" {
            return;
        }
        let Some(id) = action.notification().map(|n| n.id()) else {
            return;
        };
        let Some((authority, path)) = lock(&hub(&handle).taps).remove(&id) else {
            return;
        };
        let conn = lock(&hub(&handle).conns).get(&authority).cloned();
        match conn {
            Some(conn) => windows::open_path(&handle, &conn, &path),
            None => windows::reopen(&handle),
        }
    });
    if let Err(e) = listening {
        log::warn!("clicks on notifications will not be heard: {e}");
    }
}

/// Shows a banner for a notice the inbox decided to announce.
pub fn show(app: &AppHandle, authority: &str, notice: &Notification) {
    let hub = hub(app);
    if hub.smoke.is_some() {
        return;
    }
    let id = i32::try_from(hub.next()).unwrap_or(i32::MAX);
    {
        let mut taps = lock(&hub.taps);
        if taps.len() >= KEPT_TAPS
            && let Some(oldest) = taps.keys().min().copied()
        {
            taps.remove(&oldest);
        }
        taps.insert(id, (authority.to_owned(), notice.path.clone()));
    }
    let shown = app
        .notification()
        .builder()
        .id(id)
        .title(&notice.title)
        .body(&notice.body)
        .show();
    if let Err(e) = shown {
        log::warn!("a notification could not be shown: {e}");
    }
}

/// Puts the number of approvals and shares not opened yet on the dock icon.
pub fn badge(app: &AppHandle) {
    let hub = hub(app);
    if hub.smoke.is_some() {
        return;
    }
    let count: usize = lock(&hub.conns)
        .values()
        .map(|conn| lock(&conn.inbox).badge())
        .sum();
    let done = app.run_on_main_thread(move || {
        let Some(main) = MainThreadMarker::new() else {
            return;
        };
        let label = (count > 0).then(|| NSString::from_str(&count.to_string()));
        NSApplication::sharedApplication(main)
            .dockTile()
            .setBadgeLabel(label.as_deref());
    });
    if let Err(e) = done {
        log::debug!("the dock badge could not be set: {e}");
    }
}
