#!/usr/bin/env bash
# The main database and its copy, on two database machines
# (docs/deploy.md, "A copy of the database"). Run on one of them:
#
#   scripts/database.sh           which this machine has, and how far behind
#                                 the copy is
#   scripts/database.sh switch    makes the copy on this machine the main
#                                 database: when the other machine is lost,
#                                 or to work on it
#   scripts/database.sh copy      throws away the database on this machine
#                                 and copies the main one: after a switch,
#                                 on the machine that was replaced
#
# Each asks for this machine's address before it changes anything;
# CONFIRM=yes skips the question. COMPOSE_FILE and ENV_FILE choose the
# stack, as for backup.sh.
set -euo pipefail

cd "$(dirname "$0")/.."
# shellcheck source=scripts/stack.sh
. scripts/stack.sh
export COMPOSE_PROGRESS=quiet
peer="$(setting DB_PEER)"
address="$(setting PRIVATE_ADDRESS)"
stop() { echo "database.sh: $*" >&2; exit 1; }
[ -n "$peer" ] || stop "DB_PEER isn't set in $ENV_FILE: this machine's database has no copy."

here_sql() { compose exec -T postgres psql -U logistics -d postgres -qtAc "$1" 2>/dev/null; }
# The other machine's, from this one's container.
peer_sql() {
  compose run --rm --no-deps -T --entrypoint sh postgres \
    -c "PGPASSWORD=\$POSTGRES_PASSWORD PGCONNECT_TIMEOUT=3 psql -h '$peer' -U logistics -d postgres -qtAc \"\$0\"" "$1" 2>/dev/null
}
role="SELECT CASE WHEN pg_is_in_recovery() THEN 'copy' WHEN current_setting('transaction_read_only') = 'on' THEN 'replaced' ELSE 'main' END"
confirm() {
  [ "${CONFIRM:-}" != yes ] || return 0
  local answer
  read -r -p "$1 Type \"$address\" to go on: " answer
  [ "$answer" = "$address" ] || { echo "Nothing changed."; exit 1; }
}

ours="$(here_sql "$role" || true)"
theirs="$(peer_sql "$role" || true)"

case "${1:-status}" in
  status)
    echo "This machine ($address): ${ours:-no answer}"
    echo "The other ($peer): ${theirs:-no answer}"
    behind="SELECT CASE WHEN count(*) = 0 THEN 'No copy is connected to the main database.' ELSE 'The copy is ' || pg_size_pretty(max(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn))) || ' behind.' END FROM pg_stat_replication WHERE state = 'streaming'"
    case "$ours $theirs" in
      main\ *) here_sql "$behind" ;;
      *\ main) peer_sql "$behind" ;;
      *) echo "Neither is the main database." ;;
    esac
    ;;
  switch)
    case "$ours" in
      copy) ;;
      main) stop "the main database is already on this machine." ;;
      *) stop "there is no copy running on this machine to switch to." ;;
    esac
    # Two main databases would each get some of the work.
    [ "$theirs" != main ] ||
      stop "the main database, at $peer, is running. Stop it there first, and nothing is lost: docker compose --env-file .env stop pgbouncer postgres"
    last="$(here_sql "SELECT COALESCE(to_char(pg_last_xact_replay_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC', 'unknown')")"
    confirm "The database at $peer doesn't answer. This makes the copy on this machine the main database; its last change is from $last, and any after that is lost."
    [ "$(here_sql "SELECT pg_promote(true, 60)")" = t ] || stop "the copy didn't take over: docker compose logs postgres says why."
    for _ in $(seq 30); do
      # shellcheck disable=SC2016 # the container's own variable
      if compose exec -T pgbouncer sh -c '! [ -f /run/pgbouncer/copy ] && PGPASSWORD=$DB_PASSWORD psql -h 127.0.0.1 -p 6432 -U logistics -d logistics -qtAc "SELECT 1"' >/dev/null 2>&1; then
        echo "This machine has the main database now, and the app is finding it by itself."
        echo "Next: take a backup here (scripts/backup.sh), the base of what follows. When the other machine is back, run scripts/database.sh copy on it."
        exit
      fi
      sleep 1
    done
    stop "the copy took over, and PgBouncer beside it doesn't answer: docker compose logs pgbouncer says why."
    ;;
  copy)
    [ "$theirs" = main ] || stop "the database at $peer isn't a main database that answers, so there is nothing to copy. Nothing changed."
    [ "$ours" != main ] || stop "this machine has a main database too. Look at both (scripts/database.sh) before throwing one away. Nothing changed."
    confirm "This deletes the database on this machine and copies the one at $peer."
    compose stop pgbouncer postgres
    # shellcheck disable=SC2016 # the container's own variable
    compose run --rm --no-deps -T --entrypoint sh postgres -c 'find "$PGDATA" -mindepth 1 -delete'
    echo "Copying. The bigger the database, the longer: docker compose logs -f postgres follows it."
    compose up -d --wait postgres pgbouncer
    echo "This machine has a copy of the database at $peer, and follows it."
    ;;
  *)
    sed -n '3,18p' "$0" >&2
    exit 2
    ;;
esac
