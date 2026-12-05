//! Shared app state, registered once with `app.manage(...)`.

use herbie_desktop_core::{
    config::{self, Config},
    nav::NavPolicy,
    notify::RateLimiter,
    secrets::SecretStore,
    AppError,
};
use std::{
    path::PathBuf,
    sync::{Mutex, MutexGuard, OnceLock},
};
use url::Url;

pub struct AppState {
    config_path: PathBuf,
    config: Mutex<Config>,
    /// URL of the bundled connect page (`tauri://localhost/...`); set once the
    /// main window exists. Used to navigate "back" to it.
    local_url: OnceLock<Url>,
    /// Last server URL the shell tried to open (base or deep-linked path);
    /// the offline screen's Retry returns here.
    pending_url: Mutex<Option<Url>>,
    /// Bounds how often the page may raise native notifications.
    notify_limiter: Mutex<RateLimiter>,
    pub secrets: Box<dyn SecretStore>,
}

impl AppState {
    pub fn new(config_path: PathBuf, config: Config, secrets: Box<dyn SecretStore>) -> Self {
        Self {
            config_path,
            config: Mutex::new(config),
            local_url: OnceLock::new(),
            pending_url: Mutex::new(None),
            notify_limiter: Mutex::new(RateLimiter::default()),
            secrets,
        }
    }

    fn lock(&self) -> MutexGuard<'_, Config> {
        // A poisoned lock only means another thread panicked mid-read; the
        // data is plain config, so keep going rather than crash the app.
        self.config.lock().unwrap_or_else(|e| e.into_inner())
    }

    pub fn config(&self) -> Config {
        self.lock().clone()
    }

    /// Mutate config and persist it atomically; in-memory state only changes
    /// if the write succeeds.
    pub fn update_config(&self, f: impl FnOnce(&mut Config)) -> Result<(), AppError> {
        let mut guard = self.lock();
        let mut next = guard.clone();
        f(&mut next);
        config::save(&self.config_path, &next)?;
        *guard = next;
        Ok(())
    }

    pub fn nav_policy(&self) -> NavPolicy {
        let cfg = self.config();
        NavPolicy::new(cfg.server().map(|s| s.url().clone()), &cfg.trusted_hosts)
    }

    pub fn set_local_url(&self, url: Url) {
        let _ = self.local_url.set(url);
    }

    /// Connect page URL with `change=1` (so it does not auto-redirect) and an
    /// optional pre-filled server.
    pub fn connect_page(&self, prefill: Option<&str>) -> Option<Url> {
        let mut url = self.local_url.get()?.clone();
        url.set_query(None);
        {
            let mut q = url.query_pairs_mut();
            q.append_pair("change", "1");
            if let Some(p) = prefill {
                q.append_pair("prefill", p);
            }
        }
        Some(url)
    }

    /// Bundled offline screen (`offline.html`) showing the server host.
    pub fn offline_page(&self) -> Option<Url> {
        let mut url = self.local_url.get()?.clone();
        url.set_path("offline.html");
        url.set_query(None);
        let host = self
            .config()
            .server()
            .and_then(|s| s.url().host_str().map(str::to_owned));
        if let Some(host) = host {
            url.query_pairs_mut().append_pair("server", &host);
        }
        Some(url)
    }

    pub fn set_pending_url(&self, url: Url) {
        *self.pending_url.lock().unwrap_or_else(|e| e.into_inner()) = Some(url);
    }

    pub fn pending_url(&self) -> Option<Url> {
        self.pending_url
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone()
    }

    /// Reserve a native-notification slot under the rate limit.
    pub fn notify_permit(&self) -> bool {
        self.notify_limiter
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .try_acquire(std::time::Instant::now())
    }
}
