#!/usr/bin/env bash
# Desktop quality gate: `make desktop-check`.
#
# Always runs (any OS, no GUI libs needed): rustfmt, clippy + tests for
# herbie-desktop-core (includes the static security-policy lint), eslint for
# ui/, and the frontend typecheck.
# Runs when GUI libs are available (or DESKTOP_FULL=1, as in CI): clippy and
# tests for the whole workspace including the Tauri crate.
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT=$(cd .. && pwd)

step() { printf '\n==> %s\n' "$*"; }

have_gui_libs() {
  case "$(uname -s)" in
    Linux) command -v pkg-config >/dev/null 2>&1 && pkg-config --exists webkit2gtk-4.1 gtk+-3.0 ;;
    *) return 0 ;; # macOS/Windows ship WebKit/WebView2; the build will tell us.
  esac
}

step "cargo fmt --check"
cargo fmt --all -- --check

step "clippy + tests: herbie-desktop-core"
cargo clippy -p herbie-desktop-core --all-targets -- -D warnings
cargo test -p herbie-desktop-core

if [ "${DESKTOP_FULL:-0}" = "1" ] || have_gui_libs; then
  step "clippy + tests: whole workspace (Tauri crate)"
  cargo clippy --workspace --all-targets -- -D warnings
  cargo test --workspace
else
  printf '\n!! SKIPPED Tauri crate (webkit2gtk-4.1 dev libs not found).\n'
  printf '!! Install them (see GUIDE.md "Prerequisites") or run in CI (DESKTOP_FULL=1).\n'
fi

step "eslint ui/"
[ -d node_modules ] || npm ci --no-audit --no-fund
npm run --silent lint

step "frontend typecheck"
cd "$ROOT/frontend"
[ -d node_modules ] || npm ci --no-audit --no-fund
npx tsc -b

printf '\ndesktop-check OK\n'
