//! Server reachability probing and the "open the server or show the offline
//! screen" flow.
//!
//! The probe is deliberately modest: it only answers "does this origin answer
//! HTTP at all" (`GET /healthz`, any status counts). It never inspects
//! responses, follows redirects blindly or touches the session — the SPA does
//! that once loaded. Runs on a worker thread; never blocks the UI thread.

use crate::{navigate, state::AppState};
use herbie_desktop_core::{server_url::ServerUrl, AppError};
use std::time::Duration;
use tauri::{AppHandle, Manager, Runtime, WebviewWindow};
use url::Url;

/// Single probe timeout; a slow-but-alive server counts as reachable only
/// within this budget.
pub const PROBE_TIMEOUT: Duration = Duration::from_secs(4);

/// Health path: served by the Go API and by the nginx front (`healthz` in
/// `frontend/nginx.conf.template`). Any HTTP response means reachable.
const HEALTH_PATH: &str = "/healthz";

/// Blocking probe; call from a worker thread only.
pub fn probe(server: &ServerUrl) -> bool {
    // The updater plugin installs the process-global crypto provider on
    // demand; do the same so https probes work standalone. Ring is the
    // provider the updater compiles in; `default_provider` is deprecated
    // (no post-quantum algorithms) and switching providers is a
    // release-engineering decision, so stay in parity for now.
    if rustls::crypto::CryptoProvider::get_default().is_none() {
        #[allow(deprecated)]
        let _ = rustls::crypto::ring::default_provider().install_default();
    }
    let client = match reqwest::blocking::Client::builder()
        .timeout(PROBE_TIMEOUT)
        .build()
    {
        Ok(c) => c,
        Err(e) => {
            log::warn!("probe client unavailable: {e}");
            return false;
        }
    };
    let url = server
        .join_path(HEALTH_PATH)
        .unwrap_or_else(|_| server.url().clone());
    match client.get(url).send() {
        Ok(_) => true,
        // The error text may contain the full URL; log the host only.
        Err(_) => {
            log::debug!(
                "server unreachable: {}",
                server.url().host_str().unwrap_or_default()
            );
            false
        }
    }
}

/// Navigate to `target` on the server if it is reachable, otherwise to the
/// bundled offline screen. `target` must already be validated by nav policy.
pub fn goto_server_or_offline<R: Runtime>(
    app: &AppHandle<R>,
    window: &WebviewWindow<R>,
    target: Url,
) {
    let Some(state) = app.try_state::<AppState>() else {
        return;
    };
    state.set_pending_url(target.clone());
    let probe_server = state.config().server();
    let handle = app.clone();
    let w = window.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let reachable = probe_server.is_some_and(|s| probe(&s));
        if reachable {
            let _ = navigate(&w, target);
        } else if let Some(page) = handle
            .try_state::<AppState>()
            .and_then(|s| s.offline_page())
        {
            let _ = navigate(&w, page);
        }
    });
}

/// Re-probe and go to the last server URL the shell tried to open (or the
/// server base). Used by the offline screen's Retry button. The probe runs on
/// a blocking thread, so the IPC handler never stalls.
pub async fn retry_connection<R: Runtime>(
    app: &AppHandle<R>,
    window: WebviewWindow<R>,
) -> Result<(), AppError> {
    let Some(state) = app.try_state::<AppState>() else {
        return Err(AppError::internal());
    };
    let server = state
        .config()
        .server()
        .ok_or_else(|| AppError::not_configured("no server configured"))?;
    let target = state.pending_url().unwrap_or_else(|| server.url().clone());
    let reachable = tauri::async_runtime::spawn_blocking(move || probe(&server))
        .await
        .map_err(|_| {
            log::error!("probe task failed");
            AppError::internal()
        })?;
    if reachable {
        let _ = navigate(&window, target);
        Ok(())
    } else {
        Err(AppError::not_configured("server is unreachable"))
    }
}
