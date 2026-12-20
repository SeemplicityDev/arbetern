use std::{
    collections::HashMap,
    path::PathBuf,
    sync::{
        Arc, Mutex, MutexGuard, PoisonError,
        atomic::{AtomicBool, AtomicU32, Ordering},
    },
};

use arbetern_core::{Canceller, Connections, Host, KeychainStore, TokenStore};
use serde::Serialize;
use tauri::{AppHandle, Manager};

use crate::{conn::Conn, prefs, update};

pub const KEYCHAIN_SERVICE: &str = "io.github.justmike1.arbetern";

/// What the connect window is asked to show next.
#[derive(Clone, Debug, Serialize)]
pub struct Offer {
    pub kind: &'static str,
    pub host: String,
    pub title: String,
    pub detail: String,
}

/// A console window and what it shows.
pub struct Shown {
    pub authority: String,
    pub viewing: Option<String>,
    pub ask: bool,
}

/// The state every part of the app shares.
pub struct Hub {
    pub version: String,
    pub http: reqwest::Client,
    pub store: Arc<dyn TokenStore>,
    pub connections: Mutex<Connections>,
    pub conns: Mutex<HashMap<String, Arc<Conn>>>,
    pub activating: tokio::sync::Mutex<()>,
    pub shown: Mutex<HashMap<String, Shown>>,
    pub focused: Mutex<Option<String>>,
    pub offer: Mutex<Option<Offer>>,
    /// The authority of a link the connect window asks about and the person has not answered.
    pub link: Mutex<Option<String>>,
    pub after_sign_in: Mutex<Option<(String, String)>>,
    /// The waiting browser sign-in and the number of its attempt.
    pub sign_in: Mutex<Option<(u32, Canceller)>>,
    pub activations: AtomicU32,
    pub taps: Mutex<HashMap<i32, (String, String)>>,
    pub prefs: prefs::Store,
    pub update: update::Pending,
    pub tray: Mutex<String>,
    pub quitting: AtomicBool,
    pub smoke: Option<PathBuf>,
    pub smoke_opened: Mutex<Vec<String>>,
    counter: AtomicU32,
}

impl Hub {
    pub fn new(
        app: &AppHandle,
        smoke: Option<crate::smoke::Smoke>,
    ) -> Result<Hub, Box<dyn std::error::Error>> {
        let version = app.package_info().version.to_string();
        let (data, config, store): (PathBuf, PathBuf, Arc<dyn TokenStore>) = match &smoke {
            Some(smoke) => (smoke.scratch.clone(), smoke.scratch.clone(), smoke.store()?),
            None => (
                app.path().app_data_dir()?,
                app.path().app_config_dir()?,
                Arc::new(KeychainStore::new(KEYCHAIN_SERVICE)),
            ),
        };
        Ok(Hub {
            http: arbetern_core::http_client(&version)?,
            version,
            store,
            connections: Mutex::new(Connections::load(data.join("connections.json"))?),
            conns: Mutex::default(),
            activating: tokio::sync::Mutex::new(()),
            shown: Mutex::default(),
            focused: Mutex::default(),
            offer: Mutex::default(),
            link: Mutex::default(),
            after_sign_in: Mutex::default(),
            sign_in: Mutex::default(),
            activations: AtomicU32::new(0),
            taps: Mutex::default(),
            prefs: prefs::Store::load(config.join("settings.json")),
            update: update::Pending::default(),
            tray: Mutex::default(),
            quitting: AtomicBool::new(false),
            smoke: smoke.map(|smoke| smoke.report),
            smoke_opened: Mutex::default(),
            counter: AtomicU32::new(0),
        })
    }

    pub fn next(&self) -> u32 {
        self.counter.fetch_add(1, Ordering::Relaxed) + 1
    }

    /// The connection the menu bar item and new windows belong to.
    pub fn current(&self) -> Option<Arc<Conn>> {
        let authority = lock(&self.connections).current()?.host.authority();
        lock(&self.conns)
            .get(&authority)
            .filter(|conn| conn.is_running())
            .cloned()
    }

    pub fn current_host(&self) -> Option<Host> {
        lock(&self.connections).current().map(|c| c.host.clone())
    }
}

pub fn hub(app: &AppHandle) -> &Hub {
    app.state::<Hub>().inner()
}

/// Locks without giving up on a poisoned mutex: the data is plain state that stays usable.
pub fn lock<T>(mutex: &Mutex<T>) -> MutexGuard<'_, T> {
    mutex.lock().unwrap_or_else(PoisonError::into_inner)
}
