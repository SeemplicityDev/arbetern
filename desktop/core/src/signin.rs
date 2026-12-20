use std::net::Ipv4Addr;
use std::sync::Arc;
use std::time::Duration;

use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{mpsc, watch};
use url::Url;

use crate::PLATFORM;
use crate::api::{Client, Identity};
use crate::error::{Error, Result};
use crate::pkce::{Pkce, random_token};

/// How long a sign-in waits for the browser.
pub const SIGN_IN_TIMEOUT: Duration = Duration::from_secs(300);
const REQUEST_LIMIT: usize = 8 * 1024;
const REQUEST_TIMEOUT: Duration = Duration::from_secs(10);
const CODE_LENGTH: usize = 43;

const DONE_PAGE: &str = "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"color-scheme\" content=\"light dark\"><title>Arbetern</title></head><body><h1>Return to Arbetern</h1><p>The app is finishing the sign-in. You can close this tab.</p></body></html>";
const REFUSED_PAGE: &str = "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"color-scheme\" content=\"light dark\"><title>Arbetern</title></head><body><h1>Nothing to do here</h1><p>This address only finishes a sign-in started from the Arbetern app.</p></body></html>";

/// A browser sign-in in progress: the loopback listener is already bound.
pub struct SignIn {
    client: Client,
    listener: TcpListener,
    pkce: Pkce,
    state: String,
    port: u16,
    url: Url,
    timeout: Duration,
    cancel: Arc<watch::Sender<bool>>,
}

/// Stops a waiting `SignIn::complete` with `Error::Cancelled`.
#[derive(Clone)]
pub struct Canceller(Arc<watch::Sender<bool>>);

impl Canceller {
    pub fn cancel(&self) {
        self.0.send_replace(true);
    }
}

impl SignIn {
    pub(crate) async fn begin(client: Client, device_name: &str) -> Result<SignIn> {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await?;
        let port = listener.local_addr()?.port();
        let pkce = Pkce::generate();
        let state = random_token();
        let name: String = device_name
            .trim()
            .chars()
            .filter(|c| !c.is_control())
            .take(64)
            .collect();
        let mut url = client.host().url("/ui/desktop/link", None);
        url.query_pairs_mut()
            .append_pair("challenge", pkce.challenge())
            .append_pair("state", &state)
            .append_pair("port", &port.to_string())
            .append_pair("name", &name)
            .append_pair("platform", PLATFORM)
            .append_pair("version", client.app_version());
        Ok(SignIn {
            client,
            listener,
            pkce,
            state,
            port,
            url,
            timeout: SIGN_IN_TIMEOUT,
            cancel: Arc::new(watch::Sender::new(false)),
        })
    }

    /// The page to open in the default browser.
    pub fn browser_url(&self) -> &Url {
        &self.url
    }

    pub fn port(&self) -> u16 {
        self.port
    }

    pub fn canceller(&self) -> Canceller {
        Canceller(self.cancel.clone())
    }

    /// Replaces the default of `SIGN_IN_TIMEOUT`.
    pub fn with_timeout(mut self, timeout: Duration) -> SignIn {
        self.timeout = timeout;
        self
    }

    /// Waits for the browser to come back, then trades the code for tokens the client keeps.
    pub async fn complete(self) -> Result<Identity> {
        self.approval().await?.redeem().await
    }

    /// Waits for the browser to come back with a code, without trading it yet.
    pub async fn approval(self) -> Result<Approval> {
        let mut cancelled = self.cancel.subscribe();
        let code = tokio::select! {
            _ = cancelled.wait_for(|stop| *stop) => return Err(Error::Cancelled),
            _ = tokio::time::sleep(self.timeout) => return Err(Error::TimedOut),
            code = callback(&self.listener, &self.state) => code,
        };
        drop(self.listener);
        Ok(Approval {
            client: self.client,
            code,
            pkce: self.pkce,
            port: self.port,
        })
    }
}

/// A sign-in the browser allowed, whose code is not traded for tokens yet.
pub struct Approval {
    client: Client,
    code: String,
    pkce: Pkce,
    port: u16,
}

impl Approval {
    /// Trades the code for tokens the client keeps.
    pub async fn redeem(self) -> Result<Identity> {
        self.client
            .redeem(&self.code, self.pkce.verifier(), self.port)
            .await
    }
}

async fn callback(listener: &TcpListener, state: &str) -> String {
    let (found, mut codes) = mpsc::channel::<String>(1);
    loop {
        tokio::select! {
            Some(code) = codes.recv() => return code,
            accepted = listener.accept() => match accepted {
                Ok((stream, _)) => {
                    let (state, found) = (state.to_owned(), found.clone());
                    tokio::spawn(async move {
                        let _ = tokio::time::timeout(REQUEST_TIMEOUT, answer(stream, &state, found)).await;
                    });
                }
                Err(err) => {
                    tracing::warn!(error = %err, "the sign-in listener could not accept a connection");
                    tokio::time::sleep(Duration::from_millis(100)).await;
                }
            },
        }
    }
}

async fn answer(
    mut stream: TcpStream,
    state: &str,
    found: mpsc::Sender<String>,
) -> std::io::Result<()> {
    let mut head = Vec::new();
    let mut chunk = [0u8; 1024];
    while !head.windows(4).any(|window| window == b"\r\n\r\n") {
        if head.len() > REQUEST_LIMIT {
            return respond(&mut stream, 400, REFUSED_PAGE).await;
        }
        let read = stream.read(&mut chunk).await?;
        if read == 0 {
            return Ok(());
        }
        head.extend_from_slice(&chunk[..read]);
    }
    let line = head.split(|byte| *byte == b'\r').next().unwrap_or_default();
    let line = std::str::from_utf8(line).unwrap_or_default();
    let mut parts = line.split(' ');
    let (method, target) = (
        parts.next().unwrap_or_default(),
        parts.next().unwrap_or_default(),
    );
    match read_callback(method, target, state) {
        Ok(code) => {
            let _ = found.try_send(code);
            respond(&mut stream, 200, DONE_PAGE).await
        }
        Err(status) => respond(&mut stream, status, REFUSED_PAGE).await,
    }
}

fn read_callback(method: &str, target: &str, state: &str) -> Result<String, u16> {
    if method != "GET" {
        return Err(405);
    }
    if !target.starts_with('/') {
        return Err(400);
    }
    let url = Url::parse(&format!("http://127.0.0.1{target}")).map_err(|_| 400u16)?;
    if url.path() != "/callback" {
        return Err(404);
    }
    let (mut code, mut given) = (None, None);
    for (name, value) in url.query_pairs() {
        match name.as_ref() {
            "code" if code.is_none() => code = Some(value.into_owned()),
            "state" if given.is_none() => given = Some(value.into_owned()),
            _ => {}
        }
    }
    if !same(given.as_deref().unwrap_or_default(), state) {
        return Err(400);
    }
    code.filter(|code| {
        code.len() == CODE_LENGTH
            && code
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_'))
    })
    .ok_or(400)
}

fn same(given: &str, expected: &str) -> bool {
    given.len() == expected.len()
        && given
            .bytes()
            .zip(expected.bytes())
            .fold(0u8, |diff, (a, b)| diff | (a ^ b))
            == 0
}

async fn respond(stream: &mut TcpStream, status: u16, page: &str) -> std::io::Result<()> {
    let reason = match status {
        200 => "OK",
        404 => "Not Found",
        405 => "Method Not Allowed",
        _ => "Bad Request",
    };
    let head = format!(
        "HTTP/1.1 {status} {reason}\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: {}\r\nCache-Control: no-store\r\nReferrer-Policy: no-referrer\r\nX-Content-Type-Options: nosniff\r\nContent-Security-Policy: default-src 'none'\r\nConnection: close\r\n\r\n",
        page.len()
    );
    stream.write_all(head.as_bytes()).await?;
    stream.write_all(page.as_bytes()).await?;
    stream.shutdown().await
}
