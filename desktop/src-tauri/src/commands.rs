//! IPC commands. Every command:
//! 1. is listed in `build.rs`, `lib.rs` and `capabilities/main-local.json`;
//! 2. calls a guard first (defense in depth on top of the ACL);
//! 3. validates its input via `herbie-desktop-core` and returns `AppError`.
//!
//! See GUIDE.md "How to add an IPC command".

// Aliased: the `notify` command function below shares its name with the module.
use crate::notify as notifications;
use crate::{connectivity, navigate, state::AppState};
use herbie_desktop_core::{
    nav::is_local_app_url,
    notify::NotificationRequest,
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

/// [`guard`] with one documented exception: `notify` may also be called while
/// the main window shows the *configured* server origin (the SPA raises
/// notifications through the `window.Notification` shim). The origin is
/// re-checked here against the live config, so a stale or never-configured
/// origin is rejected even if an old runtime ACL entry lingers.
fn guard_allow_server_origin(
    window: &WebviewWindow,
    state: &State<'_, AppState>,
) -> Result<(), AppError> {
    let url = window.url().map_err(|_| AppError::forbidden())?;
    if window.label() != "main" {
        log::warn!("blocked IPC call from window {}", window.label());
        return Err(AppError::forbidden());
    }
    if is_local_app_url(&url) {
        return Ok(());
    }
    let server_origin = state.config().server().map(|s| s.url().origin());
    if server_origin.is_some_and(|o| o == url.origin()) {
        return Ok(());
    }
    log::warn!("blocked IPC call from a page outside the app and server origins");
    Err(AppError::forbidden())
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

/// Validate, persist and open the server. The window first shows the offline
/// screen when the server does not answer, so the user never faces a blank
/// webview. Also grants the server origin the single notification command.
#[tauri::command]
pub fn set_server_url(
    window: WebviewWindow,
    state: State<'_, AppState>,
    app: AppHandle,
    url: String,
) -> Result<String, AppError> {
    guard(&window)?;
    let server = ServerUrl::parse(&url)?;
    let canonical = server.as_string();
    state.update_config(|c| c.server_url = Some(canonical.clone()))?;
    log::info!("server configured");
    notifications::grant_server_ipc(&app, &server);
    connectivity::goto_server_or_offline(&app, &window, server.url().clone());
    Ok(canonical)
}

#[tauri::command]
pub fn clear_server_url(window: WebviewWindow, state: State<'_, AppState>) -> Result<(), AppError> {
    guard(&window)?;
    state.update_config(|c| c.server_url = None)
}

/// Offline screen's Retry: re-probe and return to the last server URL.
#[tauri::command]
pub async fn retry_connection(window: WebviewWindow, app: AppHandle) -> Result<(), AppError> {
    guard(&window)?;
    connectivity::retry_connection(&app, window).await
}

/// Raise a native notification on behalf of the main window. Only shown while
/// the page is unfocused and under the rate limit; click focuses the window
/// and opens the validated `path` on the configured server.
#[tauri::command]
pub fn notify(
    window: WebviewWindow,
    app: AppHandle,
    state: State<'_, AppState>,
    title: String,
    body: String,
    path: Option<String>,
) -> Result<(), AppError> {
    guard_allow_server_origin(&window, &state)?;
    let request = NotificationRequest::validate(&title, &body, path.as_deref())?;
    if window.is_focused().unwrap_or(true) {
        return Ok(());
    }
    if !state.notify_permit() {
        log::warn!("notification dropped: rate limit reached");
        return Ok(());
    }
    notifications::show(&app, &request)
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
