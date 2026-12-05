//! Native notification bridge.
//!
//! Server events (bot run finished/failed, deep research done) surface in the
//! webview as standard web `Notification` calls. Tauri's WebKitGTK webview has
//! no Notifications API and no click handling, so the shell provides it:
//!
//! 1. [`NOTIFICATION_SHIM`] is injected at webview creation and replaces
//!    `window.Notification` on every page (local and server-served alike).
//!    While the page is focused it does nothing (the SPA shows its own
//!    feedback); while unfocused it calls the allowlisted `notify` command.
//! 2. The `notify` command validates the request in
//!    `herbie-desktop-core::notify`, re-checks focus, applies a rate limit and
//!    shows the notification through `tauri-plugin-notification` (Rust-side
//!    only; no notification permission is ever granted to the webview).
//! 3. A click ("tap") focuses the window and navigates to the request's
//!    validated in-app path on the configured server.
//!
//! ACL: `allow-notify` is granted to the main window for bundled pages via
//! `capabilities/main-local.json`. For the *server* origin it is added at
//! runtime — exactly one command, exactly the user-configured origin, no other
//! command or origin ever gets IPC (see [`grant_server_ipc`]).
//!
//! Known limitation: on Windows the webview IPC goes over `http://ipc.localhost`,
//! which the server's own CSP must allow; Linux/macOS deliver IPC through
//! script message handlers unaffected by page CSP.

use crate::{navigate, state::AppState};
use herbie_desktop_core::{
    deeplink::validate_target_path, notify::NotificationRequest, server_url::ServerUrl, AppError,
};
use tauri::{ipc::CapabilityBuilder, AppHandle, Manager, Runtime};
use tauri_plugin_notification::{Action, ActionType, NotificationExt};

/// Runtime capability id: the single command the server origin may invoke.
pub const RUNTIME_CAPABILITY_ID: &str = "runtime-server-notify";
/// The one permission a remote page may ever use.
pub const RUNTIME_PERMISSION: &str = "allow-notify";
/// Action type + action shown on every notification; clicking either counts
/// as "open".
const ACTION_TYPE: &str = "herbie-open";
const ACTION_OPEN: &str = "open-herbie";
/// `extra` key carrying the validated click target path.
const EXTRA_PATH: &str = "path";

/// Injected before any page script runs. Overwrites `window.Notification`
/// with a bridge to the `notify` IPC command. Written defensively: any failure
/// is swallowed — notifications are optional sugar, never a crash.
pub const NOTIFICATION_SHIM: &str = r#"(function () {
  "use strict";
  if (!window.__TAURI_INTERNALS__) return;
  var MAX_TITLE = 100, MAX_BODY = 200, MAX_PATH = 512;
  function clean(value, max) {
    var s = String(value == null ? "" : value).trim();
    var out = "";
    for (var i = 0; i < s.length && out.length < max; i++) {
      var code = s.charCodeAt(i);
      if (code > 31 && code !== 127) out += s.charAt(i);
    }
    return out;
  }
  function HerbieNotification(title, options) {
    options = options || {};
    var t = clean(title, MAX_TITLE);
    var b = clean(options.body, MAX_BODY);
    var p = clean(options.path, MAX_PATH);
    if (t && document.hasFocus && !document.hasFocus()) {
      var args = { title: t, body: b };
      if (p) args.path = p;
      try { window.__TAURI_INTERNALS__.invoke("notify", args)["catch"](function () {}); } catch (e) {}
    }
    this.title = t;
  }
  HerbieNotification.prototype.close = function () {};
  HerbieNotification.prototype.addEventListener = function () {};
  HerbieNotification.prototype.removeEventListener = function () {};
  HerbieNotification.permission = "granted";
  HerbieNotification.maxActions = 2;
  HerbieNotification.requestPermission = function (callback) {
    if (typeof callback === "function") callback("granted");
    return Promise.resolve("granted");
  };
  Object.defineProperty(window, "Notification", {
    value: HerbieNotification,
    writable: false,
    configurable: false,
  });
})();
"#;

/// Grant `allow-notify` (and nothing else) to the main window when it shows
/// the configured server origin. Requires the tauri `dynamic-acl` feature.
pub fn grant_server_ipc<R: Runtime>(app: &AppHandle<R>, server: &ServerUrl) {
    let pattern = format!("{}/*", server.as_string());
    let capability = CapabilityBuilder::new(RUNTIME_CAPABILITY_ID)
        .local(false)
        .window("main")
        .remote(pattern.clone())
        .permission(RUNTIME_PERMISSION);
    if let Err(e) = app.add_capability(capability) {
        log::warn!("could not grant notification scope to server origin: {e}");
    } else {
        log::debug!("notification IPC granted to the configured server origin");
    }
}

/// Register the action handler once at startup. Must run before the first
/// notification is shown: only notifications shown while a handler exists
/// report clicks back.
pub fn init<R: Runtime>(app: &AppHandle<R>) -> Result<(), crate::AppError> {
    let notification = app.notification();
    notification
        .register_action_types(vec![ActionType::builder(ACTION_TYPE)
            .actions(vec![Action::builder(ACTION_OPEN, "Show Herbie").build()])
            .build()])
        .map_err(|e| {
            log::error!("notification action registration failed: {e}");
            AppError::internal()
        })?;
    let handle = app.clone();
    notification
        .on_action(move |performed| {
            let id = performed.action_id();
            if id != "tap" && id != ACTION_OPEN {
                return;
            }
            let raw_path = performed
                .notification()
                .and_then(|n| n.extra().get(EXTRA_PATH))
                .and_then(|v| v.as_str())
                .map(str::to_owned);
            open_notification_target(&handle, raw_path);
        })
        .map_err(|e| {
            log::error!("notification click handler registration failed: {e}");
            AppError::internal()
        })
}

/// Notification click: focus the window; navigate to the (re-validated) path.
fn open_notification_target<R: Runtime>(app: &AppHandle<R>, raw_path: Option<String>) {
    let Some(window) = app.get_webview_window("main") else {
        return;
    };
    let _ = window.show();
    let _ = window.unminimize();
    let _ = window.set_focus();
    let Some(raw) = raw_path else {
        return;
    };
    // The extra payload came from our own notification, but treat it as
    // untrusted anyway: re-validate against the *current* server.
    if let Err(e) = validate_target_path(&raw) {
        log::warn!("ignored invalid notification path: {e}");
        return;
    }
    let Some(target) = app
        .try_state::<AppState>()
        .and_then(|s| s.config().server())
        .and_then(|server| server.join_path(&raw).ok())
    else {
        return;
    };
    let _ = navigate(&window, target);
}

/// Show a validated request as a native notification.
pub fn show<R: Runtime>(app: &AppHandle<R>, request: &NotificationRequest) -> Result<(), AppError> {
    let mut builder = app.notification().builder().title(request.title.clone());
    if !request.body.is_empty() {
        builder = builder.body(request.body.clone());
    }
    if let Some(path) = &request.path {
        builder = builder.extra(EXTRA_PATH, path.clone());
    }
    builder.action_type_id(ACTION_TYPE).show().map_err(|e| {
        log::error!("notification failed: {e}");
        AppError::internal()
    })
}
