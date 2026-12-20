use std::{collections::HashMap, sync::Arc};

use arbetern_core::{Frame, StreamEvent, StreamStatus, Topic};
use serde_json::{Value, json};
use tauri::{AppHandle, Manager, async_runtime::JoinHandle};

use crate::{conn::Conn, hub::lock};

const STATE_FRAMES: [&str; 3] = ["session", "confirmations", "presence"];

/// Which window listens to which stream of one connection.
#[derive(Default)]
pub struct Streams {
    me: HashMap<String, u64>,
    sessions: HashMap<String, Shared>,
    generation: u64,
}

struct Shared {
    generation: u64,
    task: JoinHandle<()>,
    seats: HashMap<String, Seat>,
    state: Vec<Value>,
    delivered: i64,
    said_bye: bool,
    retrying: bool,
}

struct Seat {
    cursor: i64,
    sub: u64,
}

fn payload(frame: &Frame) -> Option<Value> {
    Some(json!({ "event": frame.event, "id": frame.id, "data": frame.json()? }))
}

fn emit(app: &AppHandle, label: &str, topic: &str, frame: &Value) {
    let Some(window) = app.get_webview_window(label) else {
        return;
    };
    let script = format!(
        "window.__arbeternDesktop&&window.__arbeternDesktop.emit({},{frame})",
        Value::from(topic)
    );
    if let Err(e) = window.eval(script) {
        log::debug!("a frame could not be handed to {label}: {e}");
    }
}

// Not a server event: the app's word on its own reconnecting stream, which live.js turns into onStatus.
fn status_frame(status: StreamStatus) -> Value {
    let status = match status {
        StreamStatus::Live => "live",
        StreamStatus::Retrying => "retrying",
    };
    json!({ "event": "status", "id": null, "data": { "status": status } })
}

fn sequence(event: &Value) -> i64 {
    event.get("seq").and_then(Value::as_i64).unwrap_or(0)
}

impl Conn {
    /// Seats a window on a topic; a session stream is opened for the first window and shared by the rest.
    pub fn subscribe(
        self: &Arc<Self>,
        app: &AppHandle,
        label: &str,
        topic: Topic,
        after: i64,
        sub: u64,
    ) {
        let mut replay = Vec::new();
        let text = topic.to_string();
        match topic {
            Topic::Me => {
                lock(&self.streams).me.insert(label.to_owned(), sub);
                replay = self.inbox_replay(after);
            }
            Topic::Session(id) => {
                let mut streams = lock(&self.streams);
                let behind = match streams.sessions.get_mut(&id) {
                    Some(shared) => {
                        shared
                            .seats
                            .insert(label.to_owned(), Seat { cursor: after, sub });
                        if after >= shared.delivered {
                            replay = shared.state.clone();
                            if shared.retrying {
                                replay.push(status_frame(StreamStatus::Retrying));
                            }
                            None
                        } else {
                            // The stream is already past what this window has: start it again from the
                            // earliest seat, and each seat's cursor keeps the others from seeing events twice.
                            shared.task.abort();
                            shared.seats.values().map(|seat| seat.cursor).min()
                        }
                    }
                    None => Some(after),
                };
                if let Some(from) = behind {
                    streams.generation += 1;
                    let generation = streams.generation;
                    let task = self.watch(app, id.clone(), from, generation);
                    let seats = match streams.sessions.remove(&id) {
                        Some(old) => old.seats,
                        None => HashMap::from([(label.to_owned(), Seat { cursor: after, sub })]),
                    };
                    let shared = Shared {
                        generation,
                        task,
                        seats,
                        state: Vec::new(),
                        delivered: from,
                        said_bye: false,
                        retrying: false,
                    };
                    streams.sessions.insert(id, shared);
                }
            }
        }
        for frame in &replay {
            emit(app, label, &text, frame);
        }
    }

    /// Takes a window off a topic; the last one leaving a session ends its stream.
    pub fn unsubscribe(&self, label: &str, topic: &Topic, sub: u64) {
        let mut streams = lock(&self.streams);
        match topic {
            Topic::Me => {
                if streams.me.get(label).is_some_and(|current| *current <= sub) {
                    streams.me.remove(label);
                }
            }
            Topic::Session(id) => {
                let Some(shared) = streams.sessions.get_mut(id) else {
                    return;
                };
                if shared.seats.get(label).is_some_and(|seat| seat.sub <= sub) {
                    shared.seats.remove(label);
                }
                if shared.seats.is_empty()
                    && let Some(shared) = streams.sessions.remove(id)
                {
                    shared.task.abort();
                }
            }
        }
    }

    /// Forgets everything a window listened to: it closed, reloaded or left the console.
    pub fn drop_window(&self, label: &str) {
        let mut streams = lock(&self.streams);
        streams.me.remove(label);
        streams.sessions.retain(|_, shared| {
            shared.seats.remove(label);
            if shared.seats.is_empty() {
                shared.task.abort();
            }
            !shared.seats.is_empty()
        });
    }

    /// The topics that still have a window, for the self-test.
    #[cfg(debug_assertions)]
    pub fn stream_seats(&self) -> Vec<String> {
        let streams = lock(&self.streams);
        let mut seats: Vec<String> = streams
            .sessions
            .iter()
            .map(|(id, shared)| format!("session:{id} x{}", shared.seats.len()))
            .collect();
        seats.extend(streams.me.keys().map(|label| format!("me by {label}")));
        seats.sort();
        seats
    }

    pub fn stop_streams(&self) {
        let mut streams = lock(&self.streams);
        streams.me.clear();
        for (_, shared) in streams.sessions.drain() {
            shared.task.abort();
        }
    }

    /// Hands a frame of the inbox stream to the windows that asked for it.
    pub fn deliver_me(&self, app: &AppHandle, frame: &Frame) {
        let Some(frame) = payload(frame) else { return };
        let labels: Vec<String> = lock(&self.streams).me.keys().cloned().collect();
        for label in labels {
            emit(app, &label, "me", &frame);
        }
    }

    fn watch(
        self: &Arc<Self>,
        app: &AppHandle,
        id: String,
        after: i64,
        generation: u64,
    ) -> JoinHandle<()> {
        let conn = Arc::clone(self);
        let app = app.clone();
        tauri::async_runtime::spawn(async move {
            let mut stream = conn
                .client
                .subscribe(Topic::Session(id.clone()), Some(after));
            while let Some(event) = stream.next().await {
                match event {
                    StreamEvent::Frame(frame) => conn.deliver(&app, &id, generation, &frame),
                    StreamEvent::Closed(_) => {
                        conn.closed(&app, &id, generation);
                        break;
                    }
                    StreamEvent::Status(status) => conn.status(&app, &id, generation, status),
                }
            }
        })
    }

    fn deliver(&self, app: &AppHandle, id: &str, generation: u64, frame: &Frame) {
        let Some(whole) = payload(frame) else { return };
        let mut out: Vec<(String, Value)> = Vec::new();
        {
            let mut streams = lock(&self.streams);
            let Some(shared) = streams
                .sessions
                .get_mut(id)
                .filter(|s| s.generation == generation)
            else {
                return;
            };
            if frame.event == "events" {
                let events = whole["data"]["events"]
                    .as_array()
                    .cloned()
                    .unwrap_or_default();
                for (label, seat) in &mut shared.seats {
                    let fresh: Vec<Value> = events
                        .iter()
                        .filter(|e| sequence(e) > seat.cursor)
                        .cloned()
                        .collect();
                    let Some(last) = fresh.last().map(sequence) else {
                        continue;
                    };
                    seat.cursor = last;
                    out.push((label.clone(), json!({ "event": "events", "id": last.to_string(), "data": { "events": fresh } })));
                }
                shared.delivered = events
                    .last()
                    .map(sequence)
                    .unwrap_or(shared.delivered)
                    .max(shared.delivered);
            } else {
                if STATE_FRAMES.contains(&frame.event.as_str()) {
                    shared.state.retain(|kept| kept["event"] != whole["event"]);
                    shared.state.push(whole.clone());
                }
                shared.said_bye |= frame.event == "bye";
                out.extend(
                    shared
                        .seats
                        .keys()
                        .map(|label| (label.clone(), whole.clone())),
                );
            }
        }
        let topic = format!("session:{id}");
        for (label, frame) in &out {
            emit(app, label, &topic, frame);
        }
    }

    fn status(&self, app: &AppHandle, id: &str, generation: u64, status: StreamStatus) {
        let labels: Vec<String> = {
            let mut streams = lock(&self.streams);
            let Some(shared) = streams
                .sessions
                .get_mut(id)
                .filter(|s| s.generation == generation)
            else {
                return;
            };
            shared.retrying = status == StreamStatus::Retrying;
            shared.seats.keys().cloned().collect()
        };
        let (topic, frame) = (format!("session:{id}"), status_frame(status));
        for label in &labels {
            emit(app, label, &topic, &frame);
        }
    }

    fn closed(&self, app: &AppHandle, id: &str, generation: u64) {
        let shared = {
            let mut streams = lock(&self.streams);
            if streams
                .sessions
                .get(id)
                .is_none_or(|s| s.generation != generation)
            {
                return;
            }
            streams.sessions.remove(id)
        };
        let Some(shared) = shared else { return };
        if shared.said_bye {
            return;
        }
        // The stream ended without a word for the page; "full" is the reason that sends it back to polling.
        let bye = json!({ "event": "bye", "id": null, "data": { "reason": "full" } });
        let topic = format!("session:{id}");
        for label in shared.seats.keys() {
            emit(app, label, &topic, &bye);
        }
    }
}
