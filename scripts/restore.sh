#!/usr/bin/env bash
# Restore a backup made by scripts/backup.sh into an explicit target database.
#
#   scripts/restore.sh <backup-dir> --target-url URL [--skip-minio] [--force-wipe [--yes]]
#
# The target must be given explicitly (the environment and .env are never
# used) and must hold no tables in the public schema. --force-wipe drops the
# public schema first, after you type the database name (or pass --yes).
# Checksums in MANIFEST are verified before anything is touched.
# Environment:
#   PG_CLIENT_IMAGE    run pg_restore/psql in this image (match the server version)
#   MC_IMAGE           run mc in this image
#   MINIO_ENDPOINT, MINIO_ACCESS_KEY, MINIO_SECRET_KEY, MINIO_USE_SSL
#                      MinIO target; all must be set explicitly to restore objects
#   DOCUMENTS_BUCKET   overrides the bucket name recorded in MANIFEST
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=pg-common.sh
# shellcheck source-path=SCRIPTDIR
. "$here/pg-common.sh"

usage() {
  sed -n '2,/^set -euo/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'
}

backup=""
target=""
force=0
assume_yes=0
skip_minio=0
while [ $# -gt 0 ]; do
  case "$1" in
    --target-url)
      [ $# -ge 2 ] || die "--target-url needs a value"
      target=$2
      shift
      ;;
    --force-wipe) force=1 ;;
    --yes) assume_yes=1 ;;
    --skip-minio) skip_minio=1 ;;
    -h | --help)
      usage
      exit 0
      ;;
    -*) die "unknown option $1" ;;
    *)
      [ -z "$backup" ] || die "only one backup directory may be given"
      backup=$1
      ;;
  esac
  shift
done

[ -n "$backup" ] || die "usage: restore.sh <backup-dir> --target-url URL [--force-wipe [--yes]]"
[ -n "$target" ] || die "--target-url is required; this script never guesses a target"
[ -f "$backup/MANIFEST" ] || die "$backup/MANIFEST not found"
[ -f "$backup/db.dump" ] || die "$backup/db.dump not found"

manifest_value() {
  grep "^$1=" "$backup/MANIFEST" | head -n 1 | cut -d= -f2-
}

[ "$(manifest_value format)" = "1" ] || die "unsupported MANIFEST format"

echo "verifying checksums..."
sha256_verify "$backup" || die "checksum verification failed; the backup is corrupt or modified"

db_name=$(psql_q "$target" "SELECT current_database()") || die "cannot connect to the target database"
tables=$(psql_q "$target" "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")

if [ "$tables" -gt 0 ]; then
  if [ "$force" -ne 1 ]; then
    die "target database \"$db_name\" is not empty ($tables tables in public); restore into an empty database, or pass --force-wipe to replace its contents"
  fi
  if [ "$assume_yes" -ne 1 ]; then
    [ -t 0 ] || die "--force-wipe needs an interactive terminal to confirm, or --yes"
    echo "This will DROP every object in the public schema of database \"$db_name\"."
    printf 'Type the database name to continue: '
    read -r typed
    [ "$typed" = "$db_name" ] || die "confirmation did not match; nothing was changed"
  fi
  echo "wiping public schema of \"$db_name\"..."
  psql_q "$target" "SET client_min_messages = warning; DROP SCHEMA public CASCADE; CREATE SCHEMA public;" >/dev/null
fi

echo "restoring into \"$db_name\"..."
pgrun pg_restore --no-owner --exit-on-error -1 -d "$target" <"$backup/db.dump"

want_goose=$(manifest_value goose_version)
got_goose=$(psql_q "$target" "SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied") || got_goose=unknown
if [ "$want_goose" != "unknown" ] && [ "$want_goose" != "$got_goose" ]; then
  die "restored schema version $got_goose does not match the backup ($want_goose)"
fi

if [ "$(manifest_value minio)" = "included" ] && [ "$skip_minio" -eq 0 ]; then
  : "${MINIO_ENDPOINT:?set MINIO_ENDPOINT explicitly, or pass --skip-minio}"
  : "${MINIO_ACCESS_KEY:?set MINIO_ACCESS_KEY explicitly, or pass --skip-minio}"
  : "${MINIO_SECRET_KEY:?set MINIO_SECRET_KEY explicitly, or pass --skip-minio}"
  bucket=${DOCUMENTS_BUCKET:-$(manifest_value minio_bucket)}
  mc_setup
  echo "restoring MinIO objects into bucket $bucket..."
  mcrun "$backup/minio" mb --ignore-existing "local/$bucket"
  if [ "$force" -ne 1 ] && [ -n "$(mcrun "$backup/minio" ls "local/$bucket")" ]; then
    die "MinIO bucket \"$bucket\" is not empty; restore into an empty bucket, or pass --force-wipe to overwrite"
  fi
  if [ "$force" -eq 1 ]; then
    mcrun "$backup/minio" mirror --preserve --overwrite @DIR@ "local/$bucket"
  else
    mcrun "$backup/minio" mirror --preserve @DIR@ "local/$bucket"
  fi
fi

echo "restore complete (schema version $got_goose)."
echo "Reminder: Weaviate is not restored. Re-index documents to rebuild vector search (see docs/operations.md)."
