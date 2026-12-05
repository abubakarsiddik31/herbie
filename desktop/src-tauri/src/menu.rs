//! Native application menu.

use crate::{go_to_connect_page, updater};
use tauri::{
    menu::{Menu, MenuBuilder, MenuEvent, MenuItemBuilder, SubmenuBuilder},
    AppHandle, Manager, Runtime,
};

pub const ID_CHANGE_SERVER: &str = "change_server";
pub const ID_CHECK_UPDATES: &str = "check_updates";
pub const ID_RELOAD: &str = "reload";

pub fn build<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<Menu<R>> {
    let change_server = MenuItemBuilder::with_id(ID_CHANGE_SERVER, "Change Server…").build(app)?;
    let check_updates =
        MenuItemBuilder::with_id(ID_CHECK_UPDATES, "Check for Updates…").build(app)?;
    let reload = MenuItemBuilder::with_id(ID_RELOAD, "Reload")
        .accelerator("CmdOrCtrl+R")
        .build(app)?;

    let app_menu = SubmenuBuilder::new(app, "Herbie")
        .about(None)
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
    match event.id().as_ref() {
        ID_CHANGE_SERVER => go_to_connect_page(app, None),
        ID_CHECK_UPDATES => updater::check_interactive(app.clone()),
        ID_RELOAD => {
            if let Some(w) = app.get_webview_window("main") {
                let _ = w.reload();
            }
        }
        _ => {}
    }
}
