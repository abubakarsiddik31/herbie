//! User-initiated update check. Updates are signature-verified by the updater
//! plugin against the public key in `tauri.conf.json`; the check is Rust-side
//! only, so the webview never gets updater permissions.

use tauri::{AppHandle, Runtime};
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};
use tauri_plugin_updater::UpdaterExt;

pub fn check_interactive<R: Runtime>(app: AppHandle<R>) {
    tauri::async_runtime::spawn(async move {
        let result = match app.updater() {
            Ok(updater) => updater.check().await,
            Err(e) => Err(e),
        };
        match result {
            Ok(Some(update)) => {
                let version = update.version.clone();
                let handle = app.clone();
                app.dialog()
                    .message(format!("Herbie {version} is available. Install now?"))
                    .title("Update available")
                    .kind(MessageDialogKind::Info)
                    .buttons(MessageDialogButtons::OkCancelCustom(
                        "Install".into(),
                        "Later".into(),
                    ))
                    .show(move |install| {
                        if !install {
                            return;
                        }
                        tauri::async_runtime::spawn(async move {
                            match update.download_and_install(|_, _| {}, || {}).await {
                                Ok(()) => handle.restart(),
                                Err(e) => {
                                    log::error!("update install failed: {e}");
                                    notify(
                                        &handle,
                                        "Update failed",
                                        "The update could not be installed.",
                                    );
                                }
                            }
                        });
                    });
            }
            Ok(None) => notify(&app, "Up to date", "You are running the latest version."),
            Err(e) => {
                log::warn!("update check failed: {e}");
                notify(
                    &app,
                    "Update check failed",
                    "Could not check for updates right now.",
                );
            }
        }
    });
}

fn notify<R: Runtime>(app: &AppHandle<R>, title: &str, message: &str) {
    app.dialog()
        .message(message)
        .title(title)
        .kind(MessageDialogKind::Info)
        .show(|_| {});
}
