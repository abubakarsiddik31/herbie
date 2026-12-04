# shellcheck shell=bash
# Helpers shared by backup.sh, restore.sh and restore-drill.sh. Source only.

die() {
  echo "error: $*" >&2
  exit 1
}

# pgrun TOOL ARGS...: run a PostgreSQL client tool (psql, pg_dump, pg_restore).
# With PG_CLIENT_IMAGE set it runs inside that image on the host network, so
# the client version can match the server (e.g. PG_CLIENT_IMAGE=postgres:17-alpine).
pgrun() {
  if [ -n "${PG_CLIENT_IMAGE:-}" ]; then
    command -v docker >/dev/null 2>&1 || die "PG_CLIENT_IMAGE is set but docker is not installed"
    docker run --rm -i --network host "$PG_CLIENT_IMAGE" "$@"
  else
    command -v "$1" >/dev/null 2>&1 || die "$1 not found; install the PostgreSQL client tools or set PG_CLIENT_IMAGE"
    "$@"
  fi
}

# psql_q URL SQL: run one statement and print bare, unaligned output.
psql_q() {
  pgrun psql "$1" -X -A -t -q -v ON_ERROR_STOP=1 -c "$2"
}

# mc_setup: configure the "local" mc alias from MINIO_* in the environment
# without putting credentials on a command line.
mc_setup() {
  local scheme=http
  [ "${MINIO_USE_SSL:-false}" = "true" ] && scheme=https
  MC_HOST_local="${scheme}://${MINIO_ACCESS_KEY:?MINIO_ACCESS_KEY must be set}:${MINIO_SECRET_KEY:?MINIO_SECRET_KEY must be set}@${MINIO_ENDPOINT:?MINIO_ENDPOINT must be set}"
  export MC_HOST_local
}

# mcrun DIR ARGS...: run mc. The literal argument @DIR@ stands for DIR, which
# is mounted at /data when mc runs from MC_IMAGE.
mcrun() {
  local dir=$1 target=$1 arg
  local -a args=()
  shift
  [ -n "${MC_IMAGE:-}" ] && target=/data
  for arg in "$@"; do
    if [ "$arg" = "@DIR@" ]; then args+=("$target"); else args+=("$arg"); fi
  done
  if [ -n "${MC_IMAGE:-}" ]; then
    command -v docker >/dev/null 2>&1 || die "MC_IMAGE is set but docker is not installed"
    docker run --rm --network host --user "$(id -u):$(id -g)" -e MC_HOST_local -e MC_CONFIG_DIR=/tmp/mc \
      -v "$dir:/data" "$MC_IMAGE" "${args[@]}"
  else
    command -v mc >/dev/null 2>&1 || die "mc not found; install the MinIO client, set MC_IMAGE, or pass --skip-minio"
    mc "${args[@]}"
  fi
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$@"
  else
    shasum -a 256 "$@"
  fi
}

# sha256_verify DIR: check the "sha256 <hash>  <path>" lines of DIR/MANIFEST.
sha256_verify() {
  local dir=$1 lines
  lines=$(grep '^sha256 ' "$dir/MANIFEST" | sed 's/^sha256 //') || die "MANIFEST has no checksums"
  printf '%s\n' "$lines" | grep -Eq '  db\.dump$' || die "MANIFEST has no checksum for db.dump"
  if [ -d "$dir/minio" ]; then
    local f
    while IFS= read -r f; do
      printf '%s\n' "$lines" | sed 's/^[^ ]*  //' | grep -Fxq -- "${f#"$dir"/}" || die "file not listed in MANIFEST: ${f#"$dir"/}"
    done < <(find "$dir/minio" -type f)
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$dir" && printf '%s\n' "$lines" | sha256sum -c --quiet -)
  else
    (cd "$dir" && printf '%s\n' "$lines" | shasum -a 256 -c --quiet -)
  fi
}
