#!/usr/bin/env bash
# Backs up a Kiflet deployment, in three files:
#
#   kiflet_<time>.dump              the database
#   kiflet_<time>_files.tar.gz      the app's volume: signatures and photos
#                                   stored on disk, and the app secret
#   kiflet_<time>_settings.tar.gz   this machine's settings: .env,
#                                   backup.env and deployments/secrets/
#
# when the app keeps its files in S3 (STORAGE_TYPE=s3: Garage, which keeps
# no versions of its own), a fourth:
#
#   kiflet_<time>_objects.tar.gz    every object in the app's bucket
#
# and with WAL archiving on (WAL_ARCHIVE=on in .env), another:
#
#   kiflet_<time>_base.tar.gz       the database's files as they are
#                                   (pg_basebackup), which the archived
#                                   WAL brings forward to any moment since:
#                                   see scripts/ship-wal.sh and
#                                   scripts/restore-pitr.sh
#
# With backup.env (backup.env.example is the template), each is encrypted
# with age as it is written, and named with .age at the end, then copied to a
# bucket off the machine. A backup leaves the machine only encrypted. Two
# weeks of backups stay here (KEEP_DAYS), 90 days in the bucket.
#
#   scripts/backup.sh                       # e.g. nightly from cron
#   BACKUP_DIR=/mnt/backups scripts/backup.sh
#
# It runs against deployments/docker-compose.prod.yml with .env. COMPOSE_FILE
# and ENV_FILE choose another stack, as for `docker compose`, and
# BACKUP_ENV_FILE another backup.env:
#
#   COMPOSE_FILE=deployments/docker-compose.prod.yml:deployments/staging/compose.yml \
#     ENV_FILE=deployments/staging/staging.env scripts/backup.sh
#
# Backups hold the app secret and customers' details, so they are readable
# by their owner only.
set -euo pipefail
umask 077

cd "$(dirname "$0")/.."
# shellcheck source=scripts/stack.sh
. scripts/stack.sh
BACKUP_DIR="${BACKUP_DIR:-/var/backups/kiflet}"
KEEP_DAYS="${KEEP_DAYS:-14}"

# backup.env, if there is one. One named in BACKUP_ENV_FILE must exist.
settings_file="${BACKUP_ENV_FILE:-backup.env}"
if [ -n "${BACKUP_ENV_FILE:-}" ] || [ -f "$settings_file" ]; then
  set -a
  # shellcheck source=/dev/null
  . "$settings_file"
  set +a
fi
bucket="${BACKUP_S3_BUCKET:-}"
read -r -a recipients <<<"${BACKUP_AGE_RECIPIENTS:-}"
if [ -n "$bucket" ] && [ ${#recipients[@]} -eq 0 ]; then
  echo "backup.sh: BACKUP_S3_BUCKET is set and BACKUP_AGE_RECIPIENTS isn't. Backups leave the machine only encrypted." >&2
  exit 1
fi

age_args=()
for r in "${recipients[@]}"; do age_args+=(-r "$r"); done
ext=""
if [ ${#age_args[@]} -gt 0 ]; then
  command -v age >/dev/null || { echo "backup.sh: BACKUP_AGE_RECIPIENTS is set, and age isn't installed (apt install age)." >&2; exit 1; }
  # A key that isn't one stops the backup now, not after the dump.
  age "${age_args[@]}" </dev/null >/dev/null
  ext=".age"
fi
# Standard input to standard output, encrypted to the recipients if there
# are any: nothing unencrypted reaches the disk.
seal() { if [ -n "$ext" ]; then age "${age_args[@]}"; else cat; fi; }

mkdir -p "$BACKUP_DIR"
BACKUP_DIR="$(cd "$BACKUP_DIR" && pwd)"
# rclone in a container, with the backups at /backups, as their owner.
offsite() {
  COMPOSE_FILE="${BACKUP_COMPOSE_FILE:-deployments/docker-compose.backup.yml}" \
    docker compose --progress quiet --env-file /dev/null run --rm --no-deps -T \
    --user "$(id -u):$(id -g)" -v "$BACKUP_DIR:/backups" offsite "$@"
}

# The app's bucket, read with its own keys over the stack's network.
store() {
  COMPOSE_FILE="${BACKUP_COMPOSE_FILE:-deployments/docker-compose.backup.yml}" \
    docker compose --progress quiet --env-file /dev/null run --rm --no-deps -T \
    --user "$(id -u):$(id -g)" -v "$BACKUP_DIR:/backups" objects "$@"
}
# The app's settings: its own, or this machine's when it runs on others.
app="$(here app)"
app_env() { if [ -n "$app" ]; then compose exec -T app printenv "$1" 2>/dev/null || true; else setting "$1"; fi; }
if [ -z "$app" ] && [ "$(app_env STORAGE_TYPE)" != s3 ]; then
  echo "backup.sh: the app runs on other machines, so its files are in S3, and $ENV_FILE doesn't say where. Set STORAGE_TYPE=s3 and the S3_* settings here too, or the backup would leave the files out." >&2
  exit 1
fi

if [ "$(compose exec -T postgres psql -U logistics -d postgres -qtAc 'SELECT pg_is_in_recovery()')" = t ]; then
  echo "This machine has a copy of the database: the machine with the main one makes the backups."
  exit
fi

stamp="$(date +%Y%m%d_%H%M%S)"
started=$SECONDS
db="$BACKUP_DIR/kiflet_${stamp}.dump$ext"
# The app's volume. On other machines it holds nothing: their files are in
# S3, and their secret is in their .env.
files=""
if [ -n "$app" ]; then files="$BACKUP_DIR/kiflet_${stamp}_files.tar.gz$ext"; fi
settings="$BACKUP_DIR/kiflet_${stamp}_settings.tar.gz$ext"
objects=""
if [ "$(app_env STORAGE_TYPE)" = s3 ]; then
  objects="$BACKUP_DIR/kiflet_${stamp}_objects.tar.gz$ext"
  STORE_S3_ENDPOINT="$(app_env S3_ENDPOINT)" STORE_S3_REGION="$(app_env S3_REGION)"
  STORE_S3_ACCESS_KEY="$(app_env S3_ACCESS_KEY)" STORE_S3_SECRET_KEY="$(app_env S3_SECRET_KEY)"
  store_bucket="$(app_env S3_BUCKET)"
  STACK_NETWORK="$(compose config | sed -n 's/^name: //p')_default"
  export STORE_S3_ENDPOINT STORE_S3_REGION STORE_S3_ACCESS_KEY STORE_S3_SECRET_KEY STACK_NETWORK
fi
base=""
if [ "$(compose exec -T postgres psql -U logistics -d logistics -tAc 'SHOW archive_mode')" = on ]; then
  base="$BACKUP_DIR/kiflet_${stamp}_base.tar.gz$ext"
fi
# Written under a temporary name, so a failed run leaves nothing that looks
# like a backup.
trap 'rm -rf "$db.partial" "$settings.partial" ${files:+"$files.partial"} ${base:+"$base.partial"} ${objects:+"$objects.partial" "$BACKUP_DIR/.objects-$stamp"}' EXIT

compose exec -T postgres pg_dump -U logistics -Fc logistics | seal >"$db.partial"
mv "$db.partial" "$db"
if [ -n "$files" ]; then
  compose exec -T app tar -C /data -czf - . | seal >"$files.partial"
  mv "$files.partial" "$files"
fi
keep=("$ENV_FILE" deployments/secrets)
if [ -f "$settings_file" ]; then keep+=("$settings_file"); fi
tar -czf - "${keep[@]}" | seal >"$settings.partial"
mv "$settings.partial" "$settings"
incomplete=""
if [ -n "$objects" ]; then
  # Copied out plain into a folder only the owner reads, then archived and
  # encrypted like the rest; the folder goes at once.
  mkdir -m 700 "$BACKUP_DIR/.objects-$stamp"
  if store copy "store:$store_bucket" "/backups/.objects-$stamp"; then
    tar -C "$BACKUP_DIR/.objects-$stamp" -czf - . | seal >"$objects.partial"
    mv "$objects.partial" "$objects"
  else
    # The rest is still worth keeping, and taking off the machine: the
    # store may be gone with the machine it was on.
    incomplete=yes
    objects=""
  fi
  rm -rf "$BACKUP_DIR/.objects-$stamp"
fi
if [ -n "$base" ]; then
  # One tar of the data directory with the WAL it needs to be consistent,
  # over the socket. A checkpoint first, so it starts at once.
  compose exec -T postgres pg_basebackup -U logistics -D - -Ft -X fetch -c fast | gzip | seal >"$base.partial"
  mv "$base.partial" "$base"
fi

if [ -n "$bucket" ]; then
  # rclone checks each file's size and checksum once it is in the bucket.
  offsite copy --include "${db##*/}" ${files:+--include "${files##*/}"} --include "${settings##*/}" \
    ${base:+--include "${base##*/}"} ${objects:+--include "${objects##*/}"} /backups "offsite:$bucket"
  keep_days="${BACKUP_S3_KEEP_DAYS:-90}"
  if [ "$keep_days" != 0 ]; then
    offsite delete --include 'kiflet_*' --min-age "${keep_days}d" "offsite:$bucket"
  fi
fi
find "$BACKUP_DIR" -name 'kiflet_*' -mtime "+${KEEP_DAYS}" -delete

if [ -n "$incomplete" ]; then
  echo "Database: $db"
  echo "backup.sh: the app's files couldn't be read from ${STORE_S3_ENDPOINT}, so this backup has none of them. The database and the settings are backed up${bucket:+, off the machine too}." >&2
  exit 1
fi

# Said to the app, which alerts when the last backup is too old
# (kiflet_backup_last_success_timestamp_seconds): only once it is all done,
# the copy off the machine included.
compose exec -T postgres psql -U logistics -d logistics -qv ON_ERROR_STOP=1 -v "ms=$(((SECONDS - started) * 1000))" <<'SQL'
INSERT INTO job_runs (name, started_at, duration_ms, last_ok_at) VALUES ('backup', now(), :ms, now())
ON CONFLICT (name) DO UPDATE
SET started_at = EXCLUDED.started_at, duration_ms = EXCLUDED.duration_ms, error = NULL,
    last_ok_at = EXCLUDED.last_ok_at, runs = job_runs.runs + 1;
SQL

echo "Database: $db"
if [ -n "$files" ]; then echo "Files:    $files"; fi
echo "Settings: $settings"
if [ -n "$objects" ]; then echo "Objects:  $objects"; fi
if [ -n "$base" ]; then echo "Base:     $base"; fi
if [ -n "$bucket" ]; then echo "Off-site: $bucket"; fi
echo "Restore with: ${ext:+AGE_IDENTITY=<private key file> }scripts/restore.sh $db ${files:-''}${objects:+ $objects}"
