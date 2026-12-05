//! Herbie desktop shell: a thin Tauri 2 client for a (self-)hosted Herbie
//! server. See `docs/adr/desktop-0001-architecture.md` and `desktop/GUIDE.md`.

mod commands;
mod connectivity;
mod keychain;
mod menu;
mod notify;
mod shortcut;
mod state;
mod tray;
mod updater;
mod window_state;

use herbie_desktop_core::{
    config,
    deeplink::{self, DeepLink},
    nav::{is_openable_externally, NavDecision},
    AppError,
};
use state::AppState;
use std::time::Duration;
use tauri::{
    webview::{NewWindowResponse, PageLoadEvent},
    AppHandle, CloseRequestApi, Manager, Runtime, WebviewUrl, WebviewWindow, WebviewWindowBuilder,
};
use url::Url;

pub(crate) const SMOKE_ENV: &str = "HERBIE_DESKTOP_SMOKE";
const SMOKE_TIMEOUT: Duration = Duration::from_secs(90);

/// Navigate a webview to a URL the caller has already validated.
pub(crate) fn navigate<R: Runtime>(window: &WebviewWindow<R>, url: Url) -> Result<(), AppError> {
    window.navigate(url).map_err(|e| {
        log::error!("navigate failed: {e}");
        AppError::internal()
    })
}

/// Show the bundled connect page (optionally pre-filling a server URL).
pub(crate) fn go_to_connect_page<R: Runtime>(app: &AppHandle<R>, prefill: Option<&str>) {
    let (Some(window), Some(state)) = (app.get_webview_window("main"), app.try_state::<AppState>())
    else {
        return;
    };
    if let Some(url) = state.connect_page(prefill) {
        let _ = navigate(&window, url);
    }
    let _ = window.show();
    let _ = window.set_focus();
}

/// Tray/shortcut: reveal and focus the window.
pub(crate) fn toggle_window<R: Runtime>(app: &AppHandle<R>) {
    let Some(window) = app.get_webview_window("main") else {
        return;
    };
    let visible = window.is_visible().unwrap_or(false);
    if visible {
        let _ = window.hide();
    } else {
        let _ = window.show();
        let _ = window.unminimize();
        let _ = window.set_focus();
    }
}

/// Tray: show the window and open the web app's new-chat view. Without a
/// server configured this lands on the connect page instead.
pub(crate) fn open_new_chat<R: Runtime>(app: &AppHandle<R>) {
    let Some(window) = app.get_webview_window("main") else {
        return;
    };
    let _ = window.show();
    let _ = window.unminimize();
    let _ = window.set_focus();
    let target = app
        .try_state::<AppState>()
        .and_then(|s| s.config().server())
        .and_then(|server| server.join_path("/chat").ok());
    match target {
        Some(url) => connectivity::goto_server_or_offline(app, &window, url),
        None => go_to_connect_page(app, None),
    }
}

fn open_in_browser(url: &Url) {
    if is_openable_externally(url) {
        if let Err(e) = tauri_plugin_opener::open_url(url.as_str(), None::<&str>) {
            log::warn!("could not open external link: {e}");
        }
    }
}

fn handle_deep_link<R: Runtime>(app: &AppHandle<R>, raw: &str) {
    // Never log the raw link: it may carry user-supplied query data.
    match deeplink::parse(raw) {
        Ok(DeepLink::Open { path }) => {
            let target = app
                .try_state::<AppState>()
                .and_then(|s| s.config().server())
                .and_then(|server| server.join_path(&path).ok());
            match (app.get_webview_window("main"), target) {
                (Some(window), Some(url)) => {
                    let _ = window.show();
                    let _ = window.set_focus();
                    connectivity::goto_server_or_offline(app, &window, url);
                }
                _ => go_to_connect_page(app, None),
            }
        }
        Ok(DeepLink::Connect { server }) => go_to_connect_page(app, Some(&server.as_string())),
        Err(e) => log::warn!("ignored invalid deep link: {e}"),
    }
}

/// Local page path that must NOT auto-continue (the offline screen).
fn is_connect_page(url: &Url) -> bool {
    matches!(url.path(), "/" | "/index.html")
}

fn build_main_window<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<WebviewWindow<R>> {
    let nav_app = app.clone();
    let load_app = app.clone();
    let window = WebviewWindowBuilder::new(app, "main", WebviewUrl::App("index.html".into()))
        .title("Herbie")
        .inner_size(1280.0, 840.0)
        .min_inner_size(900.0, 600.0)
        // Created hidden: the persisted geometry is validated (off-screen
        // guard) and applied before the window is shown.
        .visible(false)
        .initialization_script(notify::NOTIFICATION_SHIM)
        .on_navigation(move |url| {
            let policy = nav_app
                .try_state::<AppState>()
                .map(|s| s.nav_policy())
                .unwrap_or_default();
            match policy.decide(url) {
                NavDecision::Allow => true,
                NavDecision::OpenExternal => {
                    open_in_browser(url);
                    false
                }
                NavDecision::Block => {
                    log::warn!("blocked navigation (scheme {})", url.scheme());
                    false
                }
            }
        })
        .on_new_window(move |url, _features| {
            // window.open / target=_blank: never create webviews; links to the
            // web go to the system browser.
            open_in_browser(&url);
            NewWindowResponse::Deny
        })
        .on_page_load(move |window, payload| {
            if payload.event() != PageLoadEvent::Finished {
                return;
            }
            let url = payload.url();
            if !herbie_desktop_core::nav::is_local_app_url(url) || !is_connect_page(url) {
                return;
            }
            // Auto-continue to the configured server from the connect page,
            // unless the user explicitly asked to change it or the smoke test
            // must stay on the bundled page.
            let wants_change = url.query_pairs().any(|(k, _)| k == "change");
            if wants_change || std::env::var_os(SMOKE_ENV).is_some() {
                return;
            }
            if let Some(server) = load_app
                .try_state::<AppState>()
                .and_then(|s| s.config().server())
            {
                // Probe first: an unreachable server gets the offline screen,
                // not a blank webview error page.
                connectivity::goto_server_or_offline(&load_app, &window, server.url().clone());
            }
        })
        .build()?;
    Ok(window)
}

/// Window close: honour the close-to-tray setting (hide instead of exit),
/// otherwise persist the geometry and close for real.
fn close_requested<R: Runtime>(app: &AppHandle<R>, api: CloseRequestApi) {
    let close_to_tray = app
        .try_state::<AppState>()
        .map(|s| s.config().close_to_tray)
        .unwrap_or(false);
    if close_to_tray {
        if let Some(window) = app.get_webview_window("main") {
            let _ = window.hide();
        }
        api.prevent_close();
    } else {
        if let Err(e) = window_state::save_current(app) {
            log::warn!("window state not saved: {e}");
        }
    }
}

fn setup(app: &mut tauri::App) -> Result<(), Box<dyn std::error::Error>> {
    use tauri_plugin_deep_link::DeepLinkExt;

    let config_path = app.path().app_config_dir()?.join("config.json");
    let (cfg, warning) = config::load(&config_path);
    if let Some(w) = warning {
        log::warn!("{w}");
    }
    app.manage(AppState::new(
        config_path,
        cfg,
        Box::new(keychain::KeychainStore),
    ));

    app.set_menu(menu::build(app.handle())?)?;
    let window = build_main_window(app.handle())?;
    if let Some(state) = app.try_state::<AppState>() {
        state.set_local_url(window.url()?);
    }
    window_state::restore(&window);

    // Native notifications: click handler must exist before the first
    // notification is shown.
    notify::init(app.handle())?;
    // The configured server origin may raise notifications through the shim.
    if let Some(state) = app.try_state::<AppState>() {
        if let Some(server) = state.config().server() {
            notify::grant_server_ipc(app.handle(), &server);
        }
    }

    shortcut::register(app.handle());
    tray::build(app.handle());

    // Deep links: warm start (events) and cold start (launch URL).
    let handle = app.handle().clone();
    app.deep_link().on_open_url(move |event| {
        for url in event.urls() {
            handle_deep_link(&handle, url.as_str());
        }
    });
    if let Ok(Some(urls)) = app.deep_link().get_current() {
        for url in urls {
            handle_deep_link(app.handle(), url.as_str());
        }
    }
    // Packaged builds register the scheme via the installer; dev needs it done
    // at runtime on Linux/Windows.
    #[cfg(all(any(target_os = "linux", windows), debug_assertions))]
    {
        let _ = app.deep_link().register_all();
    }

    if std::env::var_os(SMOKE_ENV).is_some() {
        let handle = app.handle().clone();
        std::thread::spawn(move || {
            std::thread::sleep(SMOKE_TIMEOUT);
            log::error!("smoke test timed out: UI never reported ready");
            handle.exit(1);
        });
    }
    Ok(())
}

pub fn run() {
    use tauri_plugin_log::{RotationStrategy, Target, TargetKind};

    let log_plugin = tauri_plugin_log::Builder::new()
        .level(if cfg!(debug_assertions) {
            log::LevelFilter::Debug
        } else {
            log::LevelFilter::Info
        })
        .targets([
            Target::new(TargetKind::Stdout),
            Target::new(TargetKind::LogDir { file_name: None }),
        ])
        .rotation_strategy(RotationStrategy::KeepSome(5))
        .max_file_size(1_000_000)
        .build();

    let builder = tauri::Builder::default()
        // single-instance must be registered first.
        .plugin(tauri_plugin_single_instance::init(|app, _argv, _cwd| {
            // Deep-link URLs in argv are forwarded to the deep-link plugin by
            // the `deep-link` feature; we only need to surface the window.
            if let Some(w) = app.get_webview_window("main") {
                let _ = w.show();
                let _ = w.unminimize();
                let _ = w.set_focus();
            }
        }))
        .plugin(log_plugin)
        .plugin(tauri_plugin_deep_link::init())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_global_shortcut::Builder::new().build())
        .plugin(tauri_plugin_updater::Builder::new().build())
        .invoke_handler(tauri::generate_handler![
            commands::app_info,
            commands::report_ready,
            commands::get_server_url,
            commands::set_server_url,
            commands::clear_server_url,
            commands::retry_connection,
            commands::notify,
            commands::secret_set,
            commands::secret_delete,
            commands::secret_exists,
        ])
        .on_menu_event(menu::on_event)
        .setup(setup);

    let app = match builder.build(tauri::generate_context!()) {
        Ok(app) => app,
        Err(e) => {
            eprintln!("herbie desktop failed to start: {e}");
            std::process::exit(1);
        }
    };
    // `App::run` does not return: the event loop owns the thread until exit,
    // so there is no Result to handle here. Startup failures above exit(1).
    app.run(|app, event| {
        match event {
            tauri::RunEvent::WindowEvent {
                label,
                event: tauri::WindowEvent::CloseRequested { api, .. },
                ..
            } => {
                if label == "main" {
                    close_requested(app, api);
                }
            }
            // Covers tray Quit and any other exit path.
            tauri::RunEvent::ExitRequested { .. } => {
                if let Err(e) = window_state::save_current(app) {
                    log::warn!("window state not saved on exit: {e}");
                }
            }
            _ => {}
        }
    });
}
