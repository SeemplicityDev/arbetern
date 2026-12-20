use std::collections::BTreeMap;
use std::time::{SystemTime, UNIX_EPOCH};

use serde::{Deserialize, Serialize};

use crate::stream::Frame;

pub const KIND_SHARED: &str = "shared";
pub const KIND_APPROVAL: &str = "approval";
pub const KIND_ANSWERED: &str = "answered";

/// A notice older than this raises no banner.
pub const STALE_AFTER_SECONDS: i64 = 600;

/// One entry of a person's inbox stream.
#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq, Eq)]
#[serde(default)]
pub struct Notice {
    pub seq: i64,
    pub at: String,
    pub kind: String,
    pub session: String,
    pub title: String,
    pub text: String,
    pub by: String,
}

/// Which kinds may raise a banner.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Preferences {
    pub shared: bool,
    pub approval: bool,
    pub answered: bool,
}

impl Default for Preferences {
    fn default() -> Self {
        Preferences {
            shared: true,
            approval: true,
            answered: true,
        }
    }
}

/// A banner to show; `path` is the console page it opens.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Notification {
    pub seq: i64,
    pub kind: String,
    pub session: String,
    pub title: String,
    pub body: String,
    pub path: String,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Verdict {
    /// Show a banner.
    Notify(Notification),
    /// No banner; the notice still counts where its kind is counted.
    Quiet,
    /// Held back: the session is in front, or the notice is not understood.
    Ignore,
}

/// Decides what a notice deserves; `front` is the session the person is looking at, `now` in Unix seconds.
pub fn judge(notice: &Notice, front: Option<&str>, now: i64, preferences: &Preferences) -> Verdict {
    let wanted = match notice.kind.as_str() {
        KIND_SHARED => preferences.shared,
        KIND_APPROVAL => preferences.approval,
        KIND_ANSWERED => preferences.answered,
        _ => return Verdict::Ignore,
    };
    if !plain_id(&notice.session) || front == Some(notice.session.as_str()) {
        return Verdict::Ignore;
    }
    let stale = unix_seconds(&notice.at).is_some_and(|at| now - at > STALE_AFTER_SECONDS);
    if !wanted || stale {
        return Verdict::Quiet;
    }
    let first = |a: &str, b: &str| {
        if a.trim().is_empty() {
            b.trim().to_owned()
        } else {
            a.trim().to_owned()
        }
    };
    let (title, body) = match notice.kind.as_str() {
        KIND_SHARED if notice.by.trim().is_empty() => (
            "A session was shared with you".to_owned(),
            first(&notice.title, &notice.text),
        ),
        KIND_SHARED => (
            format!("{} shared a session with you", notice.by.trim()),
            first(&notice.title, &notice.text),
        ),
        KIND_APPROVAL => (
            "Your approval is needed".to_owned(),
            first(&notice.text, &notice.title),
        ),
        _ => (
            "Your request was answered".to_owned(),
            first(&notice.title, &notice.text),
        ),
    };
    Verdict::Notify(Notification {
        seq: notice.seq,
        kind: notice.kind.clone(),
        session: notice.session.clone(),
        title,
        body,
        path: format!("/ui/session/{}", notice.session),
    })
}

fn plain_id(id: &str) -> bool {
    !id.is_empty() && id.len() <= 64 && id.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_')
}

fn unix_seconds(at: &str) -> Option<i64> {
    let bytes = at.as_bytes();
    if bytes.len() < 20 || !at.is_ascii() {
        return None;
    }
    let number = |from: usize, to: usize| at[from..to].parse::<i64>().ok();
    let (year, month, day) = (number(0, 4)?, number(5, 7)?, number(8, 10)?);
    let (hour, minute, second) = (number(11, 13)?, number(14, 16)?, number(17, 19)?);
    let shaped = bytes[4] == b'-' && bytes[7] == b'-' && bytes[13] == b':' && bytes[16] == b':';
    if !shaped || !(1..=12).contains(&month) || !(1..=31).contains(&day) {
        return None;
    }
    let zone = at[19..].trim_start_matches(|c: char| c == '.' || c.is_ascii_digit());
    let offset = match zone.as_bytes() {
        [b'Z' | b'z'] => 0,
        [sign @ (b'+' | b'-'), _, _, b':', _, _] => {
            let seconds =
                zone[1..3].parse::<i64>().ok()? * 3600 + zone[4..6].parse::<i64>().ok()? * 60;
            if *sign == b'-' { -seconds } else { seconds }
        }
        _ => return None,
    };
    // Days since 1970-01-01 in the proleptic Gregorian calendar.
    let year = if month <= 2 { year - 1 } else { year };
    let (era, year_of_era) = (year.div_euclid(400), year.rem_euclid(400));
    let day_of_year = (153 * ((month + 9) % 12) + 2) / 5 + day - 1;
    let days = era * 146_097 + year_of_era * 365 + year_of_era / 4 - year_of_era / 100
        + day_of_year
        - 719_468;
    Some(days * 86_400 + hour * 3600 + minute * 60 + second - offset)
}

/// Something that waits for the person: an approval or a new share.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Waiting {
    pub seq: i64,
    pub kind: String,
    pub session: String,
    pub title: String,
}

/// The inbox of one connection: its cursor, what waits, and which notices become banners.
#[derive(Debug, Default)]
pub struct Inbox {
    cursor: Option<i64>,
    waiting: BTreeMap<i64, Waiting>,
    preferences: Preferences,
}

impl Inbox {
    /// Starts after `cursor`, the last sequence number seen in an earlier run.
    pub fn new(cursor: Option<i64>) -> Inbox {
        Inbox {
            cursor,
            ..Inbox::default()
        }
    }

    /// The sequence number to save and to subscribe from.
    pub fn cursor(&self) -> Option<i64> {
        self.cursor
    }

    pub fn preferences(&self) -> Preferences {
        self.preferences
    }

    pub fn set_preferences(&mut self, preferences: Preferences) {
        self.preferences = preferences;
    }

    /// Takes a frame of the `me` stream and returns the banner to show, if any.
    pub fn accept(&mut self, frame: &Frame, front: Option<&str>) -> Option<Notification> {
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map_or(0, |since| since.as_secs() as i64);
        self.accept_at(frame, front, now)
    }

    /// `accept` with the clock passed in.
    pub fn accept_at(
        &mut self,
        frame: &Frame,
        front: Option<&str>,
        now: i64,
    ) -> Option<Notification> {
        match frame.event.as_str() {
            "ready" => {
                let latest = frame.json().and_then(|data| data.get("latest")?.as_i64())?;
                if self.cursor.is_none_or(|seen| latest < seen) {
                    self.cursor = Some(latest);
                }
                None
            }
            "notice" => {
                let notice: Notice = serde_json::from_str(&frame.data).ok()?;
                if self.cursor.is_some_and(|seen| notice.seq <= seen) {
                    return None;
                }
                self.cursor = Some(notice.seq);
                let verdict = judge(&notice, front, now, &self.preferences);
                if verdict == Verdict::Ignore {
                    return None;
                }
                match notice.kind.as_str() {
                    // The turn is over, so nothing of it still waits for an approval.
                    KIND_ANSWERED => self.waiting.retain(|_, item| {
                        item.session != notice.session || item.kind != KIND_APPROVAL
                    }),
                    _ => {
                        let item = Waiting {
                            seq: notice.seq,
                            kind: notice.kind,
                            session: notice.session,
                            title: notice.title,
                        };
                        self.waiting.insert(item.seq, item);
                    }
                }
                match verdict {
                    Verdict::Notify(notification) => Some(notification),
                    _ => None,
                }
            }
            _ => None,
        }
    }

    /// The person opened `session`: nothing of it waits any more. True when something was cleared.
    pub fn opened(&mut self, session: &str) -> bool {
        let before = self.waiting.len();
        self.waiting.retain(|_, item| item.session != session);
        self.waiting.len() != before
    }

    /// Approvals and new shares that wait, oldest first.
    pub fn waiting(&self) -> impl Iterator<Item = &Waiting> {
        self.waiting.values()
    }

    /// The number for the dock badge.
    pub fn badge(&self) -> usize {
        self.waiting.len()
    }
}
