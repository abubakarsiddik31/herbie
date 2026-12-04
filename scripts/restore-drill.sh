#!/usr/bin/env bash
# Backup/restore drill: build a throwaway database, back it up, restore it
# into an empty database, and prove the data survived and that restore refuses
# to touch a live database. Needs a PostgreSQL server that can create
# databases, Go (to build the migrate binary) and the pg client tools.
#
#   DRILL_PG_BASE=postgres://postgres:postgres@localhost:5432 scripts/restore-drill.sh
#
# Environment:
#   DRILL_PG_BASE      server URL without database or query (default above)
#   PG_CLIENT_IMAGE    run pg client tools in this image (match server version)
# Only the databases herbie_drill_src, herbie_drill_dst and herbie_drill_bad
# are created and dropped.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd "$here/.." && pwd)
# shellcheck source=pg-common.sh
# shellcheck source-path=SCRIPTDIR
. "$here/pg-common.sh"

base=${DRILL_PG_BASE:-postgres://postgres:postgres@localhost:5432}
admin="$base/postgres?sslmode=disable"
src_url="$base/herbie_drill_src?sslmode=disable"
dst_url="$base/herbie_drill_dst?sslmode=disable"
bad_url="$base/herbie_drill_bad?sslmode=disable"
dbs=(herbie_drill_src herbie_drill_dst herbie_drill_bad)

work=$(mktemp -d)

drop_all() {
  local db
  for db in "${dbs[@]}"; do
    psql_q "$admin" "DROP DATABASE IF EXISTS $db WITH (FORCE)" >/dev/null 2>&1 || true
  done
}
cleanup() {
  drop_all
  rm -rf -- "$work"
}
trap cleanup EXIT

step() { echo "==> $*"; }
fingerprint() {
  psql_q "$1" "
    SELECT (SELECT count(*) FROM users) || ':' ||
           (SELECT count(*) FROM user_provider_keys) || ':' ||
           md5((SELECT string_agg(u::text, '|' ORDER BY u.id) FROM users u)) || ':' ||
           md5((SELECT string_agg(k::text, '|' ORDER BY k.user_id, k.provider) FROM user_provider_keys k))"
}

drop_all
for db in "${dbs[@]}"; do
  psql_q "$admin" "CREATE DATABASE $db" >/dev/null
done

step "building server and migrating the source database"
(cd "$repo/backend" && go build -o "$work/herbie" ./cmd/server)
DATABASE_URL=$src_url JWT_SECRET=0123456789abcdef0123456789abcdef GEMINI_API_KEY=drill \
  "$work/herbie" migrate >"$work/migrate.log" 2>&1 || { cat "$work/migrate.log"; die "migrate failed"; }

step "seeding"
sentinel="drill-sentinel-$$-$(date +%s)"
psql_q "$src_url" "
  INSERT INTO users (email, password_hash) VALUES
    ('drill-a@example.test', 'hash-a'),
    ('drill-b@example.test', 'hash-b'),
    ('drill-c@example.test', 'hash-c');
  INSERT INTO user_provider_keys (user_id, provider, encrypted_key)
    SELECT id, 'openai', jsonb_build_object('_enc', '$sentinel', 'kid', 'v0') FROM users WHERE email = 'drill-a@example.test';
  INSERT INTO user_provider_keys (user_id, provider, encrypted_key)
    SELECT id, 'gemini', jsonb_build_object('_enc', 'other-' || '$sentinel') FROM users WHERE email = 'drill-b@example.test';
" >/dev/null
want=$(fingerprint "$src_url")
echo "source fingerprint: $want"

step "backup"
DATABASE_URL=$src_url "$here/backup.sh" --skip-minio "$work/backup"
grep -q '^vault_key_ids=user_provider_keys:v0:2' "$work/backup/MANIFEST" \
  || die "MANIFEST is missing the vault key-id counts"
if grep -q "$sentinel" "$work/backup/MANIFEST"; then
  die "MANIFEST must not contain stored values"
fi
[ "$(stat -c %a "$work/backup" 2>/dev/null || stat -f %Lp "$work/backup")" = "700" ] \
  || die "backup directory is not mode 0700"
if DATABASE_URL=$src_url "$here/backup.sh" --skip-minio "$work/backup" >/dev/null 2>&1; then
  die "backup overwrote an existing directory"
fi

step "restore into an empty database"
"$here/restore.sh" "$work/backup" --target-url "$dst_url" --skip-minio
got=$(fingerprint "$dst_url")
[ "$got" = "$want" ] || die "restored data differs: want $want, got $got"
stored=$(psql_q "$dst_url" "SELECT encrypted_key->>'_enc' FROM user_provider_keys WHERE provider = 'openai'")
[ "$stored" = "$sentinel" ] || die "sentinel did not survive the restore"

step "restore must refuse a non-empty target"
if "$here/restore.sh" "$work/backup" --target-url "$dst_url" --skip-minio >"$work/refuse.log" 2>&1; then
  die "restore succeeded against a non-empty target"
fi
grep -q 'not empty' "$work/refuse.log" || die "refusal did not explain itself: $(cat "$work/refuse.log")"
[ "$(fingerprint "$dst_url")" = "$want" ] || die "refused restore still changed the target"

step "restore must refuse a tampered backup"
cp -R "$work/backup" "$work/tampered"
printf 'x' >>"$work/tampered/db.dump"
if "$here/restore.sh" "$work/tampered" --target-url "$bad_url" --skip-minio >"$work/tamper.log" 2>&1; then
  die "restore accepted a backup whose checksum does not match"
fi
grep -qi 'checksum' "$work/tamper.log" || die "tamper refusal did not mention the checksum"
[ "$(psql_q "$bad_url" "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")" = "0" ] \
  || die "tampered restore touched the target"

step "force-wipe restore replaces a live database"
psql_q "$dst_url" "DELETE FROM user_provider_keys" >/dev/null
"$here/restore.sh" "$work/backup" --target-url "$dst_url" --skip-minio --force-wipe --yes
[ "$(fingerprint "$dst_url")" = "$want" ] || die "force-wipe restore did not reproduce the data"

echo "restore drill passed"
