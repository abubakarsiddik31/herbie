//! GUI-free policy and validation logic for the Herbie desktop shell.
//!
//! Everything that decides *whether* something is allowed (server URLs,
//! navigation, deep links, secret keys, persisted config) lives here so it can
//! be unit-tested on any machine without WebKit/WebView2. The `src-tauri`
//! crate is deliberately thin glue around these functions.

pub mod config;
pub mod deeplink;
pub mod error;
pub mod nav;
pub mod notify;
pub mod secrets;
pub mod server_url;
pub mod shortcut;
pub mod window_state;

pub use error::{AppError, ErrorCode};
