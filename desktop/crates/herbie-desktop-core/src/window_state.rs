//! Persisted window geometry and the off-screen guard applied on restore.
//!
//! The saved values are **physical** pixels, exactly what Tauri reports
//! (`outer_position`/`inner_size`). Restoring is always revalidated against
//! the monitors the window currently sees: a laptop docked differently, a
//! disconnected display or a hand-edited `config.json` must never leave the
//! window off-screen or unusable.

use serde::{Deserialize, Serialize};

/// A saved window rectangle plus the maximized flag.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct WindowState {
    pub x: i32,
    pub y: i32,
    pub width: u32,
    pub height: u32,
    pub maximized: bool,
}

/// Sanity bounds for a saved size; the window manager enforces the real
/// minimum (900x600 for the main window), this only rejects nonsense.
const MIN_SIZE: u32 = 200;
const MAX_SIZE: u32 = 16_384;

/// A monitor as seen at restore time (physical pixels).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct MonitorArea {
    pub x: i32,
    pub y: i32,
    pub width: u32,
    pub height: u32,
}

impl MonitorArea {
    pub fn new(x: i32, y: i32, width: u32, height: u32) -> Self {
        Self {
            x,
            y,
            width,
            height,
        }
    }

    fn intersects_margin(&self, s: &WindowState, margin: u32) -> bool {
        // i64 math: physical coordinates may overflow i32 when summed.
        let (left, top) = (i64::from(self.x), i64::from(self.y));
        let (right, bottom) = (left + i64::from(self.width), top + i64::from(self.height));
        let (w_left, w_top) = (i64::from(s.x), i64::from(s.y));
        let (w_right, w_bottom) = (w_left + i64::from(s.width), w_top + i64::from(s.height));
        let overlap_w = right.min(w_right).saturating_sub(left.max(w_left));
        let overlap_h = bottom.min(w_bottom).saturating_sub(top.max(w_top));
        overlap_w >= i64::from(margin) && overlap_h >= i64::from(margin)
    }
}

/// How to restore the window.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RestorePlan {
    /// Only the maximized flag survives; the window manager picks bounds.
    Maximized,
    /// Restore to the exact rectangle (already validated as visible).
    /// Physical pixels, as returned by `outer_position`/`inner_size`.
    Rect {
        x: i32,
        y: i32,
        width: u32,
        height: u32,
    },
}

/// Minimum visible area (physical px) that must stay inside some monitor's
/// work area for a saved rectangle to be considered restorable.
const MIN_VISIBLE: u32 = 100;

/// Drop a saved state that is structural nonsense (`sanitize` step).
pub fn is_sane(state: &WindowState) -> bool {
    (MIN_SIZE..=MAX_SIZE).contains(&state.width) && (MIN_SIZE..=MAX_SIZE).contains(&state.height)
}

/// Validate a saved window state against the monitors currently available.
///
/// Returns `None` when the state must be ignored (garbage sizes, or the
/// rectangle would leave less than [`MIN_VISIBLE`] visible on every monitor).
pub fn restore_plan(state: &WindowState, monitors: &[MonitorArea]) -> Option<RestorePlan> {
    if !is_sane(state) {
        return None;
    }
    if state.maximized {
        // A maximized window was fully visible wherever it was; the manager
        // re-maximizes onto a current monitor, so no rectangle check is needed.
        return Some(RestorePlan::Maximized);
    }
    if monitors.is_empty() {
        return None;
    }
    if monitors
        .iter()
        .any(|m| m.intersects_margin(state, MIN_VISIBLE))
    {
        Some(RestorePlan::Rect {
            x: state.x,
            y: state.y,
            width: state.width,
            height: state.height,
        })
    } else {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn state(x: i32, y: i32, width: u32, height: u32, maximized: bool) -> WindowState {
        WindowState {
            x,
            y,
            width,
            height,
            maximized,
        }
    }

    fn laptop() -> MonitorArea {
        MonitorArea::new(0, 0, 1920, 1080)
    }

    #[test]
    fn serde_roundtrip_and_unknown_fields_rejected() {
        let s = state(10, -20, 1280, 840, true);
        let json = serde_json::to_string(&s).unwrap();
        assert_eq!(
            serde_json::from_str::<WindowState>(&json).unwrap(),
            s,
            "{json}"
        );
        assert!(serde_json::from_str::<WindowState>(
            r#"{"x":0,"y":0,"width":100,"height":100,"maximized":false,"evil":1}"#
        )
        .is_err());
    }

    #[test]
    fn sane_bounds() {
        assert!(is_sane(&state(0, 0, 1280, 840, false)));
        assert!(!is_sane(&state(0, 0, 0, 840, false)));
        assert!(!is_sane(&state(0, 0, 100, 100, false)));
        assert!(!is_sane(&state(0, 0, 99_999, 840, false)));
    }

    #[test]
    fn maximized_needs_no_geometry_check() {
        let s = state(-50_000, -50_000, 1280, 840, true);
        assert_eq!(
            restore_plan(&s, &[laptop()]),
            Some(RestorePlan::Maximized),
            "a maximized window always fits whatever monitor it lands on"
        );
        assert_eq!(restore_plan(&s, &[]), Some(RestorePlan::Maximized));
        assert_eq!(
            restore_plan(&state(0, 0, 5, 5, true), &[]),
            None,
            "garbage sizes are dropped even when maximized"
        );
    }

    #[test]
    fn fully_offscreen_is_rejected() {
        let s = state(-10_000, 0, 1280, 840, false);
        assert_eq!(restore_plan(&s, &[laptop()]), None);
        let s = state(5_000, 5_000, 1280, 840, false);
        assert_eq!(restore_plan(&s, &[laptop()]), None);
        let s = state(-8_000, 0, 1280, 840, false);
        assert_eq!(restore_plan(&s, &[laptop()]), None);
    }

    #[test]
    fn mostly_visible_survives_partially_offscreen() {
        // 600px of a 1280x840 window hang off the left edge of the laptop.
        let s = state(-600, 100, 1280, 840, false);
        assert!(restore_plan(&s, &[laptop()]).is_some());
    }

    #[test]
    fn barely_visible_is_rejected() {
        // Only 50px visible on the right edge: below MIN_VISIBLE.
        let s = state(1_870, 0, 1280, 840, false);
        assert_eq!(restore_plan(&s, &[laptop()]), None);
    }

    #[test]
    fn second_monitor_is_considered() {
        let external = MonitorArea::new(1920, 0, 2560, 1440);
        let s = state(2_500, 100, 1280, 840, false);
        assert!(restore_plan(&s, &[laptop(), external]).is_some());
        // same rectangle with the external display unplugged
        assert_eq!(restore_plan(&s, &[laptop()]), None);
    }

    #[test]
    fn no_monitors_means_defaults() {
        let s = state(0, 0, 1280, 840, false);
        assert_eq!(restore_plan(&s, &[]), None);
    }
}
