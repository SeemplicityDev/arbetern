use arbetern_core::Link;
use tauri::AppHandle;
use tauri_plugin_deep_link::DeepLinkExt as _;

use crate::{
    conn,
    hub::{Offer, hub, lock},
    windows,
};

/// Listens for `arbetern://` links, the one that started the app included.
pub fn init(app: &AppHandle) {
    let handle = app.clone();
    app.deep_link().on_open_url(move |event| {
        for url in event.urls() {
            open(&handle, url.as_str());
        }
    });
    if let Ok(Some(urls)) = app.deep_link().get_current() {
        for url in urls {
            open(app, url.as_str());
        }
    }
}

/// Opens a link in a saved deployment; a link to any other host is only shown and asked about.
pub fn open(app: &AppHandle, text: &str) {
    let link = match Link::parse(text) {
        Ok(link) => link,
        Err(e) => {
            log::warn!("a link was ignored: {e}");
            return;
        }
    };
    let hub = hub(app);
    let saved = lock(&hub.connections)
        .find_authority(&link.host.authority())
        .map(|c| c.host.clone());
    let Some(host) = saved else {
        let host = link.host.to_string();
        *lock(&hub.link) = Some(link.host.authority());
        *lock(&hub.after_sign_in) = Some((link.host.authority(), link.path));
        let offer = Offer {
            kind: "link",
            title: format!("A link wants to open {host}"),
            detail: "This app is not connected to that deployment. Connect only if you know the address; nothing is sent there until you continue.".to_owned(),
            host,
        };
        windows::show_connect(app, Some(offer));
        return;
    };
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        if let Err(failure) = conn::activate(&app, &host, Some(&link.path), true).await {
            *lock(&crate::hub::hub(&app).after_sign_in) = Some((host.authority(), link.path));
            windows::show_connect(&app, Some(failure.offer()));
        }
    });
}

/// A second start of the app only brings the running one forward; links in its arguments reach `init`'s listener.
pub fn second_instance(app: &AppHandle, arguments: &[String]) {
    if !arguments.iter().any(|a| a.starts_with("arbetern://")) {
        windows::reopen(app);
    }
}
