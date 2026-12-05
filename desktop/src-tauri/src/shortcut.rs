//! Global shortcut: show/focus the window and focus the composer.
//!
//! Configured via `Config::global_shortcut` (default
//! `CommandOrControl+Shift+Space`), validated in
//! `herbie-desktop-core::shortcut`. Registration can fail — another
//! application may already hold the combination, or the desktop may not
//! support global shortcuts (CI's xvfb). That is handled, not fatal: the
//! failure is logged and surfaced once as a native notification, and the app
//! keeps running.

use crate::state::AppState;
use herbie_desktop_core::shortcut::{validate_shortcut, DEFAULT_SHORTCUT};
use tauri::{AppHandle, Manager, Runtime};
use tauri_plugin_global_shortcut::{GlobalShortcutExt, ShortcutState};
use tauri_plugin_notification::NotificationExt;

/// Register the configured accelerator. Best-effort.
pub fn register<R: Runtime>(app: &AppHandle<R>) {
    let configured = app
        .try_state::<AppState>()
        .map(|s| s.config().shortcut_or_default())
        .unwrap_or_else(|| DEFAULT_SHORTCUT.to_owned());
    let validated = match validate_shortcut(&configured) {
        Ok(()) => configured,
        Err(e) => {
            log::warn!("configured shortcut rejected: {e}");
            DEFAULT_SHORTCUT.to_owned()
        }
    };
    let result = app
        .global_shortcut()
        .on_shortcut(validated.as_str(), |app, _shortcut, event| {
            if event.state == ShortcutState::Pressed {
                activate(app);
            }
        });
    if let Err(e) = result {
        // Common cause: the combination is taken by another application.
        log::warn!("global shortcut {validated} not registered: {e}");
        notify_conflict(app, &validated);
    }
}

/// Show + focus the window, then hand focus to the web app's composer by
/// replaying its own documented shortcut (`/` focuses the composer, see the
/// frontend's ShortcutsDialog). On the bundled page this is a no-op.
fn activate<R: Runtime>(app: &AppHandle<R>) {
    let Some(window) = app.get_webview_window("main") else {
        return;
    };
    let _ = window.show();
    let _ = window.unminimize();
    let _ = window.set_focus();
    let _ = window.eval(
        "window.dispatchEvent(new KeyboardEvent('keydown', { key: '/', cancelable: true }));",
    );
}

fn notify_conflict<R: Runtime>(app: &AppHandle<R>, shortcut: &str) {
    // The same plugin is used Rust-side; the webview has no notification
    // permission. Failures here are logged and dropped.
    let _ = app
        .notification()
        .builder()
        .title("Herbie")
        .body(format!(
            "Global shortcut unavailable ({shortcut}). Another app may be using it."
        ))
        .show();
}
