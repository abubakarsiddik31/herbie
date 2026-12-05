//! OS keychain-backed [`SecretStore`] (macOS Keychain, Windows Credential
//! Manager, Linux Secret Service). Never log values; never return them to the
//! webview (see GUIDE.md "Secrets").

use herbie_desktop_core::secrets::{validate_value, SecretError, SecretKey, SecretStore, SERVICE};

pub struct KeychainStore;

fn entry(key: SecretKey) -> Result<keyring::Entry, SecretError> {
    keyring::Entry::new(SERVICE, key.account()).map_err(backend)
}

fn backend(e: keyring::Error) -> SecretError {
    SecretError::Backend(e.to_string())
}

impl SecretStore for KeychainStore {
    fn set(&self, key: SecretKey, value: &str) -> Result<(), SecretError> {
        validate_value(value)?;
        entry(key)?.set_password(value).map_err(backend)
    }

    fn get(&self, key: SecretKey) -> Result<Option<String>, SecretError> {
        match entry(key)?.get_password() {
            Ok(v) => Ok(Some(v)),
            Err(keyring::Error::NoEntry) => Ok(None),
            Err(e) => Err(backend(e)),
        }
    }

    fn delete(&self, key: SecretKey) -> Result<(), SecretError> {
        match entry(key)?.delete_credential() {
            Ok(()) | Err(keyring::Error::NoEntry) => Ok(()),
            Err(e) => Err(backend(e)),
        }
    }
}
