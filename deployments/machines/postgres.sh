#!/bin/sh
# Postgres on a database machine (data.yml). With DB_PEER, the address of
# the other database machine, one of the two is the main database and the
# other its copy, and this decides which this one may be before it starts:
#
# - with no data, it copies the other, and follows it from there;
# - with data that was the main database's, it doesn't start if the other
#   has taken over since. Two main databases would each get some of the
#   work, and nothing can put them together again.
#
# scripts/database.sh switches between them.
set -eu
data=${PGDATA:-/var/lib/postgresql/data}
peer=${DB_PEER:-}
say() { echo "kiflet: $*" >&2; }
# Restarted by Docker, which waits longer each time; not at once.
refuse() { say "$*"; sleep 10; exit 1; }

# The other's timeline if it is the main database, "copy" if it isn't, and
# nothing if it doesn't answer. A database that takes over begins a new
# timeline, one higher.
theirs() {
	PGPASSWORD=$POSTGRES_PASSWORD PGCONNECT_TIMEOUT=3 psql -h "$peer" -U "$POSTGRES_USER" -d postgres -qtAc \
		"SELECT CASE WHEN current_setting('transaction_read_only') = 'on' THEN 'copy' ELSE left(pg_walfile_name(pg_current_wal_lsn()), 8) END" \
		2>/dev/null || true
}

if [ -n "$peer" ]; then
	rm -rf "$data/copying"
	if [ ! -s "$data/PG_VERSION" ]; then
		case "$(theirs)" in
		'') refuse "no data here, and the database at $peer doesn't answer. It must be running for this one to copy it" ;;
		copy) refuse "no data here, and the database at $peer is itself a copy" ;;
		esac
		say "copying the database at $peer"
		chown postgres:postgres "$data"
		chmod 700 "$data"
		# Into a folder of its own, and the file that says there is data
		# last: a copy cut short is begun again, never started.
		PGPASSWORD=$POSTGRES_PASSWORD gosu postgres pg_basebackup -h "$peer" -U "$POSTGRES_USER" \
			-D "$data/copying" -X stream -c fast -R
		rm -f "$data/copying/pg_hba.conf.bak"
		find "$data/copying" -mindepth 1 -maxdepth 1 ! -name PG_VERSION -exec mv {} "$data/" \;
		mv "$data/copying/PG_VERSION" "$data/PG_VERSION"
		rmdir "$data/copying"
		say "copied"
	elif [ ! -f "$data/standby.signal" ]; then
		main=$(theirs)
		ours=$(pg_controldata "$data" | sed -n "s/^Latest checkpoint's TimeLineID: *//p")
		case $main in
		'' | copy) ;;
		*)
			if [ $((0x$main)) -gt "$ours" ]; then
				refuse "the database at $peer took over from this one, which must not run beside it. To make this its copy: scripts/database.sh copy"
			fi
			;;
		esac
	fi
fi

# What the copy may miss while it is down before it has to be made again; and
# the main one keeps the rows a report on the copy still reads, or the report
# would be cut short.
exec docker-entrypoint.sh "$@" -c hba_file=/etc/kiflet/pg_hba.conf -c wal_keep_size="${DB_WAL_KEEP:-4GB}" -c hot_standby_feedback=on
