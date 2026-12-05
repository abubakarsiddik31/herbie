//! Policy for native notifications raised from the main window.
//!
//! The web page (bundled connect page or the server-delivered SPA) may ask the
//! shell to show a **native** notification, e.g. when a bot run finishes. All
//! policy lives here:
//!
//! - the request is validated (bounded, control-character-free text; an
//!   optional click-target path under the same strict charset as deep links);
//! - notifications are only shown while the page is unfocused;
//! - a rate limiter bounds how often a page can interrupt the user.

use crate::{deeplink::validate_target_path, AppError};
use serde::{Deserialize, Serialize};
use std::time::{Duration, Instant};

const MAX_TITLE: usize = 100;
const MAX_BODY: usize = 200;

/// How many notifications may be shown per sliding window.
pub const MAX_PER_WINDOW: usize = 5;
/// Length of the sliding window.
pub const WINDOW: Duration = Duration::from_secs(60);

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct NotificationRequest {
    pub title: String,
    #[serde(default)]
    pub body: String,
    /// Absolute path on the configured server the notification opens when
    /// clicked. Optional: without it, clicking just focuses the window.
    #[serde(default)]
    pub path: Option<String>,
}

fn clean(input: &str, max: usize) -> String {
    input
        .trim()
        .chars()
        .filter(|c| !c.is_control())
        .take(max)
        .collect()
}

impl NotificationRequest {
    /// Validate untrusted input into a bounded, log-safe request.
    pub fn validate(title: &str, body: &str, path: Option<&str>) -> Result<Self, AppError> {
        let title = clean(title, MAX_TITLE);
        if title.is_empty() {
            return Err(AppError::invalid("notification title is required"));
        }
        let body = clean(body, MAX_BODY);
        let path = match path.map(str::trim).filter(|p| !p.is_empty()) {
            None => None,
            Some(p) => {
                validate_target_path(p)?;
                Some(p.to_owned())
            }
        };
        Ok(Self { title, body, path })
    }
}

/// Sliding-window rate limiter for notification permits.
#[derive(Debug)]
pub struct RateLimiter {
    shown: Vec<Instant>,
    max: usize,
    window: Duration,
}

impl Default for RateLimiter {
    fn default() -> Self {
        Self::new(MAX_PER_WINDOW, WINDOW)
    }
}

impl RateLimiter {
    pub fn new(max: usize, window: Duration) -> Self {
        Self {
            shown: Vec::new(),
            max,
            window,
        }
    }

    /// Reserve one slot. Returns `false` (and reserves nothing) when the
    /// caller exceeded `max` notifications within the last `window`.
    pub fn try_acquire(&mut self, now: Instant) -> bool {
        self.shown.retain(|t| now.duration_since(*t) < self.window);
        if self.shown.len() >= self.max {
            return false;
        }
        self.shown.push(now);
        true
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    mod request {
        use super::*;

        #[test]
        fn validates_and_strips_control_characters() {
            let r = NotificationRequest::validate(
                "  Bot run finished  ",
                "line1\u{7}line2\ndone",
                Some("/chat/abc-123"),
            )
            .unwrap();
            assert_eq!(r.title, "Bot run finished");
            assert_eq!(r.body, "line1line2done", "all control chars are dropped");
            assert_eq!(r.path.as_deref(), Some("/chat/abc-123"));
        }

        #[test]
        fn truncates_long_text() {
            let title = "x".repeat(500);
            let body = "y".repeat(500);
            let r = NotificationRequest::validate(&title, &body, None).unwrap();
            assert_eq!(r.title.chars().count(), MAX_TITLE);
            assert_eq!(r.body.chars().count(), MAX_BODY);
        }

        #[test]
        fn requires_a_title() {
            assert!(NotificationRequest::validate("", "body", None).is_err());
            assert!(NotificationRequest::validate("   ", "body", None).is_err());
            assert!(
                NotificationRequest::validate("\u{0}\u{1}", "body", None).is_err(),
                "title made only of control chars must be rejected"
            );
        }

        #[test]
        fn path_must_pass_the_strict_charset() {
            for ok in ["/chat/1", "/research/abc~x_y", "/bots/42"] {
                assert!(
                    NotificationRequest::validate("t", "", Some(ok)).is_ok(),
                    "{ok}"
                );
            }
            for bad in [
                "//evil.com",
                "/a/../secret",
                "/a b",
                "chat/1",
                "/a%2F..%2Fb",
                &format!("/{}", "a".repeat(600)),
            ] {
                assert!(
                    NotificationRequest::validate("t", "", Some(bad)).is_err(),
                    "should reject {bad:?}"
                );
            }
            assert_eq!(
                NotificationRequest::validate("t", "", Some("  "))
                    .unwrap()
                    .path,
                None,
                "blank path means no click target"
            );
        }
    }

    #[test]
    fn limiter_allows_max_then_blocks_until_window_passes() {
        let mut limiter = RateLimiter::new(2, Duration::from_secs(10));
        let t0 = Instant::now();
        assert!(limiter.try_acquire(t0));
        assert!(limiter.try_acquire(t0 + Duration::from_secs(1)));
        assert!(!limiter.try_acquire(t0 + Duration::from_secs(2)));
        assert!(!limiter.try_acquire(t0 + Duration::from_secs(9)));
        assert!(limiter.try_acquire(t0 + Duration::from_secs(11)));
    }

    #[test]
    fn limiter_default_bounds_spam() {
        let mut limiter = RateLimiter::default();
        let t0 = Instant::now();
        for _ in 0..MAX_PER_WINDOW {
            assert!(limiter.try_acquire(t0));
        }
        assert!(!limiter.try_acquire(t0 + Duration::from_secs(1)));
    }
}
