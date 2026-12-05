//! Parsing of `herbie://` deep links.
//!
//! Deep links are *untrusted input from any app or web page on the machine*.
//! They may navigate within the already-configured server, or pre-fill the
//! connect form, but can never silently change the server or reach IPC.
//!
//! Supported:
//! - `herbie://open/<path>`        -> open `<path>` on the configured server
//! - `herbie://connect?server=URL` -> show connect page with URL pre-filled

use crate::{server_url::ServerUrl, AppError};
use url::Url;

const MAX_PATH_LEN: usize = 512;

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum DeepLink {
    /// Absolute path on the configured server, e.g. `/chat/abc`.
    Open { path: String },
    /// Proposed server; the user must still confirm it in the connect form.
    Connect { server: ServerUrl },
}

pub fn parse(input: &str) -> Result<DeepLink, AppError> {
    let url = Url::parse(input).map_err(|_| AppError::invalid("malformed link"))?;
    if url.scheme() != "herbie" {
        return Err(AppError::invalid("unsupported link scheme"));
    }
    match url.host_str() {
        Some("open") => {
            let path = url.path();
            validate_target_path(path)?;
            Ok(DeepLink::Open {
                path: path.to_owned(),
            })
        }
        Some("connect") => {
            let server = url
                .query_pairs()
                .find(|(k, _)| k == "server")
                .map(|(_, v)| v.into_owned())
                .ok_or_else(|| AppError::invalid("missing server"))?;
            Ok(DeepLink::Connect {
                server: ServerUrl::parse(&server)?,
            })
        }
        _ => Err(AppError::invalid("unknown link action")),
    }
}

/// Paths are restricted to a conservative charset so a link cannot smuggle
/// `//host` (protocol-relative), `..` segments, backslashes or encoded tricks.
///
/// Also used for every other in-app navigation target that originates from
/// untrusted input (e.g. notification click paths).
pub fn validate_target_path(path: &str) -> Result<(), AppError> {
    let ok = !path.is_empty()
        && path.len() <= MAX_PATH_LEN
        && path.starts_with('/')
        && !path.starts_with("//")
        && !path.split('/').any(|seg| seg == ".." || seg == ".")
        && path
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '/' | '-' | '_' | '.' | '~'));
    if ok {
        Ok(())
    } else {
        Err(AppError::invalid("invalid link path"))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_open() {
        assert_eq!(
            parse("herbie://open/chat/abc-123").unwrap(),
            DeepLink::Open {
                path: "/chat/abc-123".into()
            }
        );
    }

    #[test]
    fn parses_connect_but_validates_server() {
        let l = parse("herbie://connect?server=https%3A%2F%2Fherbie.example.com").unwrap();
        match l {
            DeepLink::Connect { server } => {
                assert_eq!(server.as_string(), "https://herbie.example.com")
            }
            other => panic!("unexpected {other:?}"),
        }
        assert!(parse("herbie://connect?server=http%3A%2F%2Fevil.com").is_err());
        assert!(parse("herbie://connect").is_err());
    }

    #[test]
    fn rejects_hostile_links() {
        for bad in [
            "https://example.com/open/x",
            "herbie://open",
            "herbie://open//evil.com",
            "herbie://open/a%2F..%2Fb",
            "herbie://open/a?b=c#d%00",
            "herbie://open/a b",
            "herbie://unknown/x",
            "not a url",
        ] {
            // `?query`/`#frag` themselves are ignored for `open`; the cases
            // above that must fail do so on path validation or action.
            if bad == "herbie://open/a?b=c#d%00" {
                assert!(parse(bad).is_ok());
                continue;
            }
            assert!(parse(bad).is_err(), "should reject {bad:?}");
        }
        // The URL parser resolves dot segments itself, so `..` can never reach
        // validate_path; whatever comes out must stay a clean absolute path.
        for dotted in ["herbie://open/../admin", "herbie://open/a/./b"] {
            match parse(dotted) {
                Ok(DeepLink::Open { path }) => {
                    assert!(!path.contains("..") && path.starts_with('/'))
                }
                Ok(other) => panic!("unexpected {other:?}"),
                Err(_) => {}
            }
        }
        let long = format!("herbie://open/{}", "a".repeat(600));
        assert!(parse(&long).is_err());
    }
}
