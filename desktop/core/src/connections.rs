use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};

use crate::error::Result;
use crate::host::Host;

/// One saved server; nothing here is a secret.
#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub struct Connection {
    pub host: Host,
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub person: String,
    #[serde(default)]
    pub email: String,
    #[serde(default)]
    pub inbox_cursor: Option<i64>,
    /// Unix seconds.
    #[serde(default)]
    pub last_used: u64,
}

impl Connection {
    pub fn new(host: Host) -> Connection {
        Connection {
            host,
            label: String::new(),
            person: String::new(),
            email: String::new(),
            inbox_cursor: None,
            last_used: 0,
        }
    }
}

#[derive(Debug, Default, Deserialize, Serialize)]
struct Saved {
    #[serde(default)]
    current: Option<Host>,
    #[serde(default)]
    connections: Vec<Connection>,
}

/// The saved connection list; every change is written to its file at once.
#[derive(Debug)]
pub struct Connections {
    file: PathBuf,
    saved: Saved,
}

impl Connections {
    /// Reads the list; a missing or unreadable file gives an empty one.
    pub fn load(file: impl Into<PathBuf>) -> Result<Connections> {
        let file = file.into();
        let saved = match fs::read(&file) {
            Ok(bytes) => serde_json::from_slice(&bytes).unwrap_or_else(|err| {
                tracing::warn!(file = %file.display(), error = %err, "the connection list is unreadable; starting empty");
                Saved::default()
            }),
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => Saved::default(),
            Err(err) => return Err(err.into()),
        };
        Ok(Connections { file, saved })
    }

    pub fn list(&self) -> &[Connection] {
        &self.saved.connections
    }

    pub fn get(&self, host: &Host) -> Option<&Connection> {
        self.saved
            .connections
            .iter()
            .find(|connection| connection.host == *host)
    }

    /// The saved connection a link's `name[:port]` refers to.
    pub fn find_authority(&self, authority: &str) -> Option<&Connection> {
        self.saved
            .connections
            .iter()
            .find(|connection| connection.host.authority().eq_ignore_ascii_case(authority))
    }

    /// The connection the app opens with.
    pub fn current(&self) -> Option<&Connection> {
        let host = self.saved.current.as_ref()?;
        self.get(host)
    }

    pub fn set_current(&mut self, host: Option<&Host>) -> Result<()> {
        self.saved.current = host.filter(|host| self.get(host).is_some()).cloned();
        self.save()
    }

    /// Adds a connection, or replaces the one of the same host.
    pub fn upsert(&mut self, connection: Connection) -> Result<()> {
        match self
            .saved
            .connections
            .iter_mut()
            .find(|known| known.host == connection.host)
        {
            Some(known) => *known = connection,
            None => self.saved.connections.push(connection),
        }
        self.save()
    }

    /// Changes one connection in place; false when the host is not saved.
    pub fn update(&mut self, host: &Host, change: impl FnOnce(&mut Connection)) -> Result<bool> {
        let Some(known) = self
            .saved
            .connections
            .iter_mut()
            .find(|known| known.host == *host)
        else {
            return Ok(false);
        };
        change(known);
        known.host = host.clone();
        self.save()?;
        Ok(true)
    }

    pub fn remove(&mut self, host: &Host) -> Result<bool> {
        let before = self.saved.connections.len();
        self.saved.connections.retain(|known| known.host != *host);
        if self.saved.current.as_ref() == Some(host) {
            self.saved.current = None;
        }
        self.save()?;
        Ok(self.saved.connections.len() != before)
    }

    fn save(&self) -> Result<()> {
        let bytes = serde_json::to_vec_pretty(&self.saved).map_err(std::io::Error::other)?;
        if let Some(folder) = self
            .file
            .parent()
            .filter(|folder| !folder.as_os_str().is_empty())
        {
            create_private_dir(folder)?;
        }
        let mut name = self.file.file_name().unwrap_or_default().to_os_string();
        name.push(format!(".{}.tmp", std::process::id()));
        let scratch = self.file.with_file_name(name);
        let written =
            write_private(&scratch, &bytes).and_then(|()| fs::rename(&scratch, &self.file));
        if written.is_err() {
            let _ = fs::remove_file(&scratch);
        }
        Ok(written?)
    }
}

#[cfg(unix)]
fn create_private_dir(folder: &Path) -> std::io::Result<()> {
    use std::os::unix::fs::DirBuilderExt;
    fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(folder)
}

#[cfg(not(unix))]
fn create_private_dir(folder: &Path) -> std::io::Result<()> {
    fs::create_dir_all(folder)
}

fn write_private(file: &Path, bytes: &[u8]) -> std::io::Result<()> {
    let mut options = fs::OpenOptions::new();
    options.write(true).create(true).truncate(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    let mut out = options.open(file)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        out.set_permissions(fs::Permissions::from_mode(0o600))?;
    }
    out.write_all(bytes)?;
    out.sync_all()
}
