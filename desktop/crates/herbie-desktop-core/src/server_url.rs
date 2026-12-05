//! Validation of the user-configured Herbie server URL.

use crate::AppError;
use url::{Host, Url};

const MAX_LEN: usize = 2048;

/// A validated, normalized server base URL (no trailing slash, no query,
/// fragment or credentials).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ServerUrl(Url);

impl ServerUrl {
    /// Parse user input. Rules:
    /// - `https` always allowed; `http` only for loopback (local dev server);
    /// - no userinfo (`https://user:pw@host` would leak into logs/history);
    /// - no query or fragment; a path prefix is allowed (reverse proxy mounts).
    pub fn parse(input: &str) -> Result<Self, AppError> {
        let input = input.trim();
        if input.is_empty() || input.len() > MAX_LEN {
            return Err(AppError::invalid("enter a server URL"));
        }
        let mut url = Url::parse(input).map_err(|_| AppError::invalid("not a valid URL"))?;
        match url.scheme() {
            "https" => {}
            "http" if is_loopback(&url) => {}
            "http" => {
                return Err(AppError::invalid(
                    "use https:// (http is only for localhost)",
                ))
            }
            _ => return Err(AppError::invalid("only https:// URLs are supported")),
        }
        if url.host().is_none() {
            return Err(AppError::invalid("URL has no host"));
        }
        if !url.username().is_empty() || url.password().is_some() {
            return Err(AppError::invalid("URL must not contain credentials"));
        }
        if url.query().is_some() || url.fragment().is_some() {
            return Err(AppError::invalid("URL must not contain ? or #"));
        }
        let trimmed = url.path().trim_end_matches('/').to_owned();
        url.set_path(&trimmed);
        Ok(Self(url))
    }

    pub fn url(&self) -> &Url {
        &self.0
    }

    /// Canonical string form without trailing slash (what is persisted).
    pub fn as_string(&self) -> String {
        self.0.as_str().trim_end_matches('/').to_owned()
    }

    /// Join an already-validated absolute path (`/chat/1`) onto the base.
    pub fn join_path(&self, path: &str) -> Result<Url, AppError> {
        if !path.starts_with('/') {
            return Err(AppError::invalid("path must start with /"));
        }
        let joined = format!("{}{}", self.as_string(), path);
        Url::parse(&joined).map_err(|_| AppError::invalid("not a valid path"))
    }
}

fn is_loopback(url: &Url) -> bool {
    match url.host() {
        Some(Host::Domain(d)) => d.eq_ignore_ascii_case("localhost"),
        Some(Host::Ipv4(ip)) => ip.is_loopback(),
        Some(Host::Ipv6(ip)) => ip.is_loopback(),
        None => false,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn accepts_https_and_normalizes() {
        let s = ServerUrl::parse("  https://herbie.example.com/  ").unwrap();
        assert_eq!(s.as_string(), "https://herbie.example.com");
        let s = ServerUrl::parse("https://example.com/herbie/").unwrap();
        assert_eq!(s.as_string(), "https://example.com/herbie");
    }

    #[test]
    fn http_only_for_loopback() {
        assert!(ServerUrl::parse("http://localhost:5175").is_ok());
        assert!(ServerUrl::parse("http://127.0.0.1:8092").is_ok());
        assert!(ServerUrl::parse("http://[::1]:8092").is_ok());
        assert!(ServerUrl::parse("http://herbie.example.com").is_err());
        assert!(ServerUrl::parse("http://192.168.1.5").is_err());
    }

    #[test]
    fn rejects_dangerous_or_malformed() {
        for bad in [
            "",
            "   ",
            "herbie.example.com",
            "javascript:alert(1)",
            "file:///etc/passwd",
            "ftp://example.com",
            "tauri://localhost",
            "https://user:pw@example.com",
            "https://example.com/?x=1",
            "https://example.com/#frag",
            "https://",
        ] {
            assert!(ServerUrl::parse(bad).is_err(), "should reject {bad:?}");
        }
        let long = format!("https://example.com/{}", "a".repeat(3000));
        assert!(ServerUrl::parse(&long).is_err());
    }

    #[test]
    fn join_path_keeps_prefix() {
        let s = ServerUrl::parse("https://example.com/herbie").unwrap();
        assert_eq!(
            s.join_path("/chat/1").unwrap().as_str(),
            "https://example.com/herbie/chat/1"
        );
        assert!(s.join_path("chat").is_err());
    }
}
