use std::time::Duration;

use serde::Deserialize;

use crate::BRIDGE_VERSION;
use crate::api::{api_error, read_limited};
use crate::error::{Error, Result};
use crate::host::Host;

const SETTINGS_TIMEOUT: Duration = Duration::from_secs(15);
const SETTINGS_LIMIT: usize = 1 << 20;

/// What `GET /api/settings` answers.
#[derive(Clone, Debug, Default, Deserialize, PartialEq, Eq)]
pub struct ServerSettings {
    #[serde(default)]
    pub header: String,
    #[serde(default)]
    pub version: String,
    #[serde(default)]
    pub projects: bool,
    #[serde(default)]
    pub desktop: Option<DesktopSettings>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq, Eq)]
pub struct DesktopSettings {
    #[serde(default)]
    pub signin: bool,
    #[serde(default)]
    pub min_version: String,
    #[serde(default)]
    pub bridge: u32,
}

/// Why this app cannot work with a server.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum Incompatible {
    #[error("this server does not offer the desktop app")]
    Unsupported,
    #[error("desktop sign-in is turned off on this server")]
    SignInOff,
    #[error("this server speaks bridge version {server}, this app version {BRIDGE_VERSION}")]
    Bridge { server: u32 },
    #[error("this server needs version {min} of the app or newer")]
    AppTooOld { min: String },
}

/// Checks sign-in, bridge version and the oldest accepted app version.
pub fn check(settings: &ServerSettings, app_version: &str) -> Result<(), Incompatible> {
    let Some(desktop) = &settings.desktop else {
        return Err(Incompatible::Unsupported);
    };
    if !desktop.signin {
        return Err(Incompatible::SignInOff);
    }
    if desktop.bridge != BRIDGE_VERSION {
        return Err(Incompatible::Bridge {
            server: desktop.bridge,
        });
    }
    if !at_least(app_version, &desktop.min_version) {
        return Err(Incompatible::AppTooOld {
            min: desktop.min_version.clone(),
        });
    }
    Ok(())
}

/// Compares dotted numeric versions; an empty `min` accepts everything, an unreadable one nothing.
pub fn at_least(version: &str, min: &str) -> bool {
    if min.trim().is_empty() {
        return true;
    }
    let (Some(have), Some(need)) = (numbers(version), numbers(min)) else {
        return false;
    };
    let width = have.len().max(need.len());
    let padded = |parts: &[u64]| {
        (0..width)
            .map(|i| parts.get(i).copied().unwrap_or(0))
            .collect::<Vec<_>>()
    };
    padded(&have) >= padded(&need)
}

fn numbers(version: &str) -> Option<Vec<u64>> {
    let text = version.trim();
    let text = text.strip_prefix('v').unwrap_or(text);
    let text = text.split(['-', '+']).next().unwrap_or_default();
    if text.is_empty() {
        return None;
    }
    text.split('.')
        .map(|part| part.parse::<u64>().ok())
        .collect()
}

/// Reads a server's settings; sends no credentials.
pub async fn fetch(http: &reqwest::Client, host: &Host) -> Result<ServerSettings> {
    let response = http
        .get(host.url("/api/settings", None))
        .timeout(SETTINGS_TIMEOUT)
        .send()
        .await?;
    let status = response.status();
    let body = read_limited(response, SETTINGS_LIMIT).await?;
    if !status.is_success() {
        return Err(api_error(status.as_u16(), &body));
    }
    serde_json::from_slice(&body)
        .map_err(|_| Error::Protocol("this does not look like an arbetern server".to_owned()))
}

/// `fetch` followed by `check`.
pub async fn connect(
    http: &reqwest::Client,
    host: &Host,
    app_version: &str,
) -> Result<ServerSettings> {
    let settings = fetch(http, host).await?;
    check(&settings, app_version)?;
    Ok(settings)
}
