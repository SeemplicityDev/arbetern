use std::{fs, path::PathBuf, sync::Mutex};

use serde::{Deserialize, Serialize};
use tauri::AppHandle;
use tauri_plugin_autostart::ManagerExt as _;
use tauri_plugin_global_shortcut::{Code, GlobalShortcutExt as _, Modifiers, Shortcut};

use crate::hub::{hub, lock};

/// Passed by the login item so the app starts in the menu bar without a window.
pub const BACKGROUND_ARG: &str = "--background";

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(default)]
pub struct Prefs {
    pub open_at_login: bool,
    pub quick_ask: bool,
    pub auto_update: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub theme: Option<String>,
}

impl Default for Prefs {
    fn default() -> Self {
        Prefs {
            open_at_login: false,
            quick_ask: false,
            auto_update: true,
            theme: None,
        }
    }
}

pub struct Store {
    file: PathBuf,
    value: Mutex<Prefs>,
}

impl Store {
    pub fn load(file: PathBuf) -> Store {
        let value = fs::read(&file)
            .ok()
            .and_then(|body| serde_json::from_slice(&body).ok())
            .unwrap_or_default();
        Store {
            file,
            value: Mutex::new(value),
        }
    }

    pub fn get(&self) -> Prefs {
        lock(&self.value).clone()
    }

    pub fn change(&self, change: impl FnOnce(&mut Prefs)) {
        let prefs = {
            let mut value = lock(&self.value);
            change(&mut value);
            value.clone()
        };
        if let Err(e) = self.save(&prefs) {
            log::warn!("the settings could not be saved: {e}");
        }
    }

    fn save(&self, prefs: &Prefs) -> std::io::Result<()> {
        if let Some(dir) = self.file.parent() {
            fs::create_dir_all(dir)?;
        }
        let draft = self.file.with_extension("json.tmp");
        fs::write(&draft, serde_json::to_vec_pretty(prefs)?)?;
        fs::rename(draft, &self.file)
    }
}

pub fn quick_ask_shortcut() -> Shortcut {
    Shortcut::new(Some(Modifiers::ALT), Code::Space)
}

/// Brings the login item and the shortcut in line with the saved settings.
pub fn apply(app: &AppHandle) {
    let prefs = hub(app).prefs.get();
    let login = app.autolaunch();
    if login.is_enabled().unwrap_or(false) != prefs.open_at_login {
        let done = if prefs.open_at_login {
            login.enable()
        } else {
            login.disable()
        };
        if let Err(e) = done {
            log::warn!("the login item could not be changed: {e}");
            hub(app)
                .prefs
                .change(|p| p.open_at_login = !prefs.open_at_login);
        }
    }
    let shortcuts = app.global_shortcut();
    let shortcut = quick_ask_shortcut();
    if shortcuts.is_registered(shortcut) != prefs.quick_ask {
        let done = if prefs.quick_ask {
            shortcuts.register(shortcut)
        } else {
            shortcuts.unregister(shortcut)
        };
        if let Err(e) = done {
            log::warn!("the quick ask shortcut could not be changed: {e}");
            hub(app).prefs.change(|p| p.quick_ask = !prefs.quick_ask);
        }
    }
}
