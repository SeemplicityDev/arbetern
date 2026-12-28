use std::{
    collections::{HashMap, VecDeque},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
    },
    time::{Duration, SystemTime, UNIX_EPOCH},
};

use arbetern_core::{
    AuthState, BRIDGE_VERSION, Client, Connection, Error, Frame, Host, Inbox, Incompatible,
    PageResponse, StreamEvent, Topic, settings,
};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use tauri::{AppHandle, async_runtime::JoinHandle};

use crate::{
    hub::{Offer, hub, lock},
    notify,
    streams::Streams,
    tray, windows,
};

const SESSIONS_EVERY: Duration = Duration::from_secs(30);
const KEPT_NOTICES: usize = 50;
const ASSET_BUDGET: usize = 48 * 1024 * 1024;
const RETRY_FIRST: Duration = Duration::from_secs(5);
const RETRY_MOST: Duration = Duration::from_secs(5 * 60);

/// Why something the person asked for did not happen, in words for the connect window.
#[derive(Clone, Debug, Serialize)]
pub struct Failure {
    pub kind: &'static str,
    pub host: String,
    pub title: String,
    pub detail: String,
}

impl Failure {
    pub fn new(
        kind: &'static str,
        host: &str,
        title: impl Into<String>,
        detail: impl Into<String>,
    ) -> Failure {
        Failure {
            kind,
            host: host.to_owned(),
            title: title.into(),
            detail: detail.into(),
        }
    }

    pub fn offer(&self) -> Offer {
        let kind = match self.kind {
            "unreachable" | "signed_out" => self.kind,
            _ => "failure",
        };
        Offer {
            kind,
            host: self.host.clone(),
            title: self.title.clone(),
            detail: self.detail.clone(),
        }
    }
}

/// A session in the menu bar item.
#[derive(Clone, Debug, Deserialize, PartialEq)]
pub struct Row {
    pub id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub state: String,
    #[serde(default)]
    pub opener: String,
    #[serde(default)]
    pub opener_name: String,
    #[serde(skip)]
    pub shared: bool,
}

#[derive(Deserialize)]
struct Listing {
    #[serde(default)]
    sessions: Vec<Row>,
    #[serde(default)]
    shared: Vec<Row>,
}

/// The console's static files, kept in memory so a reload costs one conditional request per file.
#[derive(Default)]
pub struct Assets {
    files: HashMap<String, (String, PageResponse)>,
    bytes: usize,
}

impl Assets {
    /// A copy of the kept file and the tag it was sent with.
    pub fn cached(&self, key: &str) -> Option<(String, PageResponse)> {
        let (tag, kept) = self.files.get(key)?;
        let copy = PageResponse {
            status: kept.status,
            headers: kept.headers.clone(),
            body: kept.body.clone(),
        };
        Some((tag.clone(), copy))
    }

    pub fn keep(&mut self, key: String, tag: String, response: &PageResponse) {
        if self.bytes + response.body.len() > ASSET_BUDGET {
            self.files.clear();
            self.bytes = 0;
        }
        let copy = PageResponse {
            status: response.status,
            headers: response.headers.clone(),
            body: response.body.clone(),
        };
        self.bytes += copy.body.len();
        if let Some((_, old)) = self.files.insert(key, (tag, copy)) {
            self.bytes -= old.body.len();
        }
    }
}

/// One signed-in deployment: its client, its inbox and the streams its windows share.
pub struct Conn {
    pub client: Client,
    pub inbox: Mutex<Inbox>,
    pub streams: Mutex<Streams>,
    pub rows: Mutex<Vec<Row>>,
    pub assets: Mutex<Assets>,
    notices: Mutex<VecDeque<Value>>,
    poke: tokio::sync::Notify,
    tasks: Mutex<Vec<JoinHandle<()>>>,
    started: AtomicBool,
    quiet: AtomicBool,
    asked_out: AtomicBool,
}

impl Conn {
    pub fn authority(&self) -> String {
        self.client.host().authority()
    }

    /// What a page that subscribes to the inbox late has missed: the greeting, then the notices after its cursor.
    pub fn inbox_replay(&self, after: i64) -> Vec<Value> {
        let latest = lock(&self.inbox).cursor().unwrap_or(0);
        let mut frames =
            vec![json!({ "event": "ready", "id": null, "data": { "latest": latest } })];
        if after >= 0 {
            let kept = lock(&self.notices);
            frames.extend(
                kept.iter()
                    .filter(|n| n["data"]["seq"].as_i64().unwrap_or(0) > after)
                    .cloned(),
            );
        }
        frames
    }

    /// Whether the connection is signed in and running, not merely opened for a sign-in.
    pub fn is_running(&self) -> bool {
        self.started.load(Ordering::SeqCst)
    }

    /// Asks for the session list again without waiting for the next round.
    pub fn refresh_sessions(&self) {
        self.poke.notify_one();
    }

    fn stop(&self) {
        for task in lock(&self.tasks).drain(..) {
            task.abort();
        }
        self.stop_streams();
    }

    fn start(self: &Arc<Self>, app: &AppHandle) {
        if self.started.swap(true, Ordering::SeqCst) {
            return;
        }
        let tasks = vec![
            tauri::async_runtime::spawn(watch_inbox(app.clone(), Arc::clone(self))),
            tauri::async_runtime::spawn(watch_sessions(app.clone(), Arc::clone(self))),
            tauri::async_runtime::spawn(watch_sign_in(app.clone(), Arc::clone(self))),
        ];
        lock(&self.tasks).extend(tasks);
    }
}

async fn watch_inbox(app: AppHandle, conn: Arc<Conn>) {
    let cursor = lock(&conn.inbox).cursor();
    let mut stream = conn.client.subscribe(Topic::Me, cursor);
    while let Some(event) = stream.next().await {
        let StreamEvent::Frame(frame) = event else {
            if matches!(event, StreamEvent::Closed(_)) {
                break;
            }
            continue;
        };
        accept(&app, &conn, &frame);
    }
}

fn accept(app: &AppHandle, conn: &Arc<Conn>, frame: &Frame) {
    let front = windows::front_session(app, &conn.authority());
    let (banner, cursor) = {
        let mut inbox = lock(&conn.inbox);
        (inbox.accept(frame, front.as_deref()), inbox.cursor())
    };
    let host = conn.client.host().clone();
    if let Err(e) = lock(&hub(app).connections).update(&host, |c| c.inbox_cursor = cursor) {
        log::warn!("the inbox position could not be saved: {e}");
    }
    if frame.event == "notice"
        && let Some(data) = frame.json()
    {
        let mut kept = lock(&conn.notices);
        kept.push_back(json!({ "event": "notice", "id": frame.id, "data": data }));
        while kept.len() > KEPT_NOTICES {
            kept.pop_front();
        }
    }
    conn.deliver_me(app, frame);
    if let Some(banner) = banner {
        notify::show(app, &conn.authority(), &banner);
    }
    notify::badge(app);
    if frame.event == "notice" {
        conn.refresh_sessions();
        tray::refresh(app);
    }
}

// A state viewer's `sessions` holds everyone's, so only the opener makes a session theirs.
fn live_rows(listing: Listing, person: &str) -> Vec<Row> {
    let mut rows: Vec<Row> = listing
        .sessions
        .into_iter()
        .filter(|row| !person.is_empty() && row.opener == person)
        .collect();
    for row in listing.shared {
        if !rows.iter().any(|kept| kept.id == row.id) {
            rows.push(Row {
                shared: true,
                ..row
            });
        }
    }
    rows
}

async fn watch_sessions(app: AppHandle, conn: Arc<Conn>) {
    loop {
        match conn.client.get_json::<Listing>("/api/sessions", None).await {
            Ok(listing) => {
                let person = conn
                    .client
                    .identity()
                    .map(|identity| identity.person.id)
                    .unwrap_or_default();
                let rows = live_rows(listing, &person);
                let changed = {
                    let mut kept = lock(&conn.rows);
                    let changed = *kept != rows;
                    *kept = rows;
                    changed
                };
                if changed {
                    tray::refresh(&app);
                }
            }
            Err(e) => log::debug!("the session list could not be read: {e}"),
        }
        tokio::select! {
            () = tokio::time::sleep(SESSIONS_EVERY) => {}
            () = conn.poke.notified() => {}
        }
    }
}

async fn watch_sign_in(app: AppHandle, conn: Arc<Conn>) {
    let mut state = conn.client.watch_state();
    while *state.borrow_and_update() != AuthState::SignedOut {
        if state.changed().await.is_err() {
            return;
        }
    }
    let host = conn.client.host().to_string();
    log::info!("signed out of {host}");
    let quiet = conn.quiet.load(Ordering::SeqCst);
    let detail = if conn.asked_out.load(Ordering::SeqCst) {
        "This Mac was removed from your devices there. Sign in again to use it here."
    } else {
        "Your sign-in there ended. Sign in again to continue."
    };
    // This task is one of the tasks `close` aborts, so the rest runs on a task of its own.
    tauri::async_runtime::spawn(async move {
        close(&app, &conn);
        if !quiet {
            let failure = signed_out(&host, detail);
            windows::show_connect(&app, Some(failure.offer()));
        }
    });
}

// Takes the connection out of the hub only while the hub still holds this one, not a newer one of the host.
fn unregister(app: &AppHandle, conn: &Arc<Conn>) -> bool {
    let authority = conn.authority();
    let mut conns = lock(&hub(app).conns);
    let held = conns
        .get(&authority)
        .is_some_and(|kept| Arc::ptr_eq(kept, conn));
    if held {
        conns.remove(&authority);
    }
    held
}

/// Ends a connection in this run of the app: its streams, its windows and its place in the menu bar item.
pub fn close(app: &AppHandle, conn: &Arc<Conn>) {
    let held = unregister(app, conn);
    conn.stop();
    if held {
        windows::close_all(app, &conn.authority());
    }
    notify::badge(app);
    tray::refresh(app);
}

/// Ends a running connection's sign-in before a new one replaces it: the server revokes its device.
pub async fn retire(app: &AppHandle, conn: &Arc<Conn>) {
    conn.quiet.store(true, Ordering::SeqCst);
    close(app, conn);
    if let Err(e) = conn.client.sign_out().await {
        log::warn!("sign-out: {e}");
    }
}

fn signed_out(host: &str, detail: &str) -> Failure {
    Failure::new(
        "signed_out",
        host,
        format!("You are signed out of {host}"),
        detail,
    )
}

fn failure(host: &str, error: &Error, version: &str) -> Failure {
    const NO_ANSWER: &str = "No arbetern answers at this address";
    const REFUSED: &str = "This deployment does not accept the desktop app";
    const TOO_OLD: &str = "This app is too old for this deployment";
    match error {
        Error::Host(e) => Failure::new(
            "invalid",
            host,
            "The app cannot use this address",
            sentence(&e.to_string()),
        ),
        Error::Incompatible(Incompatible::SignInOff) => Failure::new(
            "refused",
            host,
            REFUSED,
            "Desktop sign-in is switched off there (DESKTOP_ENABLED is false).",
        ),
        Error::Incompatible(Incompatible::Unsupported) => Failure::new(
            "refused",
            host,
            REFUSED,
            "It runs a version of arbetern from before the desktop app.",
        ),
        Error::Incompatible(Incompatible::AppTooOld { min }) => Failure::new(
            "too_old",
            host,
            TOO_OLD,
            format!(
                "It needs version {min} or later, and this is {version}. Update the app: Check for updates… in the menu, or brew upgrade --cask arbetern."
            ),
        ),
        Error::Incompatible(Incompatible::Bridge { server }) if *server > BRIDGE_VERSION => {
            Failure::new(
                "too_old",
                host,
                TOO_OLD,
                "The deployment is newer than this app understands. Update the app.",
            )
        }
        Error::Incompatible(Incompatible::Bridge { .. }) => Failure::new(
            "refused",
            host,
            REFUSED,
            "It is older than this app understands. Update the deployment.",
        ),
        Error::SignedOut => signed_out(host, "Sign in again to continue."),
        Error::Cancelled => Failure::new("cancelled", host, "The sign-in was cancelled", ""),
        Error::TimedOut => Failure::new(
            "timed_out",
            host,
            "The sign-in was not finished in time",
            "Nothing was allowed in the browser within five minutes. Try again.",
        ),
        Error::Network(_) | Error::Protocol(_) => Failure::new(
            "unreachable",
            host,
            NO_ANSWER,
            "The address is wrong, or the deployment is not reachable from this network. The app needs the same network access as the console.",
        ),
        Error::Api {
            status: 403 | 404 | 502 | 503 | 504,
            ..
        } => Failure::new(
            "unreachable",
            host,
            NO_ANSWER,
            "Something answers there, but not an arbetern console. Check the address, and that the auth proxy lets /api/ through.",
        ),
        other => Failure::new(
            "error",
            host,
            "Something went wrong",
            sentence(&other.to_string()),
        ),
    }
}

fn sentence(text: &str) -> String {
    let mut chars = text.chars();
    match chars.next() {
        Some(first) => format!(
            "{}{}.",
            first.to_uppercase(),
            chars.as_str().trim_end_matches('.')
        ),
        None => String::new(),
    }
}

/// Says why a call to a host failed, in words for the connect window.
pub fn explain(app: &AppHandle, host: &str, error: &Error) -> Failure {
    failure(host, error, &hub(app).version)
}

/// Reads a typed address into a host, or says why it cannot be one.
pub fn parse_host(app: &AppHandle, address: &str) -> Result<Host, Failure> {
    Host::from_address(address)
        .map_err(|e| failure(address.trim(), &Error::Host(e), &hub(app).version))
}

/// Checks that an arbetern answers at the host and accepts this app. Sends no credentials.
pub async fn check(app: &AppHandle, host: &Host) -> Result<settings::ServerSettings, Failure> {
    let hub = hub(app);
    settings::connect(&hub.http, host, &hub.version)
        .await
        .map_err(|e| failure(&host.to_string(), &e, &hub.version))
}

/// The open connection to a host, made from what the Keychain holds when there is none yet.
pub async fn open(app: &AppHandle, host: &Host) -> Result<Arc<Conn>, Failure> {
    let hub = hub(app);
    let authority = host.authority();
    if let Some(conn) = lock(&hub.conns).get(&authority) {
        return Ok(Arc::clone(conn));
    }
    let client = Client::open(host.clone(), &hub.version, Arc::clone(&hub.store))
        .await
        .map_err(|e| failure(&host.to_string(), &e, &hub.version))?;
    let cursor = lock(&hub.connections)
        .get(host)
        .and_then(|c| c.inbox_cursor);
    let conn = Arc::new(Conn {
        client,
        inbox: Mutex::new(Inbox::new(cursor)),
        streams: Mutex::default(),
        rows: Mutex::default(),
        assets: Mutex::default(),
        notices: Mutex::default(),
        poke: tokio::sync::Notify::new(),
        tasks: Mutex::default(),
        started: AtomicBool::new(false),
        quiet: AtomicBool::new(false),
        asked_out: AtomicBool::new(false),
    });
    lock(&hub.conns).insert(authority, Arc::clone(&conn));
    Ok(conn)
}

/// Drops a connection that was opened for a sign-in that did not happen.
pub fn discard(app: &AppHandle, conn: &Arc<Conn>) {
    if !conn.is_running() {
        unregister(app, conn);
    }
}

/// Makes a saved, signed-in host the running connection and, in the foreground, shows its console.
pub async fn activate(
    app: &AppHandle,
    host: &Host,
    path: Option<&str>,
    foreground: bool,
) -> Result<(), Failure> {
    let hub = hub(app);
    hub.activations.fetch_add(1, Ordering::SeqCst);
    let _one_at_a_time = hub.activating.lock().await;
    let server = check(app, host).await?;
    let conn = open(app, host).await?;
    let identity = match conn.client.identify().await {
        Ok(identity) => identity,
        Err(e) => {
            discard(app, &conn);
            return Err(failure(&host.to_string(), &e, &hub.version));
        }
    };
    {
        let mut saved = lock(&hub.connections);
        let mut connection = saved
            .get(host)
            .cloned()
            .unwrap_or_else(|| Connection::new(host.clone()));
        connection.label = server.header;
        connection.person = identity.person.name;
        connection.email = identity.person.email;
        connection.last_used = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs())
            .unwrap_or(0);
        if let Err(e) = saved
            .upsert(connection)
            .and_then(|()| saved.set_current(Some(host)))
        {
            log::warn!("the connection could not be saved: {e}");
        }
    }
    conn.start(app);
    tray::refresh(app);
    if foreground {
        match path {
            Some(path) => windows::open_path(app, &conn, path),
            None => windows::ensure_console(app, &conn),
        }
        windows::close_connect(app);
    }
    Ok(())
}

/// Signs the running connection out; the sign-in watcher then closes it and shows the connect window.
pub async fn sign_out(app: &AppHandle) {
    let Some(conn) = hub(app).current() else {
        windows::show_connect(app, None);
        return;
    };
    conn.asked_out.store(true, Ordering::SeqCst);
    if let Err(e) = conn.client.sign_out().await {
        log::warn!("sign-out: {e}");
    }
}

/// Signs a host out, drops its saved entry and closes what it had open.
pub async fn forget(app: &AppHandle, host: &Host) -> Result<(), Failure> {
    let hub = hub(app);
    let _one_at_a_time = hub.activating.lock().await;
    let conn = open(app, host).await?;
    conn.quiet.store(true, Ordering::SeqCst);
    if let Err(e) = conn.client.sign_out().await {
        log::warn!("sign-out: {e}");
    }
    close(app, &conn);
    if let Err(e) = lock(&hub.connections).remove(host) {
        log::warn!("the connection could not be removed: {e}");
    }
    Ok(())
}

/// Connects to what was in use last time, or shows the connect window; in the background it keeps trying while unreachable.
pub async fn start_up(app: AppHandle, background: bool) {
    let Some(host) = hub(&app).current_host() else {
        if !background {
            windows::show_connect(&app, None);
        }
        return;
    };
    let mut wait = RETRY_FIRST;
    loop {
        let Err(failure) = activate(&app, &host, None, !background).await else {
            return;
        };
        log::info!("{} is not open: {}", host.authority(), failure.title);
        if !background {
            windows::show_connect(&app, Some(failure.offer()));
            return;
        }
        if failure.kind != "unreachable" {
            return;
        }
        let seen = hub(&app).activations.load(Ordering::SeqCst);
        tokio::time::sleep(wait).await;
        wait = (wait * 2).min(RETRY_MOST);
        let hub = hub(&app);
        let current = hub.current_host().map(|current| current.authority());
        if hub.activations.load(Ordering::SeqCst) != seen || current != Some(host.authority()) {
            return;
        }
        log::info!("trying {} again", host.authority());
    }
}
