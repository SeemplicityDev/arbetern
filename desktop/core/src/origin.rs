use std::fmt;

use url::Url;

use crate::host::Host;

/// Request headers a console page may pass to the server.
pub const REQUEST_HEADERS: [&str; 4] = [
    "accept",
    "content-type",
    "if-none-match",
    "x-arbetern-after-write",
];
/// Response headers the server may pass to a console page.
pub const RESPONSE_HEADERS: [&str; 6] = [
    "content-type",
    "content-security-policy",
    "etag",
    "cache-control",
    "x-content-type-options",
    "referrer-policy",
];

/// A request a console page made to its own origin.
#[derive(Clone, Default, PartialEq, Eq)]
pub struct PageRequest {
    pub method: String,
    pub path: String,
    pub query: Option<String>,
    pub headers: Vec<(String, String)>,
    pub body: Vec<u8>,
}

impl fmt::Debug for PageRequest {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(
            f,
            "PageRequest({} {}, {} bytes)",
            self.method,
            self.path,
            self.body.len()
        )
    }
}

/// The answer handed back to the page.
#[derive(Clone, PartialEq, Eq)]
pub struct PageResponse {
    pub status: u16,
    pub headers: Vec<(String, String)>,
    pub body: Vec<u8>,
}

impl PageResponse {
    pub fn json(status: u16, value: &serde_json::Value) -> PageResponse {
        PageResponse {
            status,
            headers: vec![
                ("content-type".to_owned(), "application/json".to_owned()),
                ("cache-control".to_owned(), "no-store".to_owned()),
            ],
            body: value.to_string().into_bytes(),
        }
    }

    /// `{"error": message}`, the shape the console API uses.
    pub fn error(status: u16, message: &str) -> PageResponse {
        PageResponse::json(status, &serde_json::json!({ "error": message }))
    }

    pub fn empty(status: u16) -> PageResponse {
        PageResponse {
            status,
            headers: vec![("cache-control".to_owned(), "no-store".to_owned())],
            body: Vec::new(),
        }
    }
}

impl fmt::Debug for PageResponse {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(
            f,
            "PageResponse({}, {} bytes)",
            self.status,
            self.body.len()
        )
    }
}

/// Where a console page request goes.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Route {
    /// To the server, with exactly these headers besides the token.
    Proxy {
        url: Url,
        headers: Vec<(String, String)>,
    },
    /// To the app itself: `/__desktop/<name>`.
    Bridge {
        name: String,
    },
    NotFound,
}

/// Maps a request on the console origin to its target.
pub fn route(
    host: &Host,
    method: &str,
    path: &str,
    query: Option<&str>,
    headers: &[(String, String)],
) -> Route {
    let query = query.filter(|query| !query.is_empty());
    if !safe_path(path) || !query.is_none_or(safe_query) {
        return Route::NotFound;
    }
    let method = method.to_ascii_uppercase();
    let reads = matches!(method.as_str(), "GET" | "HEAD");
    if let Some(name) = path.strip_prefix("/__desktop/") {
        let named = !name.is_empty()
            && name.len() <= 32
            && name.bytes().all(|b| b.is_ascii_lowercase() || b == b'-');
        return if named && matches!(method.as_str(), "GET" | "POST") {
            Route::Bridge {
                name: name.to_owned(),
            }
        } else {
            Route::NotFound
        };
    }
    let target = if path == "/ui" {
        reads.then(|| "/api/desktop/ui/".to_owned())
    } else if path.starts_with("/ui/") {
        reads.then(|| format!("/api/desktop{path}"))
    } else if path == "/favicon.svg" {
        reads.then(|| "/api/desktop/favicon.svg".to_owned())
    } else if path.starts_with("/api/") && !is_stream(path) {
        matches!(
            method.as_str(),
            "GET" | "HEAD" | "POST" | "PUT" | "PATCH" | "DELETE"
        )
        .then(|| path.to_owned())
    } else {
        None
    };
    match target {
        Some(target) => Route::Proxy {
            url: host.url(&target, query),
            headers: request_headers(headers),
        },
        None => Route::NotFound,
    }
}

/// Keeps only `REQUEST_HEADERS`, names lowercased.
pub fn request_headers(headers: &[(String, String)]) -> Vec<(String, String)> {
    keep(
        headers
            .iter()
            .map(|(name, value)| (name.as_str(), value.as_str())),
        &REQUEST_HEADERS,
    )
}

/// Keeps only `RESPONSE_HEADERS`, names lowercased.
pub fn response_headers<'a>(
    headers: impl IntoIterator<Item = (&'a str, &'a str)>,
) -> Vec<(String, String)> {
    keep(headers, &RESPONSE_HEADERS)
}

fn keep<'a>(
    headers: impl IntoIterator<Item = (&'a str, &'a str)>,
    allowed: &[&str],
) -> Vec<(String, String)> {
    headers
        .into_iter()
        .filter_map(|(name, value)| {
            let name = name.to_ascii_lowercase();
            allowed
                .contains(&name.as_str())
                .then(|| (name, value.to_owned()))
        })
        .collect()
}

fn safe_path(path: &str) -> bool {
    path.starts_with('/')
        && path
            .bytes()
            .all(|b| b.is_ascii_graphic() && !matches!(b, b'\\' | b'?' | b'#'))
        && !path.split('/').any(|segment| {
            let segment = segment.to_ascii_lowercase().replace("%2e", ".");
            segment == "." || segment == ".."
        })
}

fn safe_query(query: &str) -> bool {
    query.bytes().all(|b| b.is_ascii_graphic() && b != b'#')
}

// Streams are endless; they go through `Client::subscribe`, never through a buffered answer.
fn is_stream(path: &str) -> bool {
    if path == "/api/me/stream" {
        return true;
    }
    path.strip_prefix("/api/sessions/")
        .and_then(|rest| rest.strip_suffix("/stream"))
        .is_some_and(|id| !id.is_empty() && !id.contains('/'))
}
