//! System tray icon with its context menu (Show/Hide, New Chat, Quit).
//!
//! The tray must never keep the app alive against the user's wishes: Quit is
//! the only way out of close-to-tray mode and always exits. Building the tray
//! is best-effort: a desktop without a tray (CI's xvfb, minimal WMs) must not
//! break startup, so failures are logged and the app runs without an icon.

use crate::{open_new_chat, toggle_window};
use tauri::{
    image::Image,
    menu::{MenuBuilder, MenuItemBuilder},
    tray::TrayIconBuilder,
    AppHandle, Runtime,
};

pub const TRAY_ID: &str = "herbie-tray";
pub const ID_TOGGLE: &str = "tray-toggle";
pub const ID_NEW_CHAT: &str = "tray-new-chat";
pub const ID_QUIT: &str = "tray-quit";

pub fn build<R: Runtime>(app: &AppHandle<R>) {
    let toggle = match MenuItemBuilder::with_id(ID_TOGGLE, "Show / Hide").build(app) {
        Ok(i) => i,
        Err(e) => {
            log::warn!("tray unavailable: {e}");
            return;
        }
    };
    let new_chat = match MenuItemBuilder::with_id(ID_NEW_CHAT, "New Chat").build(app) {
        Ok(i) => i,
        Err(e) => {
            log::warn!("tray unavailable: {e}");
            return;
        }
    };
    let quit = match MenuItemBuilder::with_id(ID_QUIT, "Quit Herbie").build(app) {
        Ok(i) => i,
        Err(e) => {
            log::warn!("tray unavailable: {e}");
            return;
        }
    };
    let menu = match MenuBuilder::new(app)
        .item(&toggle)
        .item(&new_chat)
        .separator()
        .item(&quit)
        .build()
    {
        Ok(m) => m,
        Err(e) => {
            log::warn!("tray unavailable: {e}");
            return;
        }
    };

    let icon = Image::from_bytes(include_bytes!("../icons/32x32.png"));
    let builder = TrayIconBuilder::with_id(TRAY_ID)
        .tooltip("Herbie")
        .menu(&menu)
        // The menu is the primary interaction on Linux (click events are not
        // reported there); on Windows/macOS a left click opens the menu too.
        .show_menu_on_left_click(true);
    let builder = match icon {
        Ok(icon) => builder.icon(icon),
        Err(e) => {
            log::warn!("tray icon decode failed, using default: {e}");
            builder
        }
    };
    // Tray menu item events also arrive in the app-wide menu handler
    // (`menu::on_event`), which owns all ids — no extra handler here.
    if let Err(e) = builder.build(app) {
        log::warn!("tray unavailable: {e}");
    }
}

/// Whether the given menu event id belongs to the tray menu.
pub fn handles(id: &str) -> bool {
    matches!(id, ID_TOGGLE | ID_NEW_CHAT | ID_QUIT)
}

pub fn on_event<R: Runtime>(app: &AppHandle<R>, id: &str) {
    match id {
        ID_TOGGLE => toggle_window(app),
        ID_NEW_CHAT => open_new_chat(app),
        ID_QUIT => {
            if let Err(e) = crate::window_state::save_current(app) {
                log::warn!("window state not saved on quit: {e}");
            }
            log::info!("quit from tray");
            app.exit(0);
        }
        _ => {}
    }
}
