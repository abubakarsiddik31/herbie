//! Native application menu + routing for tray menu events.
//!
//! The Edit menu is required on macOS for copy/paste shortcuts to work.
//! Tray menu items (see `tray.rs`) share this handler: Tauri routes all menu
//! events through the app-wide listener, and the ids are namespaced to avoid
//! collisions.

use crate::{go_to_connect_page, updater};
use tauri::{
    menu::{CheckMenuItem, Menu, MenuBuilder, MenuEvent, MenuItemBuilder, SubmenuBuilder},
    AppHandle, Manager, Runtime,
};

pub const ID_CHANGE_SERVER: &str = "change_server";
pub const ID_CHECK_UPDATES: &str = "check_updates";
pub const ID_RELOAD: &str = "reload";
pub const ID_CLOSE_TO_TRAY: &str = "close_to_tray";

pub fn build<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<Menu<R>> {
    let close_to_tray = CheckMenuItem::with_id(
        app,
        ID_CLOSE_TO_TRAY,
        "Close to Tray",
        true,
        app.try_state::<crate::state::AppState>()
            .map(|s| s.config().close_to_tray)
            .unwrap_or(false),
        None::<&str>,
    )?;
    let change_server = MenuItemBuilder::with_id(ID_CHANGE_SERVER, "Change Server…").build(app)?;
    let check_updates =
        MenuItemBuilder::with_id(ID_CHECK_UPDATES, "Check for Updates…").build(app)?;
    let reload = MenuItemBuilder::with_id(ID_RELOAD, "Reload")
        .accelerator("CmdOrCtrl+R")
        .build(app)?;

    let app_menu = SubmenuBuilder::new(app, "Herbie")
        .about(None)
        .separator()
        .item(&close_to_tray)
        .separator()
        .item(&change_server)
        .item(&check_updates)
        .separator()
        .quit()
        .build()?;
    // The Edit menu is required on macOS for copy/paste shortcuts to work.
    let edit = SubmenuBuilder::new(app, "Edit")
        .undo()
        .redo()
        .separator()
        .cut()
        .copy()
        .paste()
        .select_all()
        .build()?;
    let view = SubmenuBuilder::new(app, "View").item(&reload).build()?;
    let window = SubmenuBuilder::new(app, "Window")
        .minimize()
        .close_window()
        .build()?;

    MenuBuilder::new(app)
        .items(&[&app_menu, &edit, &view, &window])
        .build()
}

pub fn on_event<R: Runtime>(app: &AppHandle<R>, event: MenuEvent) {
    let id = event.id().as_ref();
    if crate::tray::handles(id) {
        crate::tray::on_event(app, id);
        return;
    }
    match id {
        ID_CHANGE_SERVER => go_to_connect_page(app, None),
        ID_CHECK_UPDATES => updater::check_interactive(app.clone()),
        ID_RELOAD => {
            if let Some(w) = app.get_webview_window("main") {
                let _ = w.reload();
            }
        }
        ID_CLOSE_TO_TRAY => update_close_to_tray(app),
        _ => {}
    }
}

/// The checkbox already flipped visually (muda toggles it); read the new
/// state and persist it.
fn update_close_to_tray<R: Runtime>(app: &AppHandle<R>) {
    let checked = app
        .menu()
        .and_then(|m| m.get(ID_CLOSE_TO_TRAY))
        .and_then(|item| item.as_check_menuitem().cloned())
        .and_then(|item| item.is_checked().ok())
        .unwrap_or(false);
    let Some(state) = app.try_state::<crate::state::AppState>() else {
        return;
    };
    if let Err(e) = state.update_config(|c| c.close_to_tray = checked) {
        log::warn!("could not save close-to-tray setting: {e}");
        if let Some(item) = app
            .menu()
            .and_then(|m| m.get(ID_CLOSE_TO_TRAY))
            .and_then(|i| i.as_check_menuitem().cloned())
        {
            let _ = item.set_checked(!checked);
        }
    }
}
