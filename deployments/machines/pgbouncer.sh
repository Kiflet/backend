#!/bin/sh
# PgBouncer on a database machine (data.yml): it runs only while the
# Postgres beside it is the main database. The app has the addresses of
# both machines and uses the one that answers, so this is what moves it
# when scripts/database.sh switches.
#
# It also watches for the other database (DB_PEER) having taken over while
# this one still runs, as when a cut network heals: this one then takes no
# more writes, and lets go of everyone connected to it.
set -u
peer=${DB_PEER:-}
copy=/run/pgbouncer/copy # there while PgBouncer isn't meant to answer
pid=
say() { echo "kiflet: $*" >&2; }
ask() {
	PGPASSWORD=$DB_PASSWORD PGCONNECT_TIMEOUT=3 psql -h "$1" -U logistics -d postgres -qtAc "$2" 2>/dev/null
}
# A main database's timeline, "copy", or nothing when it doesn't answer
# (postgres.sh).
state() {
	ask "$1" "SELECT CASE WHEN current_setting('transaction_read_only') = 'on' THEN 'copy' ELSE left(pg_walfile_name(pg_current_wal_lsn()), 8) END"
}
# SIGINT: the transactions in hand finish.
stop() {
	[ -n "$pid" ] || return 0
	kill -INT "$pid" 2>/dev/null
	wait "$pid"
	pid=
}
trap 'stop; exit 0' INT TERM

while :; do
	ours=$(state postgres)
	case $ours in
	'' | copy) ;;
	*)
		theirs=
		[ -n "$peer" ] && theirs=$(state "$peer")
		case $theirs in
		'' | copy) ;;
		*)
			if [ $((0x$theirs)) -gt $((0x$ours)) ]; then
				say "the database at $peer took over from this one: no more writes here. To make this its copy: scripts/database.sh copy"
				ask postgres "ALTER SYSTEM SET default_transaction_read_only = on" >/dev/null
				ask postgres "SELECT pg_reload_conf()" >/dev/null
				ask postgres "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid()" >/dev/null
				ours=copy
			else
				say "the database at $peer is a main database too, on timeline $theirs, and this one is on $ours: stop one of them"
			fi
			;;
		esac
		;;
	esac
	case $ours in
	'') ;; # Restarting: requests wait for it in PgBouncer.
	copy)
		touch "$copy"
		if [ -n "$pid" ]; then
			say "the database here is a copy now: PgBouncer stops"
			stop
		fi
		;;
	*)
		if [ -z "$pid" ] || ! kill -0 "$pid" 2>/dev/null; then
			[ -f "$copy" ] && say "the database here is the main one: PgBouncer starts"
			rm -f "$copy"
			/etc/pgbouncer/start.sh &
			pid=$!
		fi
		;;
	esac
	# Not a plain sleep, which would hold a signal up.
	sleep 2 &
	wait $!
done
