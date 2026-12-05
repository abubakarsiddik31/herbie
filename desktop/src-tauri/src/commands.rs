//! IPC commands. Every command:
//! 1. is listed in `build.rs`, `lib.rs` and `capabilities/main-local.json`;
//! 2. calls [`guard`] first (defense in depth on top of the ACL);
//! 3. validates its input via `herbie-desktop-core` and returns `AppError`.
//!
//! See GUIDE.md "How to add an IPC command".

use crate::{navigate, state::AppState};
use herbie_desktop_core::{
    nav::is_local_app_url,
    secrets::{SecretError, SecretKey},
    server_url::ServerUrl,
    AppError,
};
use serde::Serialize;
use tauri::{AppHandle, State, WebviewWindow};

/// Reject calls that do not come from the main window showing bundled UI.
/// The ACL already withholds these commands from remote pages; this makes a
/// capability misconfiguration fail closed.
fn guard(window: &WebviewWindow) -> Result<(), AppError> {
    let url = window.url().map_err(|_| AppError::forbidden())?;
    if window.label() == "main" && is_local_app_url(&url) {
        Ok(())
    } else {
        log::warn!("blocked IPC call from non-local page");
        Err(AppError::forbidden())
    }
}

#[derive(Serialize)]
pub struct AppInfo {
    version: &'static str,
    platform: &'static str,
}

#[tauri::command]
pub fn app_info(window: WebviewWindow) -> Result<AppInfo, AppError> {
    guard(&window)?;
    Ok(AppInfo {
        version: env!("CARGO_PKG_VERSION"),
        platform: std::env::consts::OS,
    })
}

/// Called by the bundled UI once it has rendered. Drives the CI smoke test.
#[tauri::command]
pub fn report_ready(window: WebviewWindow, app: AppHandle) -> Result<(), AppError> {
    guard(&window)?;
    log::info!("ui ready");
    if std::env::var_os(crate::SMOKE_ENV).is_some() {
        log::info!("smoke test passed, exiting");
        app.exit(0);
    }
    Ok(())
}

#[tauri::command]
pub fn get_server_url(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<Option<String>, AppError> {
    guard(&window)?;
    Ok(state.config().server().map(|s| s.as_string()))
}

/// Validate, persist and open the server. The new URL is only navigated to if
/// saving succeeded.
#[tauri::command]
pub fn set_server_url(
    window: WebviewWindow,
    state: State<'_, AppState>,
    url: String,
) -> Result<String, AppError> {
    guard(&window)?;
    let server = ServerUrl::parse(&url)?;
    let canonical = server.as_string();
    state.update_config(|c| c.server_url = Some(canonical.clone()))?;
    log::info!("server configured");
    navigate(&window, server.url().clone())?;
    Ok(canonical)
}

#[tauri::command]
pub fn clear_server_url(window: WebviewWindow, state: State<'_, AppState>) -> Result<(), AppError> {
    guard(&window)?;
    state.update_config(|c| c.server_url = None)
}

fn secret_err(e: SecretError) -> AppError {
    match e {
        SecretError::InvalidValue => AppError::invalid("secret is empty or too long"),
        SecretError::Backend(cause) => {
            log::error!("keychain error: {cause}");
            AppError::internal()
        }
    }
}

#[tauri::command]
pub fn secret_set(
    window: WebviewWindow,
    state: State<'_, AppState>,
    key: SecretKey,
    value: String,
) -> Result<(), AppError> {
    guard(&window)?;
    state.secrets.set(key, &value).map_err(secret_err)
}

#[tauri::command]
pub fn secret_delete(
    window: WebviewWindow,
    state: State<'_, AppState>,
    key: SecretKey,
) -> Result<(), AppError> {
    guard(&window)?;
    state.secrets.delete(key).map_err(secret_err)
}

/// Existence check only: secret values never cross into the webview.
#[tauri::command]
pub fn secret_exists(
    window: WebviewWindow,
    state: State<'_, AppState>,
    key: SecretKey,
) -> Result<bool, AppError> {
    guard(&window)?;
    state
        .secrets
        .get(key)
        .map(|v| v.is_some())
        .map_err(secret_err)
}
