//! IPC allowlist: only the commands listed here exist as ACL permissions
//! (`allow-<kebab-name>`). A command missing from this list cannot be granted
//! to any window, even if it is registered in `invoke_handler`. Keep this list,
//! `lib.rs` `generate_handler!` and `capabilities/main-local.json` in sync;
//! `crates/herbie-desktop-core/tests/security_policy.rs` enforces it.

const COMMANDS: &[&str] = &[
    "app_info",
    "report_ready",
    "get_server_url",
    "set_server_url",
    "clear_server_url",
    "retry_connection",
    "notify",
    "secret_set",
    "secret_delete",
    "secret_exists",
];

fn main() {
    let attrs = tauri_build::Attributes::new()
        .app_manifest(tauri_build::AppManifest::new().commands(COMMANDS));
    if let Err(e) = tauri_build::try_build(attrs) {
        eprintln!("tauri-build failed: {e:#}");
        std::process::exit(1);
    }
}
