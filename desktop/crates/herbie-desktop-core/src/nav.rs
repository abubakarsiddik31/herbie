//! Navigation policy for the main webview.
//!
//! The main window shows either the bundled connect page (local origin) or the
//! user's Herbie server. Anything else is either handed to the system browser
//! or blocked. Remote pages get no IPC regardless (see capabilities/), so this
//! policy is about not turning the app into a general-purpose browser.

use url::Url;

/// OAuth identity providers Herbie's server redirects to (see
/// backend/internal/auth/oauth). Users can add more in `config.json`.
pub const BUILTIN_TRUSTED_HOSTS: &[&str] = &["accounts.google.com", "github.com"];

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum NavDecision {
    /// Load it in the app webview.
    Allow,
    /// Open in the user's default browser, keep the webview where it is.
    OpenExternal,
    /// Drop it silently.
    Block,
}

#[derive(Debug, Clone, Default)]
pub struct NavPolicy {
    server: Option<Url>,
    trusted_hosts: Vec<String>,
}

impl NavPolicy {
    pub fn new(server: Option<Url>, extra_trusted_hosts: &[String]) -> Self {
        let mut trusted_hosts: Vec<String> = BUILTIN_TRUSTED_HOSTS
            .iter()
            .map(|h| (*h).to_owned())
            .collect();
        trusted_hosts.extend(extra_trusted_hosts.iter().map(|h| h.to_ascii_lowercase()));
        Self {
            server,
            trusted_hosts,
        }
    }

    pub fn decide(&self, url: &Url) -> NavDecision {
        if url.as_str() == "about:blank" || is_local_app_url(url) {
            return NavDecision::Allow;
        }
        // `blob:`/`data:` URLs can inherit a tuple origin; only http(s) may match.
        if let Some(server) = &self.server {
            if matches!(url.scheme(), "http" | "https") && url.origin() == server.origin() {
                return NavDecision::Allow;
            }
        }
        match url.scheme() {
            "https" => {
                let host = url.host_str().unwrap_or_default().to_ascii_lowercase();
                if self.trusted_hosts.contains(&host) {
                    NavDecision::Allow
                } else {
                    NavDecision::OpenExternal
                }
            }
            "mailto" => NavDecision::OpenExternal,
            // http (non-server), file, data, javascript, blob, custom schemes...
            _ => NavDecision::Block,
        }
    }
}

/// Is this the bundled UI origin? `tauri://localhost` on macOS/Linux,
/// `http(s)://tauri.localhost` on Windows/Android.
pub fn is_local_app_url(url: &Url) -> bool {
    matches!(
        (url.scheme(), url.host_str()),
        ("tauri", Some("localhost")) | ("http" | "https", Some("tauri.localhost"))
    )
}

/// Only http(s) and mailto may be handed to the OS opener.
pub fn is_openable_externally(url: &Url) -> bool {
    matches!(url.scheme(), "https" | "mailto")
}

#[cfg(test)]
mod tests {
    use super::*;

    fn u(s: &str) -> Url {
        Url::parse(s).unwrap()
    }

    fn policy() -> NavPolicy {
        NavPolicy::new(
            Some(u("https://herbie.example.com")),
            &["Idp.Example.org".into()],
        )
    }

    #[test]
    fn allows_server_origin_and_local() {
        let p = policy();
        assert_eq!(
            p.decide(&u("https://herbie.example.com/chat/1")),
            NavDecision::Allow
        );
        assert_eq!(
            p.decide(&u("tauri://localhost/index.html")),
            NavDecision::Allow
        );
        assert_eq!(p.decide(&u("http://tauri.localhost/")), NavDecision::Allow);
        assert_eq!(p.decide(&u("about:blank")), NavDecision::Allow);
    }

    #[test]
    fn server_origin_is_exact() {
        let p = policy();
        assert_eq!(
            p.decide(&u("https://herbie.example.com.evil.test/")),
            NavDecision::OpenExternal
        );
        assert_eq!(
            p.decide(&u("http://herbie.example.com/")),
            NavDecision::Block
        );
        assert_eq!(
            p.decide(&u("https://herbie.example.com:8443/")),
            NavDecision::OpenExternal
        );
    }

    #[test]
    fn oauth_providers_stay_in_app() {
        let p = policy();
        assert_eq!(
            p.decide(&u("https://accounts.google.com/o/oauth2/v2/auth?x=1")),
            NavDecision::Allow
        );
        assert_eq!(
            p.decide(&u("https://github.com/login/oauth/authorize")),
            NavDecision::Allow
        );
        assert_eq!(
            p.decide(&u("https://idp.example.org/login")),
            NavDecision::Allow
        );
    }

    #[test]
    fn other_https_goes_to_browser_and_odd_schemes_blocked() {
        let p = policy();
        assert_eq!(
            p.decide(&u("https://example.org/")),
            NavDecision::OpenExternal
        );
        assert_eq!(p.decide(&u("mailto:a@b.c")), NavDecision::OpenExternal);
        for s in [
            "file:///etc/passwd",
            "javascript:alert(1)",
            "data:text/html,hi",
            "blob:https://herbie.example.com/x",
            "ftp://example.com/",
            "tauri://evil/",
            "http://example.com/",
        ] {
            assert_eq!(p.decide(&u(s)), NavDecision::Block, "{s}");
        }
    }

    #[test]
    fn without_server_only_local_is_allowed() {
        let p = NavPolicy::default();
        assert_eq!(
            p.decide(&u("https://herbie.example.com/")),
            NavDecision::OpenExternal
        );
        assert_eq!(p.decide(&u("tauri://localhost/")), NavDecision::Allow);
    }

    #[test]
    fn external_open_allowlist() {
        assert!(is_openable_externally(&u("https://example.com")));
        assert!(is_openable_externally(&u("mailto:x@y.z")));
        assert!(!is_openable_externally(&u("file:///etc/passwd")));
        assert!(!is_openable_externally(&u("http://example.com")));
    }
}
