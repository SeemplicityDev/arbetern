use crate::host::Host;

/// The longest link the app reads, in bytes.
pub const MAX_LINK: usize = 512;
const SCHEME_PREFIX: &str = "arbetern://";

#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
pub enum LinkError {
    #[error("the link is too long")]
    TooLong,
    #[error("this is not an arbetern link")]
    Scheme,
    #[error("the link names no usable server")]
    Host,
    #[error("the link does not point into the console")]
    Path,
}

/// A parsed `arbetern://<host>/ui/...` link; `path` keeps its query.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Link {
    pub host: Host,
    pub path: String,
}

impl Link {
    pub fn parse(input: &str) -> Result<Link, LinkError> {
        if input.len() > MAX_LINK {
            return Err(LinkError::TooLong);
        }
        let rest = match input.get(..SCHEME_PREFIX.len()) {
            Some(prefix) if prefix.eq_ignore_ascii_case(SCHEME_PREFIX) => {
                &input[SCHEME_PREFIX.len()..]
            }
            _ => return Err(LinkError::Scheme),
        };
        let (authority, path) = rest.split_at(rest.find('/').unwrap_or(rest.len()));
        let plain = authority
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'-' | b':'));
        if authority.is_empty() || !plain {
            return Err(LinkError::Host);
        }
        let host = Host::parse(authority).map_err(|_| LinkError::Host)?;
        if !path.starts_with("/ui/")
            || path.contains("..")
            || path.contains("//")
            || !well_formed(path)
        {
            return Err(LinkError::Path);
        }
        Ok(Link {
            host,
            path: path.to_owned(),
        })
    }

    /// The session a `/ui/session/<id>` link opens.
    pub fn session(&self) -> Option<&str> {
        let path = self.path.split('?').next().unwrap_or_default();
        let id = path.strip_prefix("/ui/session/")?.trim_end_matches('/');
        (!id.is_empty() && id.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_')).then_some(id)
    }

    /// The address of this page inside the app.
    pub fn console_url(&self) -> String {
        self.host.console_url(&self.path)
    }
}

fn well_formed(path: &str) -> bool {
    let bytes = path.as_bytes();
    let mut at = 0;
    while at < bytes.len() {
        match bytes[at] {
            b'%' => {
                let hex = path
                    .get(at + 1..at + 3)
                    .and_then(|pair| u8::from_str_radix(pair, 16).ok());
                match hex {
                    Some(byte)
                        if byte > 0x20
                            && byte != 0x7f
                            && !matches!(byte, b'.' | b'/' | b'\\' | b'%') =>
                    {
                        at += 3
                    }
                    _ => return false,
                }
            }
            byte if byte.is_ascii_alphanumeric() || b"-._~/:@!$&'()*+,;=?".contains(&byte) => {
                at += 1
            }
            _ => return false,
        }
    }
    true
}
