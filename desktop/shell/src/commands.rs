use arbetern_core::AuthState;
use serde::Serialize;
use tauri::AppHandle;

use crate::{
    conn::{self, Failure},
    hub::{Offer, hub, lock},
    windows,
};

#[derive(Serialize)]
pub struct Saved {
    host: String,
    label: String,
    person: String,
    email: String,
    current: bool,
}

#[derive(Serialize)]
pub struct ConnectState {
    version: String,
    connections: Vec<Saved>,
    offer: Option<Offer>,
}

#[derive(Serialize)]
pub struct Checked {
    host: String,
    name: String,
    signed_in: bool,
}

/// What the connect window shows: the saved connections and anything the app wants said.
#[tauri::command]
pub fn connect_state(app: AppHandle) -> ConnectState {
    let hub = hub(&app);
    let saved = lock(&hub.connections);
    let current = saved.current().map(|c| c.host.clone());
    ConnectState {
        version: hub.version.clone(),
        connections: saved
            .list()
            .iter()
            .map(|c| Saved {
                host: c.host.to_string(),
                label: c.label.clone(),
                person: c.person.clone(),
                email: c.email.clone(),
                current: current.as_ref() == Some(&c.host),
            })
            .collect(),
        offer: lock(&hub.offer).take(),
    }
}

/// Checks a typed address without sending anything but the request for its open settings.
#[tauri::command]
pub async fn check_host(app: AppHandle, address: String) -> Result<Checked, Failure> {
    let host = conn::parse_host(&app, &address)?;
    let server = conn::check(&app, &host).await?;
    let signed_in = lock(&hub(&app).conns)
        .get(&host.authority())
        .is_some_and(|c| c.client.state() == AuthState::SignedIn);
    Ok(Checked {
        host: host.to_string(),
        name: server.header,
        signed_in,
    })
}

/// Signs in through the default browser and opens the console when the browser hands back.
#[tauri::command]
pub async fn sign_in(app: AppHandle, host: String) -> Result<(), Failure> {
    let host = conn::parse_host(&app, &host)?;
    let authority = host.authority();
    let conn = conn::open(&app, &host).await?;
    let signed_in = async {
        let attempt = conn.client.begin_sign_in(&device_name()).await?;
        if let Some(earlier) = lock(&hub(&app).sign_in).replace(attempt.canceller()) {
            earlier.cancel();
        }
        log::info!("signing in to {authority} through the browser");
        if !windows::open_external(&app, attempt.browser_url().as_str()) {
            attempt.canceller().cancel();
        }
        let outcome = attempt.complete().await;
        lock(&hub(&app).sign_in).take();
        outcome
    };
    if let Err(e) = signed_in.await {
        conn::discard(&app, &conn);
        return Err(conn::explain(&app, &host.to_string(), &e));
    }
    let path = lock(&hub(&app).after_sign_in)
        .take()
        .filter(|(wanted, _)| *wanted == authority)
        .map(|(_, path)| path);
    conn::activate(&app, &host, path.as_deref(), true).await
}

#[tauri::command]
pub fn cancel_sign_in(app: AppHandle) {
    if let Some(attempt) = lock(&hub(&app).sign_in).take() {
        attempt.cancel();
    }
}

/// Opens a saved connection, or says why it cannot be opened.
#[tauri::command]
pub async fn open_connection(app: AppHandle, host: String) -> Result<(), Failure> {
    let host = conn::parse_host(&app, &host)?;
    let path = lock(&hub(&app).after_sign_in)
        .take()
        .filter(|(wanted, _)| *wanted == host.authority())
        .map(|(_, path)| path);
    conn::activate(&app, &host, path.as_deref(), true).await
}

/// Signs a saved connection out and removes it.
#[tauri::command]
pub async fn forget_connection(app: AppHandle, host: String) -> Result<(), Failure> {
    let host = conn::parse_host(&app, &host)?;
    conn::forget(&app, &host).await
}

fn device_name() -> String {
    std::process::Command::new("/usr/sbin/scutil")
        .args(["--get", "ComputerName"])
        .output()
        .ok()
        .filter(|output| output.status.success())
        .and_then(|output| String::from_utf8(output.stdout).ok())
        .map(|name| name.trim().to_owned())
        .filter(|name| !name.is_empty())
        .unwrap_or_else(|| "Mac".to_owned())
}
