//! Non-secret persisted settings (`config.json` in the OS app-config dir).
//!
//! The server URL is stored here, not in the keychain: it is not a secret,
//! must be readable before any keychain unlock prompt, and a missing Secret
//! Service on headless Linux must not brick the app. Credentials *do* go to
//! the keychain (see `secrets`).

use crate::{
    server_url::ServerUrl,
    shortcut,
    window_state::{self, WindowState},
    AppError,
};
use serde::{Deserialize, Serialize};
use std::{fs, io::Write, path::Path};

const MAX_TRUSTED_HOSTS: usize = 32;

/// Non-secret persisted settings (`config.json` in the OS app-config dir).
/// Nothing here may ever hold credentials: see `secrets`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct Config {
    pub server_url: Option<String>,
    /// Extra https hosts (e.g. an SSO provider) allowed to load in the app
    /// window. Hostnames only, lowercase.
    pub trusted_hosts: Vec<String>,
    /// Hide to the tray icon instead of exiting when the window is closed.
    pub close_to_tray: bool,
    /// Last window geometry (physical px), revalidated before use.
    pub window: Option<WindowState>,
    /// Global accelerator that shows/focuses the window, e.g.
    /// `CommandOrControl+Shift+Space`. `None` uses [`shortcut::DEFAULT_SHORTCUT`].
    pub global_shortcut: Option<String>,
}

impl Config {
    /// Validated server URL, if one is configured and still valid.
    pub fn server(&self) -> Option<ServerUrl> {
        self.server_url
            .as_deref()
            .and_then(|s| ServerUrl::parse(s).ok())
    }

    /// The configured shortcut or the built-in default.
    pub fn shortcut_or_default(&self) -> String {
        self.global_shortcut
            .clone()
            .unwrap_or_else(|| shortcut::DEFAULT_SHORTCUT.to_owned())
    }

    /// Drop anything invalid so a hand-edited file can never inject policy.
    fn sanitize(mut self) -> Self {
        self.server_url = self.server().map(|s| s.as_string());
        self.trusted_hosts.retain(|h| valid_host(h));
        self.trusted_hosts.truncate(MAX_TRUSTED_HOSTS);
        self.window = self.window.filter(window_state::is_sane);
        if let Some(s) = &self.global_shortcut {
            if shortcut::validate_shortcut(s).is_err() {
                self.global_shortcut = None;
            }
        }
        self
    }
}

fn valid_host(h: &str) -> bool {
    !h.is_empty()
        && h.len() <= 253
        && h.contains('.')
        && h.chars()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || matches!(c, '.' | '-'))
}

/// Load config; a missing or corrupt file yields defaults (corruption is
/// reported via the returned warning so the caller can log it).
pub fn load(path: &Path) -> (Config, Option<String>) {
    match fs::read_to_string(path) {
        Ok(raw) => match serde_json::from_str::<Config>(&raw) {
            Ok(c) => (c.sanitize(), None),
            Err(e) => (Config::default(), Some(format!("config.json ignored: {e}"))),
        },
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => (Config::default(), None),
        Err(e) => (
            Config::default(),
            Some(format!("config.json unreadable: {e}")),
        ),
    }
}

/// Atomic save (write temp file, fsync, rename) so a crash cannot leave a
/// half-written config.
pub fn save(path: &Path, config: &Config) -> Result<(), AppError> {
    let cfg = config.clone().sanitize();
    write_atomic(path, &cfg).map_err(|_| AppError::internal())
}

fn write_atomic(path: &Path, config: &Config) -> std::io::Result<()> {
    let dir = path.parent().unwrap_or_else(|| Path::new("."));
    fs::create_dir_all(dir)?;
    let tmp = path.with_extension("json.tmp");
    let json = serde_json::to_vec_pretty(config).map_err(std::io::Error::other)?;
    {
        let mut f = fs::File::create(&tmp)?;
        f.write_all(&json)?;
        f.sync_all()?;
    }
    fs::rename(&tmp, path)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn missing_file_is_default() {
        let dir = tempfile::tempdir().unwrap();
        let (c, warn) = load(&dir.path().join("config.json"));
        assert_eq!(c, Config::default());
        assert!(warn.is_none());
    }

    #[test]
    fn roundtrip() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("nested/config.json");
        let c = Config {
            server_url: Some("https://herbie.example.com/".into()),
            trusted_hosts: vec!["sso.example.org".into()],
            ..Config::default()
        };
        save(&p, &c).unwrap();
        let (loaded, warn) = load(&p);
        assert!(warn.is_none());
        assert_eq!(
            loaded.server_url.as_deref(),
            Some("https://herbie.example.com")
        );
        assert_eq!(loaded.trusted_hosts, vec!["sso.example.org".to_owned()]);
    }

    #[test]
    fn corrupt_or_unknown_fields_fall_back_with_warning() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("config.json");
        fs::write(&p, "{ nope").unwrap();
        let (c, warn) = load(&p);
        assert_eq!(c, Config::default());
        assert!(warn.is_some());
        fs::write(&p, r#"{"serverUrl": 1, "extra": true}"#).unwrap();
        assert!(load(&p).1.is_some());
    }

    #[test]
    fn sanitizes_hand_edited_values() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("config.json");
        fs::write(
            &p,
            r#"{"server_url":"javascript:alert(1)","trusted_hosts":["ok.example.com","BAD HOST","../x",""]}"#,
        )
        .unwrap();
        let (c, _) = load(&p);
        assert_eq!(c.server_url, None);
        assert_eq!(c.trusted_hosts, vec!["ok.example.com".to_owned()]);
    }

    #[test]
    fn new_settings_roundtrip_and_default() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("config.json");
        let c = Config {
            server_url: Some("https://herbie.example.com".into()),
            close_to_tray: true,
            window: Some(WindowState {
                x: -600,
                y: 100,
                width: 1280,
                height: 840,
                maximized: false,
            }),
            global_shortcut: Some("Ctrl+Alt+H".into()),
            ..Config::default()
        };
        save(&p, &c).unwrap();
        let (loaded, warn) = load(&p);
        assert!(warn.is_none());
        assert!(loaded.close_to_tray);
        assert_eq!(loaded.window, c.window);
        assert_eq!(
            loaded.shortcut_or_default(),
            "Ctrl+Alt+H",
            "an explicit shortcut is kept"
        );

        // Missing fields fall back to defaults.
        let (d, _) = load(&dir.path().join("other.json"));
        assert!(!d.close_to_tray);
        assert_eq!(d.window, None);
        assert_eq!(d.shortcut_or_default(), shortcut::DEFAULT_SHORTCUT);
    }

    #[test]
    fn unsane_window_state_and_shortcuts_are_dropped() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("config.json");
        fs::write(
            &p,
            r#"{"window":{"x":0,"y":0,"width":10,"height":10,"maximized":false},"global_shortcut":"Ctrl+../../etc/passwd"}"#,
        )
        .unwrap();
        let (c, warn) = load(&p);
        assert!(warn.is_none(), "fields are valid JSON, just nonsense");
        assert_eq!(c.window, None);
        assert_eq!(c.global_shortcut, None);
        assert_eq!(c.shortcut_or_default(), shortcut::DEFAULT_SHORTCUT);
    }
}
