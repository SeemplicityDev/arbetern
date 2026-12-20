use std::fmt;
use std::time::Duration;

use reqwest::Method;
use tokio::sync::mpsc;
use tokio::task::JoinHandle;

use crate::api::Client;
use crate::error::Error;

const MAX_LINE: usize = 4 << 20;
const MAX_DATA: usize = 16 << 20;

/// One server-sent event; `id` is the last id the stream has sent so far.
#[derive(Clone, Debug, PartialEq, Eq, serde::Serialize)]
pub struct Frame {
    pub event: String,
    pub id: Option<String>,
    pub data: String,
}

impl Frame {
    /// The data as JSON, when it is JSON.
    pub fn json(&self) -> Option<serde_json::Value> {
        serde_json::from_str(&self.data).ok()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
#[error("a stream frame is too large")]
pub struct FrameTooLarge;

/// An incremental parser of the text/event-stream format.
#[derive(Debug, Default)]
pub struct SseParser {
    line: Vec<u8>,
    event: String,
    data: String,
    has_data: bool,
    last_id: Option<String>,
    skip_lf: bool,
    started: bool,
}

impl SseParser {
    pub fn new() -> SseParser {
        SseParser::default()
    }

    /// Feeds bytes as they arrive and returns the frames they complete.
    pub fn push(&mut self, chunk: &[u8]) -> Result<Vec<Frame>, FrameTooLarge> {
        let mut frames = Vec::new();
        for &byte in chunk {
            if std::mem::take(&mut self.skip_lf) && byte == b'\n' {
                continue;
            }
            match byte {
                b'\n' => self.end_line(&mut frames)?,
                b'\r' => {
                    self.end_line(&mut frames)?;
                    self.skip_lf = true;
                }
                _ if self.line.len() >= MAX_LINE => return Err(FrameTooLarge),
                _ => self.line.push(byte),
            }
        }
        Ok(frames)
    }

    pub fn last_event_id(&self) -> Option<&str> {
        self.last_id.as_deref()
    }

    fn end_line(&mut self, frames: &mut Vec<Frame>) -> Result<(), FrameTooLarge> {
        let raw = std::mem::take(&mut self.line);
        let mut bytes = raw.as_slice();
        if !std::mem::replace(&mut self.started, true) {
            bytes = bytes.strip_prefix(b"\xEF\xBB\xBF").unwrap_or(bytes);
        }
        if bytes.is_empty() {
            self.dispatch(frames);
            return Ok(());
        }
        let text = String::from_utf8_lossy(bytes);
        let (field, value) = match text.split_once(':') {
            Some((field, value)) => (field, value.strip_prefix(' ').unwrap_or(value)),
            None => (text.as_ref(), ""),
        };
        match field {
            "event" => self.event = value.to_owned(),
            "data" => {
                if self.data.len() + value.len() >= MAX_DATA {
                    return Err(FrameTooLarge);
                }
                if std::mem::replace(&mut self.has_data, true) {
                    self.data.push('\n');
                }
                self.data.push_str(value);
            }
            "id" if !value.contains('\0') => self.last_id = Some(value.to_owned()),
            _ => {}
        }
        Ok(())
    }

    fn dispatch(&mut self, frames: &mut Vec<Frame>) {
        let event = std::mem::take(&mut self.event);
        let data = std::mem::take(&mut self.data);
        if !std::mem::take(&mut self.has_data) || data.is_empty() {
            return;
        }
        frames.push(Frame {
            event: if event.is_empty() {
                "message".to_owned()
            } else {
                event
            },
            id: self.last_id.clone(),
            data,
        });
    }
}

/// What a subscription follows.
#[derive(Clone, Debug, PartialEq, Eq, Hash)]
pub enum Topic {
    Session(String),
    Me,
}

impl Topic {
    /// Reads `session:<id>` or `me`.
    pub fn parse(text: &str) -> Option<Topic> {
        if text == "me" {
            return Some(Topic::Me);
        }
        let id = text.strip_prefix("session:")?;
        let plain = !id.is_empty()
            && id.len() <= 64
            && id.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_');
        plain.then(|| Topic::Session(id.to_owned()))
    }

    fn path(&self) -> String {
        match self {
            Topic::Session(id) => format!("/api/sessions/{id}/stream"),
            Topic::Me => "/api/me/stream".to_owned(),
        }
    }
}

impl fmt::Display for Topic {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Topic::Session(id) => write!(f, "session:{id}"),
            Topic::Me => f.write_str("me"),
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum StreamStatus {
    Live,
    Retrying,
}

/// Why a subscription stopped for good.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Closed {
    /// The session ended and everything was delivered.
    Ended,
    /// This person may no longer watch.
    Access,
    /// The session has as many viewers as it takes.
    Full,
    SignedOut,
    /// The server refused the stream with this status.
    Refused(u16),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum StreamEvent {
    Status(StreamStatus),
    Frame(Frame),
    /// Always the last event.
    Closed(Closed),
}

#[derive(Clone, Debug)]
pub struct StreamOptions {
    pub backoff_start: Duration,
    pub backoff_max: Duration,
    /// How long to wait for the stream to open.
    pub connect: Duration,
    /// A stream silent for this long is taken for cut; the server pings every 20 s.
    pub idle: Duration,
    pub buffer: usize,
}

impl Default for StreamOptions {
    fn default() -> Self {
        StreamOptions {
            backoff_start: Duration::from_secs(1),
            backoff_max: Duration::from_secs(30),
            connect: Duration::from_secs(30),
            idle: Duration::from_secs(60),
            buffer: 256,
        }
    }
}

/// A stream that reconnects by itself; dropping it stops it.
pub struct Subscription {
    topic: Topic,
    events: mpsc::Receiver<StreamEvent>,
    task: JoinHandle<()>,
}

impl Subscription {
    pub fn topic(&self) -> &Topic {
        &self.topic
    }

    /// The next event; `None` after `Closed`.
    pub async fn next(&mut self) -> Option<StreamEvent> {
        self.events.recv().await
    }
}

impl Drop for Subscription {
    fn drop(&mut self) {
        self.task.abort();
    }
}

impl Client {
    /// Follows a topic from sequence number `after`; must be called inside a Tokio runtime.
    pub fn subscribe(&self, topic: Topic, after: Option<i64>) -> Subscription {
        self.subscribe_with(topic, after, StreamOptions::default())
    }

    pub fn subscribe_with(
        &self,
        topic: Topic,
        after: Option<i64>,
        options: StreamOptions,
    ) -> Subscription {
        let (sender, events) = mpsc::channel(options.buffer.max(1));
        let feed = Feed {
            sender,
            status: None,
        };
        let task = tokio::spawn(follow(
            self.clone(),
            topic.clone(),
            after.filter(|after| *after >= 0),
            options,
            feed,
        ));
        Subscription {
            topic,
            events,
            task,
        }
    }
}

struct Feed {
    sender: mpsc::Sender<StreamEvent>,
    status: Option<StreamStatus>,
}

impl Feed {
    async fn status(&mut self, status: StreamStatus) -> bool {
        if self.status.replace(status) == Some(status) {
            return true;
        }
        self.sender.send(StreamEvent::Status(status)).await.is_ok()
    }

    async fn frame(&mut self, frame: Frame) -> bool {
        self.sender.send(StreamEvent::Frame(frame)).await.is_ok()
    }
}

enum Outcome {
    Stop(Closed),
    Again { at_once: bool, progressed: bool },
    Unwatched,
}

async fn follow(
    client: Client,
    topic: Topic,
    mut cursor: Option<i64>,
    options: StreamOptions,
    mut feed: Feed,
) {
    let mut wait = options.backoff_start;
    loop {
        match connect(&client, &topic, &mut cursor, &options, &mut feed).await {
            Outcome::Unwatched => return,
            Outcome::Stop(why) => {
                let _ = feed.sender.send(StreamEvent::Closed(why)).await;
                return;
            }
            // A stream that said goodbye before sending anything is not reopened in a tight loop.
            Outcome::Again {
                at_once: true,
                progressed: true,
            } => wait = options.backoff_start,
            Outcome::Again { progressed, .. } => {
                if progressed {
                    wait = options.backoff_start;
                }
                if !feed.status(StreamStatus::Retrying).await {
                    return;
                }
                tokio::time::sleep(wait.mul_f64(rand::random_range(0.8..1.2))).await;
                wait = (wait * 2).min(options.backoff_max);
            }
        }
    }
}

async fn connect(
    client: &Client,
    topic: &Topic,
    cursor: &mut Option<i64>,
    options: &StreamOptions,
    feed: &mut Feed,
) -> Outcome {
    let retry = |progressed| Outcome::Again {
        at_once: false,
        progressed,
    };
    let mut query = String::new();
    if matches!(topic, Topic::Session(_)) {
        query.push_str("client=desktop");
    }
    let mut headers = vec![("accept".to_owned(), "text/event-stream".to_owned())];
    if let Some(after) = *cursor {
        if !query.is_empty() {
            query.push('&');
        }
        query.push_str(&format!("after={after}"));
        headers.push(("last-event-id".to_owned(), after.to_string()));
    }
    let url = client.host().url(&topic.path(), Some(&query));
    let mut response = match tokio::time::timeout(
        options.connect,
        client.send(Method::GET, url, &headers, &[]),
    )
    .await
    {
        Ok(Ok(response)) => response,
        Ok(Err(Error::SignedOut)) => return Outcome::Stop(Closed::SignedOut),
        Ok(Err(err)) => {
            tracing::debug!(%topic, error = %err, "stream not opened");
            return retry(false);
        }
        Err(_) => return retry(false),
    };
    match response.status().as_u16() {
        200 => {}
        403 => return Outcome::Stop(Closed::Access),
        status @ (400 | 404 | 405 | 410) => return Outcome::Stop(Closed::Refused(status)),
        status => {
            tracing::debug!(%topic, status, "stream refused for now");
            return retry(false);
        }
    }
    if !feed.status(StreamStatus::Live).await {
        return Outcome::Unwatched;
    }
    let mut parser = SseParser::new();
    let mut progressed = false;
    loop {
        let chunk = match tokio::time::timeout(options.idle, response.chunk()).await {
            Ok(Ok(Some(chunk))) => chunk,
            _ => return retry(progressed),
        };
        let Ok(frames) = parser.push(&chunk) else {
            return retry(progressed);
        };
        for frame in frames {
            if frame.event == "bye" {
                let reason = frame
                    .json()
                    .and_then(|data| data.get("reason")?.as_str().map(str::to_owned));
                let closed = match reason.as_deref() {
                    Some("lifetime" | "restart") => {
                        return Outcome::Again {
                            at_once: true,
                            progressed,
                        };
                    }
                    Some("ended") => Closed::Ended,
                    Some("access") => Closed::Access,
                    Some("full") => Closed::Full,
                    _ => return retry(progressed),
                };
                return if feed.frame(frame).await {
                    Outcome::Stop(closed)
                } else {
                    Outcome::Unwatched
                };
            }
            progressed = true;
            advance(cursor, topic, &frame);
            if !feed.frame(frame).await {
                return Outcome::Unwatched;
            }
        }
    }
}

fn advance(cursor: &mut Option<i64>, topic: &Topic, frame: &Frame) {
    if *topic == Topic::Me && frame.event == "ready" {
        let latest = frame.json().and_then(|data| data.get("latest")?.as_i64());
        if let Some(latest) = latest.filter(|latest| cursor.is_none_or(|seen| *latest < seen)) {
            *cursor = Some(latest);
        }
        return;
    }
    let seq = frame.id.as_deref().and_then(|id| id.parse::<i64>().ok());
    if let Some(seq) = seq.filter(|seq| cursor.is_none_or(|seen| *seq > seen)) {
        *cursor = Some(seq);
    }
}
