#!/usr/bin/env bash
# Restores a backup made by scripts/backup.sh: the database, the app's
# volume when the files archive is given, and the app's bucket when its list
# is given too, with the files it lists in objects/ beside it
# (scripts/fetch-backup.sh brings them). Each replaces what is there now: the
# bucket is made what the list says, so files added since are deleted, and
# only those missing or changed are put back. The app is stopped meanwhile.
#
#   scripts/restore.sh /var/backups/kiflet/kiflet_20261104_020000.dump \
#     /var/backups/kiflet/kiflet_20261104_020000_files.tar.gz \
#     /var/backups/kiflet/kiflet_20261104_020000_objects.list.gz
#
# An encrypted backup (.age) needs AGE_IDENTITY, the file holding one of the
# private keys it was encrypted to. All of it is decrypted before anything is
# replaced, so a wrong key or a damaged copy changes nothing:
#
#   AGE_IDENTITY=~/kiflet-backup.key scripts/restore.sh \
#     kiflet_20261104_020000.dump.age kiflet_20261104_020000_files.tar.gz.age
#
# The settings archive isn't restored here: docs/deploy.md has how, for a
# new machine. COMPOSE_FILE and ENV_FILE choose the stack, as for
# backup.sh. It asks for the stack's name before replacing anything;
# CONFIRM=yes skips the question.
set -euo pipefail
umask 077

cd "$(dirname "$0")/.."
if [ $# -lt 1 ] || [ $# -gt 3 ]; then
  echo "usage: $0 <database.dump[.age]> [<files.tar.gz[.age]> [<objects.list.gz[.age]>]]" >&2
  exit 2
fi
db="$1"
files="${2:-}"
objects="${3:-}"
encrypted=""
for f in "$db" ${files:+"$files"} ${objects:+"$objects"}; do
  [ -r "$f" ] || { echo "cannot read $f" >&2; exit 1; }
  case "$f" in *.age) encrypted=yes ;; esac
done
# shellcheck source=scripts/stack.sh
. scripts/stack.sh
# shellcheck source=scripts/objects.sh
. scripts/objects.sh
case "$objects" in
  *_objects.tar.gz*)
    echo "$objects is from before each file was stored once. Restore it with scripts/restore.sh of the release that made it." >&2
    exit 1
    ;;
esac

if [ -n "$encrypted" ]; then
  [ -n "${AGE_IDENTITY:-}" ] || { echo "The backup is encrypted: set AGE_IDENTITY to the file holding its private key." >&2; exit 2; }
  command -v age >/dev/null || { echo "The backup is encrypted, and age isn't installed (apt install age)." >&2; exit 1; }
  # Beside the backup, which has room for it, unlike a /tmp in memory.
  plain="$(mktemp -d "$(dirname "$db")/.restore.XXXXXX")"
  trap 'rm -rf "$plain"' EXIT
  decrypt() {
    case "$1" in
      *.age)
        local out
        out="$plain/$(basename "${1%.age}")"
        age -d -i "$AGE_IDENTITY" -o "$out" "$1" || { echo "Cannot decrypt $1 with $AGE_IDENTITY. Nothing changed." >&2; exit 1; }
        echo "$out"
        ;;
      *) echo "$1" ;;
    esac
  }
  db="$(decrypt "$db")"
  if [ -n "$files" ]; then files="$(decrypt "$files")"; fi
fi

if [ -n "$objects" ]; then
  # The bucket the app uses, from its own settings, read while it runs.
  [ "$(app_env STORAGE_TYPE)" = s3 ] || { echo "The app isn't running with STORAGE_TYPE=s3, so there is no bucket to restore $3 to. Nothing changed." >&2; exit 1; }
  store_settings
  mounts=(-v "$(cd "$(dirname "$objects")" && pwd):/backups:ro")
  identity=()
  if [ -n "${AGE_IDENTITY:-}" ]; then
    mounts+=(-v "$(realpath "$AGE_IDENTITY"):/identity:ro")
    identity=(--identity=/identity)
  fi
  put_back() { store "${mounts[@]}" restore-files "$@" "${identity[@]}" "/backups/${objects##*/}"; }
  # Everything it would put back is read first, so a wrong key or a damaged
  # file changes nothing.
  put_back --check || { echo "Cannot restore the app's files from $3. Nothing changed. If some aren't here, scripts/fetch-backup.sh brings them." >&2; exit 1; }
fi

name="$(compose config | sed -n 's/^name: //p')"
if [ "${CONFIRM:-}" != yes ]; then
  what="the database"
  [ -n "$files" ] && what="the database and the app's files"
  [ -n "$objects" ] && what="the database, the app's files and its bucket"
  read -r -p "This replaces $what of \"$name\" with the backup. Type \"$name\" to go on: " answer
  [ "$answer" = "$name" ] || { echo "Nothing changed."; exit 1; }
fi

# Nothing may write meanwhile: the app and its workers stop, and PgBouncer,
# the only way in for those on other machines, which carry on once it is
# back.
mapfile -t writers < <(here app worker pgbouncer)
compose stop "${writers[@]}"
# Into a new database, so nothing of the current one stays behind.
compose exec -T postgres psql -U logistics -d postgres -q -v ON_ERROR_STOP=1 \
  -c 'DROP DATABASE IF EXISTS logistics WITH (FORCE)' \
  -c 'CREATE DATABASE logistics OWNER logistics'
# The dump grants a company's work its tables, but the role it grants them to
# is the server's and not in it: a new server has none until the app has
# migrated once.
compose exec -T postgres psql -U logistics -d postgres -q -v ON_ERROR_STOP=1 <<'SQL'
SELECT 'CREATE ROLE kiflet_company NOLOGIN'
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'kiflet_company') \gexec
SQL
compose exec -T postgres pg_restore -U logistics -d logistics --no-owner --exit-on-error <"$db"
if [ -n "$files" ]; then
  # The app's own container has a read-only root; a one-off container of
  # its image writes to the volume.
  compose run --rm --no-deps -T --entrypoint sh app \
    -c 'find /data -mindepth 1 -delete && tar -C /data -xzf -' <"$files"
fi
if [ -n "$objects" ]; then
  put_back
fi
# PgBouncer first, for the app to find.
if [ -n "$(here pgbouncer)" ]; then compose up -d --no-deps --no-recreate --wait pgbouncer; fi
compose start "${writers[@]}"
echo "Restored. The app is starting again: \`docker compose ps\` shows it healthy once it is."
