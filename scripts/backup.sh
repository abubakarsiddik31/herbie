#!/usr/bin/env bash
# Back up Herbie: a pg_dump of the database plus a mirror of the MinIO
# documents bucket, with a MANIFEST of checksums and non-secret metadata.
#
#   DATABASE_URL=postgres://... scripts/backup.sh [outdir] [--skip-minio]
#
# outdir defaults to ./backups/<UTC timestamp> and must not exist yet.
# Environment:
#   DATABASE_URL       source database (required; .env is not read)
#   PG_CLIENT_IMAGE    run pg_dump/psql in this image (e.g. postgres:17-alpine)
#                      so the client matches the server version
#   MC_IMAGE           run mc in this image (e.g. minio/mc)
#   MINIO_ENDPOINT, MINIO_ACCESS_KEY, MINIO_SECRET_KEY, MINIO_USE_SSL,
#   DOCUMENTS_BUCKET   MinIO connection (bucket defaults to golem-chatbot-documents)
# Weaviate is not backed up: vectors are rebuilt by re-indexing documents.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=pg-common.sh
# shellcheck source-path=SCRIPTDIR
. "$here/pg-common.sh"

usage() {
  sed -n '2,/^set -euo/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'
}

outdir=""
skip_minio=0
while [ $# -gt 0 ]; do
  case "$1" in
    --skip-minio) skip_minio=1 ;;
    -h | --help)
      usage
      exit 0
      ;;
    -*) die "unknown option $1" ;;
    *)
      [ -z "$outdir" ] || die "only one output directory may be given"
      outdir=$1
      ;;
  esac
  shift
done

: "${DATABASE_URL:?DATABASE_URL must be set}"
outdir=${outdir:-./backups/$(date -u +%Y%m%dT%H%M%SZ)}
[ ! -e "$outdir" ] || die "$outdir already exists; refusing to overwrite a backup"

umask 077
mkdir -p "$(dirname "$outdir")"
mkdir -m 0700 "$outdir"
cleanup() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    echo "backup failed; removing incomplete $outdir" >&2
    rm -rf -- "$outdir"
  fi
}
trap cleanup EXIT

echo "dumping database..."
pgrun pg_dump -Fc --no-owner "$DATABASE_URL" >"$outdir/db.dump"

minio_state=skipped
bucket=${DOCUMENTS_BUCKET:-golem-chatbot-documents}
if [ "$skip_minio" -eq 0 ]; then
  echo "mirroring MinIO bucket $bucket..."
  mc_setup
  mkdir "$outdir/minio"
  mcrun "$outdir/minio" mirror --preserve "local/$bucket" @DIR@
  minio_state=included
fi

db_name=$(psql_q "$DATABASE_URL" "SELECT current_database()")
server_version=$(psql_q "$DATABASE_URL" "SHOW server_version")
goose_version=$(psql_q "$DATABASE_URL" "SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied") || goose_version=unknown
pg_dump_version=$(pgrun pg_dump --version)
vault_counts=$(psql_q "$DATABASE_URL" "
  SELECT 'vault_key_ids=' || tbl || ':' || kid || ':' || count(*) FROM (
    SELECT 'user_provider_keys' AS tbl,
           CASE WHEN jsonb_typeof(encrypted_key) = 'object' AND encrypted_key ? '_enc'
                THEN COALESCE(encrypted_key->>'kid', 'v0') ELSE 'plaintext' END AS kid
      FROM user_provider_keys
    UNION ALL
    SELECT 'workflow_credentials',
           CASE WHEN jsonb_typeof(data) = 'object' AND data ? '_enc'
                THEN COALESCE(data->>'kid', 'v0') ELSE 'plaintext' END
      FROM workflow_credentials
  ) s GROUP BY tbl, kid ORDER BY tbl, kid") || vault_counts=""

{
  echo "# Herbie backup manifest. Contains checksums and counts only, never secrets."
  echo "format=1"
  echo "created_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "database=$db_name"
  echo "postgres_server_version=$server_version"
  echo "pg_dump_version=$pg_dump_version"
  echo "goose_version=$goose_version"
  echo "minio=$minio_state"
  if [ "$minio_state" = included ]; then
    echo "minio_bucket=$bucket"
  fi
  if [ -n "$vault_counts" ]; then
    echo "$vault_counts"
  fi
  (
    cd "$outdir"
    sha256_of db.dump
    if [ "$minio_state" = included ]; then
      find minio -type f -print0 | LC_ALL=C sort -z | while IFS= read -r -d '' f; do
        sha256_of "$f"
      done
    fi
  ) | sed 's/^/sha256 /'
} >"$outdir/MANIFEST.tmp"
mv "$outdir/MANIFEST.tmp" "$outdir/MANIFEST"
echo "backup written to $outdir"
