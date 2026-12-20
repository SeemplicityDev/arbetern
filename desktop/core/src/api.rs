use std::fmt;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::{Duration, Instant};

use reqwest::{Method, StatusCode};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use tokio::sync::watch;
use url::Url;

use crate::error::{Error, Result};
use crate::host::Host;
use crate::origin::{self, PageRequest, PageResponse, Route};
use crate::signin::SignIn;
use crate::tokens::{Secret, TokenStore};

const ACCESS_SKEW: Duration = Duration::from_secs(30);
const CALL_TIMEOUT: Duration = Duration::from_secs(60);
const TOKEN_TIMEOUT: Duration = Duration::from_secs(30);
const REVOKE_TIMEOUT: Duration = Duration::from_secs(10);
const TOKEN_LIMIT: usize = 1 << 20;
const BODY_LIMIT: usize = 128 << 20;

/// An HTTP client that follows no redirects and trusts the system's certificate store.
pub fn http_client(app_version: &str) -> Result<reqwest::Client> {
    let version: String = app_version
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '+' | '-'))
        .take(32)
        .collect();
    Ok(reqwest::Client::builder()
        .user_agent(format!("Arbetern-Desktop/{version}"))
        .redirect(reqwest::redirect::Policy::none())
        .referer(false)
        .connect_timeout(Duration::from_secs(15))
        .build()?)
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum AuthState {
    SignedOut,
    SignedIn,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq, Eq)]
#[serde(default)]
pub struct Person {
    pub id: String,
    pub name: String,
    pub email: String,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq, Eq)]
#[serde(default)]
pub struct Device {
    pub id: String,
    pub person: String,
    pub email: String,
    pub name: String,
    pub platform: String,
    pub app_version: String,
    pub created_at: String,
    pub last_used_at: String,
    pub expires_at: String,
    pub idle_until: String,
    pub current: bool,
}

/// Who this app is signed in as, and as which device.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Identity {
    pub person: Person,
    pub device: Device,
}

/// What became of a console page request.
#[derive(Debug)]
pub enum Forwarded {
    Response(PageResponse),
    /// A `/__desktop/<name>` call for the app to answer.
    Bridge {
        name: String,
        request: PageRequest,
    },
}

#[derive(Clone)]
struct Access {
    token: Secret,
    expires: Instant,
    generation: u64,
}

#[derive(Deserialize)]
struct Tokens {
    access_token: String,
    #[serde(default)]
    expires_in: u64,
    refresh_token: String,
    #[serde(default)]
    device: Device,
    #[serde(default)]
    person: Person,
}

#[derive(Serialize)]
struct CodeGrant<'a> {
    grant: &'static str,
    code: &'a str,
    verifier: &'a str,
    port: u16,
}

#[derive(Serialize)]
struct RefreshGrant<'a> {
    grant: &'static str,
    refresh_token: &'a str,
}

#[derive(Serialize)]
struct Revocation<'a> {
    refresh_token: &'a str,
}

struct Inner {
    host: Host,
    app_version: String,
    http: reqwest::Client,
    store: Arc<dyn TokenStore>,
    access: Mutex<Option<Access>>,
    identity: Mutex<Option<Identity>>,
    generations: AtomicU64,
    flight: tokio::sync::Mutex<()>,
    state: watch::Sender<AuthState>,
}

/// The authenticated client of one host; it sends its token nowhere else.
#[derive(Clone)]
pub struct Client {
    inner: Arc<Inner>,
}

impl fmt::Debug for Client {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "Client({}, {:?})", self.inner.host, self.state())
    }
}

fn lock<T>(mutex: &Mutex<T>) -> MutexGuard<'_, T> {
    mutex.lock().unwrap_or_else(PoisonError::into_inner)
}

pub(crate) fn api_error(status: u16, body: &[u8]) -> Error {
    #[derive(Deserialize)]
    struct Body {
        error: String,
    }
    let mut message: String = serde_json::from_slice::<Body>(body)
        .map(|body| body.error)
        .unwrap_or_default()
        .chars()
        .take(300)
        .collect();
    if message.is_empty() {
        let reason = StatusCode::from_u16(status)
            .ok()
            .and_then(|status| status.canonical_reason());
        message = reason.unwrap_or("no details").to_owned();
    }
    Error::Api { status, message }
}

pub(crate) async fn read_limited(mut response: reqwest::Response, limit: usize) -> Result<Vec<u8>> {
    let mut body = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        if body.len() + chunk.len() > limit {
            return Err(Error::Protocol("the answer is too large".to_owned()));
        }
        body.extend_from_slice(&chunk);
    }
    Ok(body)
}

impl Inner {
    async fn stored<T, F>(&self, call: F) -> Result<T>
    where
        T: Send + 'static,
        F: FnOnce(&dyn TokenStore, &Host) -> Result<T> + Send + 'static,
    {
        let (store, host) = (self.store.clone(), self.host.clone());
        tokio::task::spawn_blocking(move || call(store.as_ref(), &host))
            .await
            .map_err(|err| Error::Store(err.to_string()))?
    }

    fn usable(&self, stale: Option<u64>) -> Option<Access> {
        lock(&self.access)
            .as_ref()
            .filter(|access| Some(access.generation) != stale && access.expires > Instant::now())
            .cloned()
    }

    fn signed_out(&self) {
        *lock(&self.access) = None;
        *lock(&self.identity) = None;
        self.state.send_if_modified(|state| {
            std::mem::replace(state, AuthState::SignedOut) != AuthState::SignedOut
        });
    }

    async fn grant<B: Serialize>(&self, body: &B) -> Result<Tokens> {
        let url = self.host.url("/api/desktop/token", None);
        let response = self
            .http
            .post(url)
            .json(body)
            .timeout(TOKEN_TIMEOUT)
            .send()
            .await?;
        let status = response.status();
        let answer = read_limited(response, TOKEN_LIMIT).await?;
        if status != StatusCode::OK {
            return Err(api_error(status.as_u16(), &answer));
        }
        serde_json::from_slice(&answer)
            .map_err(|_| Error::Protocol("unreadable token answer".to_owned()))
    }

    // The rotated refresh token is stored before anything uses the new access token.
    async fn install(&self, tokens: Tokens) -> Result<Access> {
        let refresh = Secret::new(tokens.refresh_token);
        self.stored(move |store, host| store.save(host, &refresh))
            .await?;
        let access = Access {
            token: Secret::new(tokens.access_token),
            expires: Instant::now()
                + Duration::from_secs(tokens.expires_in).saturating_sub(ACCESS_SKEW),
            generation: self.generations.fetch_add(1, Ordering::Relaxed) + 1,
        };
        *lock(&self.access) = Some(access.clone());
        *lock(&self.identity) = Some(Identity {
            person: tokens.person,
            device: tokens.device,
        });
        self.state.send_if_modified(|state| {
            std::mem::replace(state, AuthState::SignedIn) != AuthState::SignedIn
        });
        Ok(access)
    }

    async fn refresh(&self, stale: Option<u64>) -> Result<Access> {
        let _flight = self.flight.lock().await;
        if let Some(access) = self.usable(stale) {
            return Ok(access);
        }
        let Some(token) = self.stored(|store, host| store.load(host)).await? else {
            self.signed_out();
            return Err(Error::SignedOut);
        };
        match self
            .grant(&RefreshGrant {
                grant: "refresh",
                refresh_token: token.expose(),
            })
            .await
        {
            Ok(tokens) => {
                tracing::debug!(host = %self.host, "access token refreshed");
                self.install(tokens).await
            }
            Err(Error::Api { status: 401, .. }) => {
                tracing::info!(host = %self.host, "the server no longer accepts this device; signed out");
                if let Err(err) = self.stored(|store, host| store.delete(host)).await {
                    tracing::warn!(host = %self.host, error = %err, "could not remove the refresh token");
                }
                self.signed_out();
                Err(Error::SignedOut)
            }
            Err(err) => Err(err),
        }
    }

    async fn dispatch(
        &self,
        method: &Method,
        url: &Url,
        headers: &[(String, String)],
        body: &[u8],
        access: &Access,
    ) -> Result<reqwest::Response> {
        let mut request = self
            .http
            .request(method.clone(), url.clone())
            .bearer_auth(access.token.expose());
        for (name, value) in headers {
            request = request.header(name.as_str(), value.as_str());
        }
        if !body.is_empty() {
            request = request.body(body.to_vec());
        }
        Ok(request.send().await?)
    }
}

impl Client {
    /// Opens the client of `host`; it is signed in when `store` holds a refresh token for it.
    pub async fn open(host: Host, app_version: &str, store: Arc<dyn TokenStore>) -> Result<Client> {
        let inner = Arc::new(Inner {
            host,
            app_version: app_version.to_owned(),
            http: http_client(app_version)?,
            store,
            access: Mutex::new(None),
            identity: Mutex::new(None),
            generations: AtomicU64::new(0),
            flight: tokio::sync::Mutex::new(()),
            state: watch::Sender::new(AuthState::SignedOut),
        });
        if inner
            .stored(|store, host| store.load(host))
            .await?
            .is_some()
        {
            inner.state.send_replace(AuthState::SignedIn);
        }
        Ok(Client { inner })
    }

    pub fn host(&self) -> &Host {
        &self.inner.host
    }

    pub(crate) fn app_version(&self) -> &str {
        &self.inner.app_version
    }

    pub fn state(&self) -> AuthState {
        *self.inner.state.borrow()
    }

    /// Changes of the sign-in state, starting from the current one.
    pub fn watch_state(&self) -> watch::Receiver<AuthState> {
        self.inner.state.subscribe()
    }

    /// Known after a sign-in or the first refresh.
    pub fn identity(&self) -> Option<Identity> {
        lock(&self.inner.identity).clone()
    }

    /// The identity, asking the server for it when a restart forgot it.
    pub async fn identify(&self) -> Result<Identity> {
        if let Some(identity) = self.identity() {
            return Ok(identity);
        }
        self.access(None).await?;
        self.identity().ok_or(Error::SignedOut)
    }

    /// Starts a browser sign-in for this host.
    pub async fn begin_sign_in(&self, device_name: &str) -> Result<SignIn> {
        SignIn::begin(self.clone(), device_name).await
    }

    pub(crate) async fn redeem(&self, code: &str, verifier: &str, port: u16) -> Result<Identity> {
        let inner = &self.inner;
        let _flight = inner.flight.lock().await;
        let tokens = inner
            .grant(&CodeGrant {
                grant: "code",
                code,
                verifier,
                port,
            })
            .await?;
        let identity = Identity {
            person: tokens.person.clone(),
            device: tokens.device.clone(),
        };
        inner.install(tokens).await?;
        tracing::info!(host = %inner.host, device = %identity.device.id, "signed in");
        Ok(identity)
    }

    /// Forgets this device here, then tells the server; works offline.
    pub async fn sign_out(&self) -> Result<()> {
        let inner = &self.inner;
        let _flight = inner.flight.lock().await;
        let token = inner
            .stored(|store, host| store.load(host))
            .await
            .ok()
            .flatten();
        let removed = inner.stored(|store, host| store.delete(host)).await;
        inner.signed_out();
        if let Some(token) = token {
            let url = inner.host.url("/api/desktop/revoke", None);
            let body = Revocation {
                refresh_token: token.expose(),
            };
            if let Err(err) = inner
                .http
                .post(url)
                .json(&body)
                .timeout(REVOKE_TIMEOUT)
                .send()
                .await
            {
                tracing::warn!(host = %inner.host, error = %Error::from(err), "the server was not told about the sign-out");
            }
        }
        removed
    }

    // The refresh runs in its own task so a caller that goes away cannot abandon a rotation half way.
    async fn access(&self, stale: Option<u64>) -> Result<Access> {
        if let Some(access) = self.inner.usable(stale) {
            return Ok(access);
        }
        if self.state() == AuthState::SignedOut {
            return Err(Error::SignedOut);
        }
        let inner = self.inner.clone();
        tokio::spawn(async move { inner.refresh(stale).await })
            .await
            .map_err(|err| Error::Protocol(format!("the token refresh stopped: {err}")))?
    }

    pub(crate) async fn send(
        &self,
        method: Method,
        url: Url,
        headers: &[(String, String)],
        body: &[u8],
    ) -> Result<reqwest::Response> {
        let inner = &self.inner;
        if !inner.host.owns(&url) {
            return Err(Error::Protocol(
                "a token is only sent to the host that issued it".to_owned(),
            ));
        }
        let mut access = self.access(None).await?;
        let mut response = inner
            .dispatch(&method, &url, headers, body, &access)
            .await?;
        if response.status() == StatusCode::UNAUTHORIZED {
            access = self.access(Some(access.generation)).await?;
            response = inner
                .dispatch(&method, &url, headers, body, &access)
                .await?;
        }
        Ok(response)
    }

    async fn call(
        &self,
        method: Method,
        url: Url,
        headers: &[(String, String)],
        body: &[u8],
    ) -> Result<PageResponse> {
        let work = async {
            let response = self.send(method, url, headers, body).await?;
            let status = response.status().as_u16();
            let pairs = response
                .headers()
                .iter()
                .filter_map(|(name, value)| Some((name.as_str(), value.to_str().ok()?)));
            let headers = origin::response_headers(pairs);
            let body = read_limited(response, BODY_LIMIT).await?;
            Ok(PageResponse {
                status,
                headers,
                body,
            })
        };
        match tokio::time::timeout(CALL_TIMEOUT, work).await {
            Ok(result) => result,
            Err(_) => Err(Error::Network(
                "the server took too long to answer".to_owned(),
            )),
        }
    }

    async fn json<T: DeserializeOwned>(
        &self,
        method: Method,
        path: &str,
        query: Option<&str>,
        body: &[u8],
    ) -> Result<T> {
        if !path.starts_with('/') {
            return Err(Error::Protocol("an API path starts with /".to_owned()));
        }
        let mut headers = vec![("accept".to_owned(), "application/json".to_owned())];
        if !body.is_empty() {
            headers.push(("content-type".to_owned(), "application/json".to_owned()));
        }
        let answer = self
            .call(method, self.inner.host.url(path, query), &headers, body)
            .await?;
        if !(200..300).contains(&answer.status) {
            return Err(api_error(answer.status, &answer.body));
        }
        let text: &[u8] = if answer.body.is_empty() {
            b"null"
        } else {
            &answer.body
        };
        serde_json::from_slice(text).map_err(|err| Error::Protocol(err.to_string()))
    }

    /// `GET path` as this device; an empty answer reads as JSON null.
    pub async fn get_json<T: DeserializeOwned>(
        &self,
        path: &str,
        query: Option<&str>,
    ) -> Result<T> {
        self.json(Method::GET, path, query, &[]).await
    }

    /// `POST path` with a JSON body as this device; an empty answer reads as JSON null.
    pub async fn post_json<B: Serialize + ?Sized, T: DeserializeOwned>(
        &self,
        path: &str,
        body: &B,
    ) -> Result<T> {
        let body = serde_json::to_vec(body).map_err(|err| Error::Protocol(err.to_string()))?;
        self.json(Method::POST, path, None, &body).await
    }

    /// Answers a console page request: from the server, as a bridge call for the app, or with an error status.
    pub async fn forward(&self, request: PageRequest) -> Forwarded {
        let host = &self.inner.host;
        match origin::route(
            host,
            &request.method,
            &request.path,
            request.query.as_deref(),
            &request.headers,
        ) {
            Route::NotFound => Forwarded::Response(PageResponse::error(404, "not found")),
            Route::Bridge { name } => Forwarded::Bridge { name, request },
            Route::Proxy { url, headers } => {
                let Ok(method) = Method::from_bytes(request.method.to_ascii_uppercase().as_bytes())
                else {
                    return Forwarded::Response(PageResponse::error(404, "not found"));
                };
                let answer = self.call(method, url, &headers, &request.body).await;
                Forwarded::Response(answer.unwrap_or_else(|err| match err {
                    Error::SignedOut => PageResponse::error(401, "this device is not signed in"),
                    Error::Api { status, message } => PageResponse::error(status, &message),
                    other => PageResponse::error(502, &other.to_string()),
                }))
            }
        }
    }
}
