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
# no versions of its own), a fourth, and a folder that every backup shares:
#
#   kiflet_<time>_objects.list.gz   which files the app's bucket had
#   objects/                        the files, each stored once, so a night
#                                   adds only the new ones. One that the app
#                                   no longer has is deleted once no backup
#                                   lists it (objects-gone.txt says since
#                                   when it is gone).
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
# weeks of backups stay here (KEEP_DAYS), 90 days in the bucket. The app's
# files are then in the bucket alone (scripts/fetch-backup.sh brings them).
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
# shellcheck source=scripts/objects.sh
. scripts/objects.sh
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
app="$(here app)"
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
  objects="$BACKUP_DIR/kiflet_${stamp}_objects.list.gz$ext"
  store_settings
fi
base=""
if [ "$(compose exec -T postgres psql -U logistics -d logistics -tAc 'SHOW archive_mode')" = on ]; then
  base="$BACKUP_DIR/kiflet_${stamp}_base.tar.gz$ext"
fi
# Written under a temporary name, so a failed run leaves nothing that looks
# like a backup.
work="$(mktemp -d "$BACKUP_DIR/.work.XXXXXX")" # and at /backups/$at in the containers
at="${work##*/}"
trap 'rm -rf "$work" "$db.partial" "$settings.partial" ${files:+"$files.partial"} ${base:+"$base.partial"}' EXIT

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
  # What is kept already, by the bucket's own account rather than by a note
  # of what was sent: a file it has lost is sent again.
  if [ -n "$bucket" ]; then
    # (3 is rclone's "there is no such folder": the first time.)
    if { offsite lsf --recursive --files-only "offsite:$bucket/objects" >"$work/kept" 2>"$work/said" || [ $? -eq 3 ]; } &&
      offsite copy --include '/objects-gone.txt' "offsite:$bucket" "/backups/$at"; then
      :
    else
      cat "$work/said" >&2
      incomplete="which files $bucket has already can't be read"
    fi
    keep_files="${BACKUP_S3_KEEP_DAYS:-90}"
  else
    mkdir -p "$BACKUP_DIR/objects"
    find "$BACKUP_DIR/objects" -type f -printf '%P\n' >"$work/kept"
    if [ -f "$BACKUP_DIR/objects-gone.txt" ]; then cp "$BACKUP_DIR/objects-gone.txt" "$work/"; fi
    keep_files="$KEEP_DAYS"
  fi
  if [ -z "$incomplete" ]; then
    echo "The app's files:"
    store -v "$BACKUP_DIR:/backups" backup-files --dir=/backups --time="$stamp" --keep-days="$keep_files" \
      --kept="/backups/$at/kept" --gone="/backups/$at/objects-gone.txt" --expired="/backups/$at/expired" ||
      incomplete="some or all of the app's files couldn't be copied from $STORE_S3_ENDPOINT"
  fi
  # Without some, it is still worth keeping, and so is the rest without any:
  # the store may be gone with the machine it was on.
  [ -f "$objects" ] || objects=""
fi
if [ -n "$base" ]; then
  # One tar of the data directory with the WAL it needs to be consistent,
  # over the socket. A checkpoint first, so it starts at once.
  compose exec -T postgres pg_basebackup -U logistics -D - -Ft -X fetch -c fast | gzip | seal >"$base.partial"
  mv "$base.partial" "$base"
fi

if [ -n "$bucket" ]; then
  # rclone checks each file's size and checksum once it is in the bucket. The
  # app's files go first, so that a list never comes without them, and only
  # what is encrypted goes: those from before there was a key stay here.
  if [ -n "$objects" ] && [ -d "$BACKUP_DIR/objects" ]; then
    offsite move --include '*.age' /backups/objects "offsite:$bucket/objects"
  fi
  offsite copy --include "${db##*/}" ${files:+--include "${files##*/}"} --include "${settings##*/}" \
    ${base:+--include "${base##*/}"} ${objects:+--include "${objects##*/}"} /backups "offsite:$bucket"
  keep_days="${BACKUP_S3_KEEP_DAYS:-90}"
  if [ "$keep_days" != 0 ]; then
    offsite delete --include '/kiflet_*' --min-age "${keep_days}d" "offsite:$bucket"
  fi
fi
find "$BACKUP_DIR" -maxdepth 1 -name 'kiflet_*' -mtime "+${KEEP_DAYS}" -delete

# The app's files that only backups deleted by now had: the last thing done,
# with this backup safe.
if [ -n "$objects" ] && [ -z "$incomplete" ]; then
  if [ -n "$bucket" ]; then
    if [ -s "$work/expired" ]; then offsite delete --files-from "/backups/$at/expired" "offsite:$bucket/objects"; fi
    offsite copy --include '/objects-gone.txt' "/backups/$at" "offsite:$bucket"
    # Those from before there was a bucket, once no list here needs them.
    if [ -d "$BACKUP_DIR/objects" ] && [ -z "$(find "$BACKUP_DIR" -maxdepth 1 -name 'kiflet_*_objects.list.gz' -print -quit)" ]; then
      find "$BACKUP_DIR/objects" -type f ! -name '*.age' -delete
    fi
  else
    (cd "$BACKUP_DIR/objects" && xargs -r -d '\n' rm -f --) <"$work/expired"
    mv "$work/objects-gone.txt" "$BACKUP_DIR/objects-gone.txt"
  fi
fi
if [ -d "$BACKUP_DIR/objects" ]; then
  # What a run that was cut short left half written.
  find "$BACKUP_DIR/objects" -name '.partial-*' -mmin +1440 -delete
  find "$BACKUP_DIR/objects" -mindepth 1 -type d -empty -delete
fi

if [ -n "$incomplete" ]; then
  echo "Database: $db"
  echo "backup.sh: $incomplete, so this backup lacks them. The database and the settings are backed up${bucket:+, off the machine too}." >&2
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
