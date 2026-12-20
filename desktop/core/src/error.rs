use std::error::Error as _;

use crate::host::HostError;
use crate::links::LinkError;
use crate::settings::Incompatible;

/// Everything the core fails with; no variant carries a token.
#[derive(Debug, thiserror::Error)]
pub enum Error {
    #[error(transparent)]
    Host(#[from] HostError),
    #[error(transparent)]
    Link(#[from] LinkError),
    #[error(transparent)]
    Incompatible(#[from] Incompatible),
    #[error("this device is not signed in")]
    SignedOut,
    #[error("the sign-in was cancelled")]
    Cancelled,
    #[error("the sign-in was not finished in time")]
    TimedOut,
    #[error("cannot reach the server: {0}")]
    Network(String),
    #[error("the server answered {status}: {message}")]
    Api { status: u16, message: String },
    #[error("unexpected answer from the server: {0}")]
    Protocol(String),
    #[error("token store: {0}")]
    Store(String),
    #[error(transparent)]
    Io(#[from] std::io::Error),
}

pub type Result<T, E = Error> = std::result::Result<T, E>;

impl From<reqwest::Error> for Error {
    fn from(err: reqwest::Error) -> Self {
        let err = err.without_url();
        if err.is_timeout() {
            return Error::Network("the server took too long to answer".to_owned());
        }
        let mut text = err.to_string();
        let mut source = err.source();
        while let Some(cause) = source {
            text.push_str(": ");
            text.push_str(&cause.to_string());
            source = cause.source();
        }
        Error::Network(text)
    }
}
