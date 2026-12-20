use std::collections::HashMap;
use std::fmt;
use std::sync::{Mutex, PoisonError};

use crate::error::Result;
use crate::host::Host;

/// A token; its value never reaches Debug output.
#[derive(Clone, PartialEq, Eq)]
pub struct Secret(String);

impl Secret {
    pub fn new(value: impl Into<String>) -> Secret {
        Secret(value.into())
    }

    pub fn expose(&self) -> &str {
        &self.0
    }
}

impl fmt::Debug for Secret {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("Secret(..)")
    }
}

/// Where refresh tokens live, one per host; calls may block.
pub trait TokenStore: Send + Sync + 'static {
    fn load(&self, host: &Host) -> Result<Option<Secret>>;
    fn save(&self, host: &Host, token: &Secret) -> Result<()>;
    fn delete(&self, host: &Host) -> Result<()>;
}

/// A store that forgets everything when dropped.
#[derive(Default)]
pub struct MemoryStore {
    tokens: Mutex<HashMap<String, Secret>>,
}

impl MemoryStore {
    pub fn new() -> MemoryStore {
        MemoryStore::default()
    }
}

impl TokenStore for MemoryStore {
    fn load(&self, host: &Host) -> Result<Option<Secret>> {
        let tokens = self.tokens.lock().unwrap_or_else(PoisonError::into_inner);
        Ok(tokens.get(&host.to_string()).cloned())
    }

    fn save(&self, host: &Host, token: &Secret) -> Result<()> {
        let mut tokens = self.tokens.lock().unwrap_or_else(PoisonError::into_inner);
        tokens.insert(host.to_string(), token.clone());
        Ok(())
    }

    fn delete(&self, host: &Host) -> Result<()> {
        let mut tokens = self.tokens.lock().unwrap_or_else(PoisonError::into_inner);
        tokens.remove(&host.to_string());
        Ok(())
    }
}

#[cfg(feature = "keychain")]
pub use keychain::KeychainStore;

#[cfg(feature = "keychain")]
mod keychain {
    use keyring::{Entry, Error as KeyringError};

    use super::{Secret, TokenStore};
    use crate::error::{Error, Result};
    use crate::host::Host;

    /// The platform credential store (the macOS Keychain), one entry per host under `service`.
    pub struct KeychainStore {
        service: String,
    }

    impl KeychainStore {
        pub fn new(service: impl Into<String>) -> KeychainStore {
            KeychainStore {
                service: service.into(),
            }
        }

        fn entry(&self, host: &Host) -> Result<Entry> {
            Entry::new(&self.service, &host.to_string()).map_err(store_error)
        }
    }

    fn store_error(err: KeyringError) -> Error {
        match err {
            // This variant carries the stored bytes.
            KeyringError::BadEncoding(_) => Error::Store("the stored value is not text".to_owned()),
            other => Error::Store(other.to_string()),
        }
    }

    impl TokenStore for KeychainStore {
        fn load(&self, host: &Host) -> Result<Option<Secret>> {
            match self.entry(host)?.get_password() {
                Ok(value) => Ok(Some(Secret::new(value))),
                Err(KeyringError::NoEntry) => Ok(None),
                Err(err) => Err(store_error(err)),
            }
        }

        fn save(&self, host: &Host, token: &Secret) -> Result<()> {
            self.entry(host)?
                .set_password(token.expose())
                .map_err(store_error)
        }

        fn delete(&self, host: &Host) -> Result<()> {
            match self.entry(host)?.delete_credential() {
                Ok(()) | Err(KeyringError::NoEntry) => Ok(()),
                Err(err) => Err(store_error(err)),
            }
        }
    }
}
