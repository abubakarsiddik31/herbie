//! Static security lint for the Tauri config, capabilities and IPC allowlist.
//!
//! These run in `cargo test` on every OS with no GUI libraries. When a test
//! here fails, fix the config — do not weaken the test without an ADR update.

#![allow(clippy::panic, clippy::unwrap_used, clippy::expect_used)]

use serde_json::Value;
use std::{collections::BTreeSet, fs, path::PathBuf};

fn tauri_dir() -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../../src-tauri")
}

fn read_json(path: PathBuf) -> Value {
    let raw = fs::read_to_string(&path).unwrap_or_else(|e| panic!("{}: {e}", path.display()));
    serde_json::from_str(&raw).unwrap_or_else(|e| panic!("{}: {e}", path.display()))
}

fn read(path: &str) -> String {
    fs::read_to_string(tauri_dir().join(path)).unwrap_or_else(|e| panic!("{path}: {e}"))
}

fn conf() -> Value {
    read_json(tauri_dir().join("tauri.conf.json"))
}

fn capabilities() -> Vec<Value> {
    let mut out = Vec::new();
    for entry in fs::read_dir(tauri_dir().join("capabilities")).unwrap() {
        let path = entry.unwrap().path();
        if path.extension().is_some_and(|e| e == "json") {
            out.push(read_json(path));
        }
    }
    assert!(!out.is_empty(), "no capability files found");
    out
}

#[test]
fn csp_is_strict() {
    let conf = conf();
    let csp = conf["app"]["security"]["csp"]
        .as_str()
        .expect("csp must be a string");
    assert!(csp.contains("default-src 'self'"));
    assert!(csp.contains("object-src 'none'"));
    assert!(csp.contains("frame-ancestors 'none'"));
    // `http://ipc.localhost` is Tauri's own IPC endpoint on Windows/Android.
    let csp_wo_ipc = csp.replace("http://ipc.localhost", "");
    for bad in [
        "'unsafe-eval'",
        "'unsafe-inline'",
        " * ",
        "http:",
        "https:",
        "ws:",
    ] {
        assert!(
            !csp_wo_ipc.contains(bad),
            "CSP must not contain {bad}: {csp}"
        );
    }
    assert_eq!(conf["app"]["security"]["freezePrototype"], true);
    assert_ne!(conf["app"]["security"]["assetProtocol"]["enable"], true);
}

#[test]
fn only_named_capabilities_are_loaded_and_none_is_remote() {
    let conf = conf();
    let listed: BTreeSet<String> = conf["app"]["security"]["capabilities"]
        .as_array()
        .expect("security.capabilities must list capabilities explicitly")
        .iter()
        .map(|v| v.as_str().expect("capability ids are strings").to_owned())
        .collect();
    let defined: BTreeSet<String> = capabilities()
        .iter()
        .map(|c| c["identifier"].as_str().unwrap().to_owned())
        .collect();
    assert_eq!(
        listed, defined,
        "every capability file must be listed (and vice versa)"
    );

    for cap in capabilities() {
        assert!(
            cap.get("remote").is_none(),
            "no remote IPC: {}",
            cap["identifier"]
        );
        assert_ne!(cap["local"], false);
        let windows = cap["windows"].as_array().expect("windows must be explicit");
        assert!(windows
            .iter()
            .all(|w| w.as_str().is_some_and(|w| !w.contains('*'))));
        assert!(cap.get("webviews").is_none_or(|w| w.as_array().is_some()));
    }
    let raw = read("tauri.conf.json");
    assert!(!raw.contains("dangerousRemoteDomainIpcAccess"));
    assert!(!raw.contains("dangerousDisableAssetCspModification"));
}

#[test]
fn permissions_are_least_privilege() {
    let banned_prefixes = [
        "fs:", "shell:", "http:", "process:", "updater:", "opener:", "os:",
    ];
    let commands: BTreeSet<String> = idents_in(&read("build.rs"), "COMMANDS: &[&str] = &[", "];");
    for cap in capabilities() {
        for p in cap["permissions"].as_array().unwrap() {
            let id = p.as_str().or_else(|| p["identifier"].as_str()).unwrap();
            assert!(!id.contains('*'), "wildcard permission {id}");
            assert!(
                !id.ends_with(":default") || id.starts_with("core:event"),
                "broad default permission {id}"
            );
            assert!(
                !banned_prefixes.iter().any(|b| id.starts_with(b)),
                "webview must not get plugin permission {id}; use Rust-side APIs"
            );
            assert!(
                !id.starts_with("core:"),
                "no core:* for the baseline ({id}); justify in an ADR"
            );
            // Every grant is a plain app command permission (`allow-<cmd>`)
            // that exists in the build.rs allowlist — no plugin or scoped
            // permission objects slip in.
            let Some(name) = id.strip_prefix("allow-") else {
                panic!("capability grants only allow-<command> permissions, got {id}");
            };
            let snake = name.replace('-', "_");
            assert!(
                commands.contains(&snake),
                "permission {id} must map to a command in build.rs COMMANDS"
            );
        }
    }
}

/// The single deliberate exception to "remote pages get no IPC": the
/// notification bridge. It must stay one command, one window, one origin —
/// the user-configured server — added at runtime, never widened here.
#[test]
fn runtime_notification_scope_is_minimal() {
    let notify_src = read("src/notify.rs");
    assert_eq!(
        notify_src.matches("CapabilityBuilder::new(").count(),
        1,
        "only one runtime capability may ever be created"
    );
    for expected in [
        // The scope is named, window-pinned and grants exactly one command.
        "const RUNTIME_CAPABILITY_ID: &str = \"runtime-server-notify\";",
        "const RUNTIME_PERMISSION: &str = \"allow-notify\";",
        "CapabilityBuilder::new(RUNTIME_CAPABILITY_ID)",
        ".local(false)",
        ".window(\"main\")",
        ".permission(RUNTIME_PERMISSION)",
    ] {
        assert!(
            notify_src.contains(expected),
            "runtime capability must contain {expected}"
        );
    }
    assert!(
        notify_src.contains(".remote(pattern.clone())"),
        "the scope must be the validated server-origin pattern, not a literal"
    );
    // add_capability must not be called anywhere else.
    for entry in fs::read_dir(tauri_dir().join("src")).unwrap() {
        let path = entry.unwrap().path();
        if path.extension().is_none_or(|e| e != "rs") {
            continue;
        }
        let name = path.file_name().unwrap().to_string_lossy().to_string();
        if name == "notify.rs" {
            continue;
        }
        let src = fs::read_to_string(&path).unwrap();
        assert!(
            !src.contains("add_capability"),
            "{name} must not add capabilities"
        );
    }
    // The exception is explicit: the dynamic-acl feature is declared, and the
    // static capability file still carries no `remote` block.
    assert!(
        read("Cargo.toml").contains("\"dynamic-acl\""),
        "runtime capabilities require the tauri dynamic-acl feature"
    );
    for cap in capabilities() {
        assert!(
            cap.get("remote").is_none(),
            "no static remote capability: {}",
            cap["identifier"]
        );
    }
}

/// Pull the identifiers between two markers (used for build.rs COMMANDS and
/// the `generate_handler!` list).
fn idents_in(src: &str, start: &str, end: &str) -> BTreeSet<String> {
    let from = src.find(start).unwrap_or_else(|| panic!("missing {start}"));
    let rest = &src[from + start.len()..];
    let body = &rest[..rest.find(end).unwrap()];
    body.split(',')
        .map(|s| {
            s.trim()
                .trim_matches('"')
                .trim_start_matches("commands::")
                .to_owned()
        })
        .filter(|s| !s.is_empty())
        .collect()
}

/// build.rs COMMANDS == generate_handler! list == capability `allow-*` ids.
#[test]
fn ipc_allowlist_is_consistent() {
    let build_rs: BTreeSet<String> = idents_in(&read("build.rs"), "COMMANDS: &[&str] = &[", "];");
    let handler: BTreeSet<String> = idents_in(&read("src/lib.rs"), "generate_handler![", "])");
    let granted: BTreeSet<String> = capabilities()
        .iter()
        .flat_map(|c| c["permissions"].as_array().unwrap().clone())
        .map(|p| {
            p.as_str()
                .unwrap()
                .strip_prefix("allow-")
                .unwrap()
                .replace('-', "_")
        })
        .collect();
    assert_eq!(build_rs, handler, "build.rs COMMANDS vs generate_handler!");
    assert_eq!(build_rs, granted, "build.rs COMMANDS vs capability grants");
}

#[test]
fn every_command_calls_guard_first() {
    let src = read("src/commands.rs");
    let fns: Vec<&str> = src.split("#[tauri::command]").skip(1).collect();
    assert!(!fns.is_empty());
    for f in fns {
        let name = f.split("fn ").nth(1).unwrap().split('(').next().unwrap();
        let guarded = f.contains("guard(&window)?;")
            || f.contains("guard_allow_server_origin(&window, &state)?;");
        assert!(
            guarded,
            "command {name} must call guard() or guard_allow_server_origin() first"
        );
    }
}

#[test]
fn updater_is_configured_safely() {
    let conf = conf();
    let up = &conf["plugins"]["updater"];
    let pubkey = up["pubkey"].as_str().unwrap_or_default();
    assert!(!pubkey.is_empty(), "updater pubkey is required");
    assert!(!pubkey.contains("PRIVATE"), "never commit private keys");
    for ep in up["endpoints"].as_array().expect("endpoints") {
        assert!(
            ep.as_str().unwrap().starts_with("https://"),
            "updater endpoints must be https"
        );
    }
    assert_eq!(
        conf["bundle"]["createUpdaterArtifacts"], false,
        "release workflow enables this with the CI secret"
    );
}

#[test]
fn no_secrets_committed() {
    let root = PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../..");
    for name in ["src-tauri/tauri.conf.json", "package.json"] {
        let raw = fs::read_to_string(root.join(name)).unwrap();
        assert!(!raw.contains("BEGIN PRIVATE KEY"));
        assert!(!raw.contains("TAURI_SIGNING_PRIVATE_KEY\":"));
    }
    let gitignore = fs::read_to_string(root.join(".gitignore")).unwrap();
    assert!(gitignore.contains("*.key"));
}
