//! Connections, sign-in, tokens, API and stream client of the Arbetern desktop app.

pub mod api;
pub mod connections;
mod error;
pub mod host;
pub mod inbox;
pub mod links;
pub mod origin;
pub mod pkce;
pub mod settings;
pub mod signin;
pub mod stream;
pub mod tokens;

pub use api::{AuthState, Client, Device, Forwarded, Identity, Person, http_client};
pub use connections::{Connection, Connections};
pub use error::{Error, Result};
pub use host::{Host, HostError};
pub use inbox::{Inbox, Notice, Notification, Preferences, Verdict, Waiting};
pub use links::{Link, LinkError};
pub use origin::{PageRequest, PageResponse, Route};
pub use pkce::Pkce;
pub use settings::{DesktopSettings, Incompatible, ServerSettings};
pub use signin::{Approval, Canceller, SignIn};
pub use stream::{
    Closed, Frame, FrameTooLarge, SseParser, StreamEvent, StreamOptions, StreamStatus,
    Subscription, Topic,
};
pub use tokens::{MemoryStore, Secret, TokenStore};

#[cfg(feature = "keychain")]
pub use tokens::KeychainStore;

/// Bridge version this app speaks.
pub const BRIDGE_VERSION: u32 = 1;
/// Scheme of links that open the app.
pub const LINK_SCHEME: &str = "arbetern";
/// Scheme the console is served under inside the app.
pub const CONSOLE_SCHEME: &str = "arbetern-console";
/// Platform name sent to the server.
pub const PLATFORM: &str = if cfg!(target_os = "windows") {
    "windows"
} else if cfg!(target_os = "linux") {
    "linux"
} else {
    "macos"
};
