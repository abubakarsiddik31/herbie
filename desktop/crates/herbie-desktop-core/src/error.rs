//! The one error type that crosses the IPC boundary.
//!
//! The webview only ever sees `{ code, message }`. `message` must be safe to
//! show to a user: no paths, no secrets, no upstream error strings. Put the
//! detailed cause in the log (see GUIDE.md, "Error handling").

use serde::Serialize;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum ErrorCode {
    /// The caller sent something that failed validation.
    InvalidInput,
    /// The caller is not allowed to use this command (wrong origin/window).
    Forbidden,
    /// A precondition is missing (e.g. no server configured yet).
    NotConfigured,
    /// Anything else. Details are in the log, never in the message.
    Internal,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, thiserror::Error)]
#[error("{code:?}: {message}")]
pub struct AppError {
    pub code: ErrorCode,
    pub message: String,
}

impl AppError {
    pub fn new(code: ErrorCode, message: impl Into<String>) -> Self {
        Self {
            code,
            message: message.into(),
        }
    }

    pub fn invalid(message: impl Into<String>) -> Self {
        Self::new(ErrorCode::InvalidInput, message)
    }

    pub fn forbidden() -> Self {
        Self::new(ErrorCode::Forbidden, "not allowed from this page")
    }

    pub fn not_configured(message: impl Into<String>) -> Self {
        Self::new(ErrorCode::NotConfigured, message)
    }

    /// Generic failure; log the real cause before calling this.
    pub fn internal() -> Self {
        Self::new(ErrorCode::Internal, "internal error")
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn serializes_as_code_and_message() {
        let v = serde_json::to_value(AppError::invalid("bad url")).unwrap();
        assert_eq!(
            v,
            serde_json::json!({"code": "invalid_input", "message": "bad url"})
        );
    }

    #[test]
    fn internal_error_leaks_nothing() {
        assert_eq!(AppError::internal().message, "internal error");
    }
}
