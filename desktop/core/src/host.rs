use std::fmt;
use std::str::FromStr;

use serde::{Deserialize, Deserializer, Serialize, Serializer};
use url::Url;

use crate::CONSOLE_SCHEME;

#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
pub enum HostError {
    #[error("enter a server address like arbetern.example.com")]
    Invalid,
    #[error("only https is accepted, except for localhost")]
    Insecure,
}

/// One arbetern server: scheme, name and port, nothing else.
#[derive(Clone, PartialEq, Eq, Hash)]
pub struct Host {
    name: String,
    port: Option<u16>,
    secure: bool,
}

impl Host {
    /// Accepts `name[:port]`, optionally with `https://`, or `http://` for localhost and 127.0.0.1.
    pub fn parse(input: &str) -> Result<Host, HostError> {
        let text = input.trim();
        if text.is_empty() || text.len() > 300 || !text.is_ascii() {
            return Err(HostError::Invalid);
        }
        let (scheme, rest) = match text.split_once("://") {
            Some((scheme, rest)) if scheme.eq_ignore_ascii_case("https") => (Some(true), rest),
            Some((scheme, rest)) if scheme.eq_ignore_ascii_case("http") => (Some(false), rest),
            Some(_) => return Err(HostError::Invalid),
            None => (None, text),
        };
        let rest = rest.strip_suffix('/').unwrap_or(rest);
        let (name, port) = match rest.rsplit_once(':') {
            Some((name, port)) => (name, Some(parse_port(port)?)),
            None => (rest, None),
        };
        let name = name.to_ascii_lowercase();
        if !valid_name(&name) {
            return Err(HostError::Invalid);
        }
        let loopback = is_loopback(&name);
        let secure = scheme.unwrap_or(!loopback);
        if !secure && !loopback {
            return Err(HostError::Insecure);
        }
        let port = port.filter(|port| *port != default_port(secure));
        let host = Host { name, port, secure };
        // Numeric forms such as "2130706433" are valid labels the URL parser reads as another address.
        match Url::parse(&host.origin()) {
            Ok(url) if url.host_str() == Some(host.name.as_str()) && url.port() == host.port => {
                Ok(host)
            }
            _ => Err(HostError::Invalid),
        }
    }

    /// Reads what a person typed or pasted: the address of a page names the host it is on.
    pub fn from_address(input: &str) -> Result<Host, HostError> {
        let start = input.find("://").map_or(0, |at| at + "://".len());
        let page = input[start..].find(['/', '?', '#']);
        Host::parse(page.map_or(input, |at| &input[..start + at]))
    }

    pub fn name(&self) -> &str {
        &self.name
    }

    pub fn port(&self) -> Option<u16> {
        self.port
    }

    pub fn is_secure(&self) -> bool {
        self.secure
    }

    /// `name` or `name:port`.
    pub fn authority(&self) -> String {
        match self.port {
            Some(port) => format!("{}:{port}", self.name),
            None => self.name.clone(),
        }
    }

    /// `https://name[:port]`, without a trailing slash.
    pub fn origin(&self) -> String {
        let scheme = if self.secure { "https" } else { "http" };
        format!("{scheme}://{}", self.authority())
    }

    /// A URL on this host; the path and query cannot change where it points.
    pub fn url(&self, path: &str, query: Option<&str>) -> Url {
        let mut url = Url::parse(&self.origin()).expect("checked when the host was parsed");
        url.set_path(path);
        url.set_query(query.filter(|query| !query.is_empty()));
        url
    }

    /// Whether `url` points at this host with the same scheme and port.
    pub fn owns(&self, url: &Url) -> bool {
        url.scheme() == if self.secure { "https" } else { "http" }
            && url.host_str() == Some(self.name.as_str())
            && url.port_or_known_default() == Some(self.port.unwrap_or(default_port(self.secure)))
            && url.username().is_empty()
            && url.password().is_none()
    }

    /// The address of a console page inside the app, for a path starting with `/`.
    pub fn console_url(&self, path: &str) -> String {
        format!("{CONSOLE_SCHEME}://{}{path}", self.authority())
    }
}

fn is_loopback(name: &str) -> bool {
    name == "localhost" || name == "127.0.0.1"
}

fn default_port(secure: bool) -> u16 {
    if secure { 443 } else { 80 }
}

fn parse_port(text: &str) -> Result<u16, HostError> {
    if text.is_empty() || text.len() > 5 || !text.bytes().all(|b| b.is_ascii_digit()) {
        return Err(HostError::Invalid);
    }
    match text.parse::<u16>() {
        Ok(port) if port != 0 => Ok(port),
        _ => Err(HostError::Invalid),
    }
}

fn valid_name(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 253
        && name.split('.').all(|label| {
            !label.is_empty()
                && label.len() <= 63
                && !label.starts_with('-')
                && !label.ends_with('-')
                && label
                    .bytes()
                    .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-')
        })
}

/// The shortest text `parse` reads back as the same host.
impl fmt::Display for Host {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        if self.secure == is_loopback(&self.name) {
            f.write_str(if self.secure { "https://" } else { "http://" })?;
        }
        f.write_str(&self.authority())
    }
}

impl fmt::Debug for Host {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "Host({self})")
    }
}

impl FromStr for Host {
    type Err = HostError;

    fn from_str(text: &str) -> Result<Self, Self::Err> {
        Host::parse(text)
    }
}

impl Serialize for Host {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.collect_str(self)
    }
}

impl<'de> Deserialize<'de> for Host {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let text = String::deserialize(deserializer)?;
        Host::parse(&text).map_err(serde::de::Error::custom)
    }
}
