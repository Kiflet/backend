#!/bin/sh
# Runs a command with the settings of .env in this folder, when there is one:
#
#   scripts/with-env.sh go run ./cmd/server serve
#
# The Makefile runs the app, its demo data and the sandbox with it. What is set
# already wins over .env (PORT=8090 make run), but for the variables DEFAULTED
# names: those that the Makefile set because no one else had. The shell reads
# .env, so a value with spaces needs quotes, and a mistake in it stops here.
set -e
if [ -f .env ]; then
	# shellcheck disable=SC2086 # a list of names
	given=$(unset $DEFAULTED DEFAULTED && export -p)
	set -a
	# shellcheck source=/dev/null
	. ./.env
	eval "$given"
	set +a
fi
unset DEFAULTED
exec "$@"
