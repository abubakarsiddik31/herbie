//! Window state: capture on close/quit, validate and restore on startup.
//!
//! Persistence goes through `Config` (`config.json`), per GUIDE.md — no
//! sidecar files, no plugin-owned store. Values are physical pixels; the
//! off-screen guard lives in `herbie-desktop-core::window_state` and runs on
//! every restore, so a stale rectangle for a monitor that has since gone away
//! is ignored in favour of the defaults.

use crate::state::AppState;
use herbie_desktop_core::window_state::{restore_plan, MonitorArea, RestorePlan, WindowState};
use tauri::{AppHandle, Manager, PhysicalPosition, PhysicalSize, Runtime, WebviewWindow};

/// Apply a validated restore plan to the (hidden) window, then show it.
pub fn restore<R: Runtime>(window: &WebviewWindow<R>) {
    let Some(app) = window.app_handle().try_state::<AppState>() else {
        let _ = window.show();
        return;
    };
    let saved = app.config().window;
    let plan = saved.as_ref().and_then(|s| {
        let monitors: Vec<MonitorArea> = window
            .available_monitors()
            .unwrap_or_default()
            .iter()
            .map(|m| {
                MonitorArea::new(
                    m.position().x,
                    m.position().y,
                    m.size().width,
                    m.size().height,
                )
            })
            .collect();
        restore_plan(s, &monitors)
    });
    match plan {
        Some(RestorePlan::Maximized) => {
            let _ = window.maximize();
        }
        Some(RestorePlan::Rect {
            x,
            y,
            width,
            height,
        }) => {
            let _ = window.set_size(PhysicalSize::new(width, height));
            let _ = window.set_position(PhysicalPosition::new(x, y));
        }
        None => {
            if saved.is_some() {
                log::warn!("saved window state ignored: not visible on any current monitor");
            }
            let _ = window.center();
        }
    }
    let _ = window.show();
}

/// Snapshot the window into `Config`. Never blocks on errors: a failed save
/// loses one geometry update, nothing else.
pub fn save_current<R: Runtime>(app: &AppHandle<R>) -> Result<(), crate::AppError> {
    let Some(state) = app.try_state::<AppState>() else {
        return Ok(());
    };
    let Some(window) = app.get_webview_window("main") else {
        return Ok(());
    };
    let maximized = window.is_maximized().unwrap_or(false);
    let (Ok(pos), Ok(size)) = (window.outer_position(), window.inner_size()) else {
        return Ok(());
    };
    let snapshot = WindowState {
        x: pos.x,
        y: pos.y,
        width: size.width,
        height: size.height,
        maximized,
    };
    state.update_config(|c| c.window = Some(snapshot))?;
    Ok(())
}
