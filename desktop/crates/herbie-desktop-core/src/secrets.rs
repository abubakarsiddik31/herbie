//! Secret storage abstraction.
//!
//! Secrets (API tokens, anything credential-like) go to the OS keychain, never
//! to `config.json`, localStorage or logs. The real keychain-backed store lives
//! in `src-tauri/src/keychain.rs`; tests use [`MemoryStore`].
//!
//! Keys are a closed enum: IPC callers cannot invent arbitrary entry names.

use std::collections::HashMap;
use std::sync::Mutex;

pub const SERVICE: &str = "app.herbie.desktop";

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, serde::Deserialize, serde::Serialize)]
#[serde(rename_all = "snake_case")]
pub enum SecretKey {
    /// Optional personal access token for the configured Herbie server.
    ApiToken,
}

impl SecretKey {
    /// The keychain "account" name. Stable: changing it orphans stored secrets.
    pub fn account(self) -> &'static str {
        match self {
            SecretKey::ApiToken => "api-token",
        }
    }
}

/// Max secret size we accept (keychains differ; Windows caps ~2.5 KiB).
pub const MAX_SECRET_LEN: usize = 2048;

#[derive(Debug, thiserror::Error, PartialEq, Eq)]
pub enum SecretError {
    #[error("secret is empty or too long")]
    InvalidValue,
    #[error("keychain unavailable: {0}")]
    Backend(String),
}

pub trait SecretStore: Send + Sync {
    fn set(&self, key: SecretKey, value: &str) -> Result<(), SecretError>;
    fn get(&self, key: SecretKey) -> Result<Option<String>, SecretError>;
    /// Deleting a missing entry is not an error.
    fn delete(&self, key: SecretKey) -> Result<(), SecretError>;
}

/// Shared validation every `SecretStore::set` implementation must call.
pub fn validate_value(value: &str) -> Result<(), SecretError> {
    if value.is_empty() || value.len() > MAX_SECRET_LEN || value.contains('\0') {
        return Err(SecretError::InvalidValue);
    }
    Ok(())
}

/// In-memory store for tests.
#[derive(Default)]
pub struct MemoryStore(Mutex<HashMap<SecretKey, String>>);

impl SecretStore for MemoryStore {
    fn set(&self, key: SecretKey, value: &str) -> Result<(), SecretError> {
        validate_value(value)?;
        self.lock().insert(key, value.to_owned());
        Ok(())
    }
    fn get(&self, key: SecretKey) -> Result<Option<String>, SecretError> {
        Ok(self.lock().get(&key).cloned())
    }
    fn delete(&self, key: SecretKey) -> Result<(), SecretError> {
        self.lock().remove(&key);
        Ok(())
    }
}

impl MemoryStore {
    fn lock(&self) -> std::sync::MutexGuard<'_, HashMap<SecretKey, String>> {
        self.0.lock().unwrap_or_else(|e| e.into_inner())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn roundtrip_and_delete() {
        let s = MemoryStore::default();
        assert_eq!(s.get(SecretKey::ApiToken).unwrap(), None);
        s.set(SecretKey::ApiToken, "tok").unwrap();
        assert_eq!(s.get(SecretKey::ApiToken).unwrap().as_deref(), Some("tok"));
        s.delete(SecretKey::ApiToken).unwrap();
        s.delete(SecretKey::ApiToken).unwrap();
        assert_eq!(s.get(SecretKey::ApiToken).unwrap(), None);
    }

    #[test]
    fn rejects_bad_values() {
        let s = MemoryStore::default();
        assert_eq!(
            s.set(SecretKey::ApiToken, ""),
            Err(SecretError::InvalidValue)
        );
        assert_eq!(
            s.set(SecretKey::ApiToken, "a\0b"),
            Err(SecretError::InvalidValue)
        );
        let big = "x".repeat(MAX_SECRET_LEN + 1);
        assert_eq!(
            s.set(SecretKey::ApiToken, &big),
            Err(SecretError::InvalidValue)
        );
    }

    #[test]
    fn key_deserializes_only_known_names() {
        assert!(serde_json::from_str::<SecretKey>("\"api_token\"").is_ok());
        assert!(serde_json::from_str::<SecretKey>("\"../../etc\"").is_err());
    }

    #[test]
    fn account_names_are_stable() {
        assert_eq!(SecretKey::ApiToken.account(), "api-token");
    }
}
