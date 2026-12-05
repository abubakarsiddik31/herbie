//! Herbie desktop shell: a thin Tauri 2 client for a (self-)hosted Herbie
//! server. See `docs/adr/desktop-0001-architecture.md` and `desktop/GUIDE.md`.

mod commands;
mod keychain;
mod menu;
mod state;
mod updater;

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
    AppHandle, Manager, Runtime, WebviewUrl, WebviewWindow, WebviewWindowBuilder,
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
                    let _ = navigate(&window, url);
                    let _ = window.show();
                    let _ = window.set_focus();
                }
                _ => go_to_connect_page(app, None),
            }
        }
        Ok(DeepLink::Connect { server }) => go_to_connect_page(app, Some(&server.as_string())),
        Err(e) => log::warn!("ignored invalid deep link: {e}"),
    }
}

fn build_main_window<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<WebviewWindow<R>> {
    let nav_app = app.clone();
    let load_app = app.clone();
    let window = WebviewWindowBuilder::new(app, "main", WebviewUrl::App("index.html".into()))
        .title("Herbie")
        .inner_size(1280.0, 840.0)
        .min_inner_size(900.0, 600.0)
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
            // Auto-continue to the configured server from the connect page,
            // unless the user explicitly asked to change it.
            let url = payload.url();
            let is_connect_page = herbie_desktop_core::nav::is_local_app_url(url);
            let wants_change = url.query_pairs().any(|(k, _)| k == "change");
            if !is_connect_page || wants_change || std::env::var_os(SMOKE_ENV).is_some() {
                return;
            }
            if let Some(server) = load_app
                .try_state::<AppState>()
                .and_then(|s| s.config().server())
            {
                let _ = navigate(&window, server.url().clone());
            }
        })
        .build()?;
    Ok(window)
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

    let result = tauri::Builder::default()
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
        .plugin(tauri_plugin_updater::Builder::new().build())
        .invoke_handler(tauri::generate_handler![
            commands::app_info,
            commands::report_ready,
            commands::get_server_url,
            commands::set_server_url,
            commands::clear_server_url,
            commands::secret_set,
            commands::secret_delete,
            commands::secret_exists,
        ])
        .on_menu_event(menu::on_event)
        .setup(setup)
        .run(tauri::generate_context!());

    if let Err(e) = result {
        eprintln!("herbie desktop failed to start: {e}");
        std::process::exit(1);
    }
}
