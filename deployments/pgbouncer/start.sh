#!/bin/sh
# Writes PgBouncer's two generated files, then becomes PgBouncer. The
# password may hold any character: in the file a double quote is doubled.
set -eu
umask 077
: "${DB_PASSWORD:?set DB_PASSWORD}"
printf '"%s" "%s"\n' "${DB_USER:-logistics}" "$(printf '%s' "$DB_PASSWORD" | sed 's/"/""/g')" \
	> /run/pgbouncer/userlist.txt
printf '[databases]\n%s = host=%s port=%s pool_size=%s\n' \
	"${DB_NAME:-logistics}" "${DB_HOST:-postgres}" "${DB_PORT:-5432}" "${POOL_SIZE:-100}" \
	> /run/pgbouncer/databases.ini
exec pgbouncer /etc/pgbouncer/pgbouncer.ini
