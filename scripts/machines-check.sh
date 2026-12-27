#!/usr/bin/env bash
# Runs production's files as four machines on this computer (two app
# machines, the data machine, and one with a copy of the database:
# deployments/machines), with Garage and RabbitMQ on three of them, and takes
# parts of them away. Each is a stack with a network and an address of its
# own.
# Pebble, Let's Encrypt's test server, gives the certificates, and only
# ever asks the first machine for proof.
#
#   scripts/machines-check.sh            # on ghcr.io/kiflet/backend:local
#   KEEP=1 scripts/machines-check.sh     # leaves the machines running
#
# It uses the networks 10.77.1.0/24 to 10.77.4.0/24 and 10.77.9.0/24, or
# those of another CHECK_NET (10.78), and names its stacks kiflet-check1 to 4,
# or after another CHECK_NAME.
set -euo pipefail

cd "$(dirname "$0")/.."
CHECK_DIR="$(mktemp -d)"
CHECK_NET="${CHECK_NET:-10.77}"
CHECK_NAME="${CHECK_NAME:-kiflet-check}"
export CHECK_DIR CHECK_NET
image="${PEBBLE_IMAGE:-ghcr.io/letsencrypt/pebble:2.10.3}"

say() { echo "$(date +%H:%M:%S) $*"; }
# as <machine> <command>: with that machine's settings.
as() {
  local n=$1 part=app store=:deployments/machines/store.yml
  shift
  [ "$n" -ge 3 ] && part=data
  [ "$n" = 2 ] && store=""
  MACHINE=$n ENV_FILE="$CHECK_DIR/$n.env" COMPOSE_PROJECT_NAME="$CHECK_NAME$n" COMPOSE_PROGRESS=quiet \
    COMPOSE_FILE="deployments/docker-compose.prod.yml:deployments/machines/$part.yml$store:deployments/machines/check/$part.yml" "$@"
}
# on <machine> <docker compose arguments>
on() {
  local n=$1
  shift
  as "$n" docker compose --env-file "$CHECK_DIR/$n.env" "$@"
}
cleanup() {
  status=$?
  if [ "$status" -ne 0 ]; then
    for n in 1 2 3 4; do on "$n" logs --no-color --tail 40 || true; done
  fi
  if [ -z "${KEEP:-}" ]; then
    for n in 1 2 3 4; do on "$n" down --volumes >/dev/null 2>&1 || true; done
    docker rm --force "$CHECK_NAME-pebble" >/dev/null 2>&1 || true
    docker network rm "$CHECK_NAME-acme" >/dev/null 2>&1 || true
    rm -rf "$CHECK_DIR"
  fi
  exit "$status"
}
trap cleanup EXIT
fail() { echo "machines-check: $*" >&2; exit 1; }

# What each machine's .env has beside staging's. The providers are the
# app's own stand-ins: there is no sandbox here.
both="$(cat deployments/staging/staging.env)
DOMAIN=kiflet.test
SANDBOX_URL=
SMS_PROVIDER=mock
MAIL_PROVIDER=mock
PAYMENT_PROVIDER=none
WAL_ARCHIVE=off"
stores="STORE_1=$CHECK_NET.3.1
STORE_2=$CHECK_NET.4.1
STORE_3=$CHECK_NET.1.1
RABBITMQ_COOKIE=machines-check-cookie"
cat >"$CHECK_DIR/3.env" <<EOF
$both
$stores
RABBITMQ_NAME=rabbitmq
PRIVATE_ADDRESS=$CHECK_NET.3.1
DB_PEER=$CHECK_NET.4.1
COMPOSE_PROFILES=garage,rabbitmq,redis,metrics
EOF
cat >"$CHECK_DIR/4.env" <<EOF
$both
$stores
RABBITMQ_NAME=rabbitmq2
PRIVATE_ADDRESS=$CHECK_NET.4.1
DB_PEER=$CHECK_NET.3.1
COMPOSE_PROFILES=metrics
MONITOR_MACHINES=$CHECK_NET.1.1 $CHECK_NET.2.1 $CHECK_NET.3.1
EOF
rabbit=amqp://kiflet:staging-rabbitmq-password
for n in 1 2; do
  cat >"$CHECK_DIR/$n.env" <<EOF
$both
$stores
RABBITMQ_NAME=rabbitmq3
PRIVATE_ADDRESS=$CHECK_NET.$n.1
PEER_ADDRESS=$CHECK_NET.$((3 - n)).1
COMPOSE_PROFILES=workers,metrics
APP_SECRET=machines-check-app-secret-of-both-machines
DB_ADDR=$CHECK_NET.3.1:6432,$CHECK_NET.4.1:6432
DB_DIRECT_ADDR=$CHECK_NET.3.1:5432,$CHECK_NET.4.1:5432
REDIS_URL=redis://:staging-redis-password@$CHECK_NET.3.1:6379/0
RABBITMQ_URL=$rabbit@$CHECK_NET.3.1:5672/,$rabbit@$CHECK_NET.4.1:5672/,$rabbit@$CHECK_NET.1.1:5672/
GARAGE_ADDR=$CHECK_NET.3.1:3900 $CHECK_NET.4.1:3900 $CHECK_NET.1.1:3900
ACME_CA=https://pebble:14000/dir
EOF
done

# A machine without the secret they share must not start.
if (sed -i 's/^APP_SECRET=/NOT_SET=/' "$CHECK_DIR/2.env"; on 2 config --quiet) 2>/dev/null; then
  fail "an app machine starts without APP_SECRET"
fi
sed -i 's/^NOT_SET=/APP_SECRET=/' "$CHECK_DIR/2.env"

docker network create --subnet "$CHECK_NET.9.0/24" --gateway "$CHECK_NET.9.1" "$CHECK_NAME-acme" >/dev/null
docker run --detach --name "$CHECK_NAME-pebble" --network "$CHECK_NAME-acme" \
  --publish "$CHECK_NET.9.1:14000:14000" --publish "$CHECK_NET.9.1:15000:15000" \
  --add-host "kiflet.test:$CHECK_NET.1.1" --add-host "files.kiflet.test:$CHECK_NET.1.1" \
  --env PEBBLE_VA_NOSLEEP=1 \
  --volume "$PWD/deployments/machines/check/pebble.json:/test/config/pebble-config.json:ro" \
  "$image" >/dev/null
# What signed Pebble's own certificate, for Caddy to trust.
docker cp --quiet "$CHECK_NAME-pebble:/test/certs/pebble.minica.pem" "$CHECK_DIR/ca.pem"
chmod 755 "$CHECK_DIR"
chmod 644 "$CHECK_DIR/ca.pem"

# The second database machine, started before there is a database to copy,
# must not make an empty one of its own. Garage and RabbitMQ on it, and on
# the first app machine, wait for the data machine's.
on 1 up --detach garage rabbitmq
on 4 up --detach postgres garage rabbitmq
sleep 4
on 4 logs postgres 2>&1 | grep -q "It must be running for this one to copy it" || fail "an empty copy doesn't wait for the main database"
# As it was before it had a copy: a new database, and no DB_PEER.
sed -i 's/^DB_PEER=/NOT_SET=/' "$CHECK_DIR/3.env"
on 3 up --detach --wait
sed -i 's/^NOT_SET=/DB_PEER=/' "$CHECK_DIR/3.env"
on 3 up --detach --wait
on 4 up --detach --wait
on 1 up --detach --wait garage rabbitmq
say "both database machines are up, and Garage and RabbitMQ on three"
on 1 up --detach --wait
on 2 up --detach --wait
say "both app machines are up"
curl -fsSk --retry 10 --retry-connrefused --retry-delay 1 "https://$CHECK_NET.9.1:15000/roots/0" >"$CHECK_DIR/root.pem"

# ask <machine[,machine]> [curl's arguments]: a page of the app, through the
# machines' addresses in the order given, as DNS gives a client both.
ask() {
  local to="$CHECK_NET.${1/,/.1,$CHECK_NET.}.1"
  shift
  curl -fsS --max-time 10 --output /dev/null --cacert "$CHECK_DIR/root.pem" \
    --resolve "kiflet.test:443:$to" "$@" https://kiflet.test/readyz
}
# all <what> <machines>: none of 60 requests, 10 at a time, fails.
all() {
  local i failed=0
  local -a asked=()
  for i in $(seq 60); do
    ask "$2" 2>>"$CHECK_DIR/errors" &
    asked+=($!)
    if ((i % 10 == 0)); then
      for p in "${asked[@]}"; do wait "$p" || failed=$((failed + 1)); done
      asked=()
      sleep 0.5
    fi
  done
  [ "$failed" = 0 ] || { sort "$CHECK_DIR/errors" | uniq -c >&2; fail "$1: $failed of 60 requests failed"; }
  say "$1: all 60 requests answered"
}
for n in 1 2; do
  for i in $(seq 90); do
    if ask "$n" 2>/dev/null; then break; fi
    [ "$i" -lt 90 ] || fail "machine $n has no certificate"
    sleep 1
  done
  say "machine $n answers, with a certificate of its own"
done

# A phone's photos go through either machine to a Garage, which refuses this
# one's signature in words of its own.
for n in 1 2; do
  curl -sS --max-time 10 --cacert "$CHECK_DIR/root.pem" --resolve "files.kiflet.test:443:$CHECK_NET.$n.1" \
    "https://files.kiflet.test/kiflet/photo?X-Amz-Signature=wrong" | grep -q '<Error>' ||
    fail "machine $n doesn't lead to Garage"
done
say "both machines lead to Garage"

# file <curl's arguments>: a file as the app on machine 2 reaches it, through
# its Caddy.
file() {
  local caddy
  caddy="$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$(on 2 ps --quiet caddy)")"
  curl -fsS --max-time 15 --aws-sigv4 "aws:amz:$(from S3_REGION):s3" --user "$(from S3_ACCESS_KEY):$(from S3_SECRET_KEY)" \
    "$@" "http://$caddy:3900/$(from S3_BUCKET)/machines-check"
}
from() { sed -n "s/^$1=//p" "$CHECK_DIR/2.env" | tail -n 1; }
# together <machine> <how many>: as many nodes of Garage and of RabbitMQ are
# there, and every queue has a copy on each.
together() {
  local garage queues i
  for i in $(seq 60); do
    garage="$(on "$1" exec -T garage /garage status 2>/dev/null | sed -n '/HEALTHY NODES/,/^$/p' | grep -c ':3901' || true)"
    # Over HTTP: rabbitmqctl lists only the queues led from here, and hangs,
    # since the other nodes can't reach it past the ports store.yml opens.
    queues="$(on "$1" exec -T rabbitmq wget -qO- "http://${rabbit#amqp://}@127.0.0.1:15672/api/queues?columns=type,online" 2>/dev/null |
      jq "map(select(.type == \"quorum\")) | length > 0 and all(.online | length == $2)" || true)"
    if [ "$garage" = "$2" ] && [ "$queues" = true ]; then return 0; fi
    sleep 1
  done
  on "$1" exec -T garage /garage status >&2 || true
  on "$1" exec -T rabbitmq rabbitmqctl -q cluster_status >&2 || true
  fail "Garage and RabbitMQ aren't on $2 machines"
}
together 3 3
head -c 300000 /dev/urandom >"$CHECK_DIR/photo"
file --upload-file "$CHECK_DIR/photo"
say "a photo stored on three machines, and every queue"
# A machine that is cut off, or loses its power, closes nothing: whoever was
# waiting for it waits on.
on 4 pause garage rabbitmq
frozen=$SECONDS
for i in 1 2 3 4; do
  until file --output "$CHECK_DIR/back" 2>/dev/null; do
    [ $((SECONDS - frozen)) -lt 40 ] || fail "files hang while one of three machines is silent"
  done
  cmp "$CHECK_DIR/back" "$CHECK_DIR/photo" || fail "the photo came back different"
done
say "one of the three silent: the photo read four times in $((SECONDS - frozen)) seconds"
on 4 unpause garage rabbitmq
together 3 3

# watched <query>: what machine 4's Prometheus answers, a line for each.
watched() {
  on 4 exec -T prometheus wget -qO- "http://127.0.0.1:9090/api/v1/query?query=$(jq -rn --arg q "$1" '$q | @uri')" |
    jq -r '.data.result[].metric | "\(.machine // "here") \(.job)"' | sort | uniq -c | awk '{print $2, $3}'
}
# sees <what> <query> <answer>: it does within two scrapes and a bit.
sees() {
  local got=""
  for _ in $(seq 90); do
    got="$(watched "$2" 2>/dev/null || true)"
    if [ "$got" = "$3" ]; then say "$1"; return 0; fi
    sleep 1
  done
  fail "$1: Prometheus has"$'\n'"$got"$'\n'"and not"$'\n'"$3"
}
sees "one Prometheus has the figures of all four machines" 'up == 1' "$CHECK_NET.1.1 garage
$CHECK_NET.1.1 kiflet
$CHECK_NET.1.1 prometheus
$CHECK_NET.1.1 rabbitmq
$CHECK_NET.1.1 rabbitmq-queues
$CHECK_NET.2.1 kiflet
$CHECK_NET.2.1 prometheus
$CHECK_NET.3.1 garage
$CHECK_NET.3.1 prometheus
$CHECK_NET.3.1 rabbitmq
$CHECK_NET.3.1 rabbitmq-queues
here garage
here rabbitmq
here rabbitmq-queues"

# The demo company's reports, by someone signed in through machine 2.
web() {
  curl -fsS --max-time 30 --cacert "$CHECK_DIR/root.pem" --resolve "kiflet.test:443:$CHECK_NET.2.1" \
    --cookie "$CHECK_DIR/jar" --cookie-jar "$CHECK_DIR/jar" --header "Origin: https://kiflet.test" "$@"
}
report() { web --output "$1" "https://kiflet.test/app/reports?format=csv&section=drivers"; }
# reads <copy|main>: how many reads for reports it has answered.
reads() {
  local n
  for n in 1 2; do
    # shellcheck disable=SC2016 # the container's own
    on "$n" exec -T app sh -c 'wget -qO- --header "Authorization: Bearer $METRICS_TOKEN" http://127.0.0.1:8080/metrics'
  done | sed -n "s/^kiflet_database_copy_reads_total{database=\"$1\"} //p" | awk '{n += $1} END {print n + 0}'
}
# reported <what> <copy|main>: that database answers the reports, with what
# they said before.
reported() {
  local before
  for _ in $(seq 40); do
    before="$(reads "$2")"
    report "$CHECK_DIR/report" || fail "$1: no report"
    cmp "$CHECK_DIR/report" "$CHECK_DIR/report-main" || fail "$1: another report"
    if [ "$(reads "$2")" -gt "$before" ]; then say "$1"; return 0; fi
    sleep 1
  done
  fail "$1: the $2 database doesn't answer it"
}
on 4 stop postgres
on 2 exec -T app kiflet seed >/dev/null
web --output /dev/null --data-urlencode "identifier=demo@kiflet.et" --data-urlencode "password=kiflet-demo" https://kiflet.test/login
report "$CHECK_DIR/report-main"
[ "$(wc -l <"$CHECK_DIR/report-main")" -gt 3 ] || fail "the report has no drivers"
reported "without a copy of the database, the main one answers a report" main
on 4 up --detach --wait postgres
reported "the copy answers it, once it has caught up" copy
on 4 pause postgres
frozen=$SECONDS
report "$CHECK_DIR/report"
[ $((SECONDS - frozen)) -lt 15 ] || fail "a report waits $((SECONDS - frozen)) seconds for a silent copy"
reported "the copy silent, the main one answers it, the first in $((SECONDS - frozen)) seconds" main
on 4 unpause postgres
reported "the copy answers it again" copy

on 2 stop app
all "the second machine's app stopped, asking the first" 1
on 2 start app
on 2 up --detach --wait app
sleep 3 # Caddy asks every 2 seconds who is up.
on 1 stop app
all "the first machine's app stopped, asking the first" 1
on 1 stop
all "the first machine gone, asking either" 1,2
all "the first machine gone, asking the second" 2
on 1 start
on 1 up --detach --wait
together 4 3
say "the first machine is back"

# The data machine.
sql() { on "$1" exec -T postgres psql -U logistics -d logistics -qtAc "$2"; }
status() { as "$1" scripts/database.sh; }
copying() {
  for _ in $(seq 20); do
    if status "$1" | grep -q '^The copy is'; then return 0; fi
    sleep 1
  done
  status "$1" >&2
  fail "no copy follows the main database"
}
copying 4
if CONFIRM=yes as 4 scripts/database.sh switch 2>/dev/null; then fail "it switches while the main database runs"; fi
sql 3 "CREATE TABLE machines_check (x int); INSERT INTO machines_check VALUES (1)"
for _ in $(seq 20); do
  if [ "$(sql 4 "SELECT count(*) FROM machines_check" 2>/dev/null)" = 1 ]; then break; fi
  sleep 0.5
done
on 3 kill
lost=$SECONDS
CONFIRM=yes as 4 scripts/database.sh switch
[ "$(sql 4 "SELECT count(*) FROM machines_check")" = 1 ] || fail "the copy lacks what the main database had"
until ask 2 2>/dev/null; do
  [ $((SECONDS - lost)) -lt 60 ] || fail "the app doesn't find the database that took over"
  sleep 0.5
done
say "the data machine lost, the copy took over: answering again after $((SECONDS - lost)) seconds"
all "on the copy that took over" 2
file | cmp - "$CHECK_DIR/photo" || fail "the photo is lost with the data machine"
file --upload-file "$CHECK_DIR/photo" || fail "no photo can be stored without the data machine"
say "photos are read and stored without the data machine"
# A timed job goes from the scheduler to a worker through RabbitMQ.
since="$(sql 4 "SELECT now()")"
until [ "$(sql 4 "SELECT count(*) FROM job_runs WHERE started_at > '$since'")" -gt 0 ]; do
  [ $((SECONDS - lost)) -lt 150 ] || fail "nothing goes through RabbitMQ without the data machine"
  sleep 1
done
say "a job went through RabbitMQ without the data machine, $((SECONDS - lost)) seconds after it was lost"

sees "it says which machine is lost" 'up == 0' "$CHECK_NET.3.1 prometheus"
sees "and shows nothing old of it" "up{machine=\"$CHECK_NET.3.1\"}" "$CHECK_NET.3.1 prometheus"

# The old one is back, and must not be a second main database.
# (Not what waits for its database, which would hold this up.)
on 3 up --detach postgres garage rabbitmq redis
sleep 5
if sql 3 "SELECT 1" >/dev/null 2>&1; then fail "the replaced database runs beside the one that took over"; fi
all "the replaced database back" 2
CONFIRM=yes as 3 scripts/database.sh copy
copying 3
status 3
together 3 3
all "the data machine back, its database a copy" 2
reported "the copy, now on the data machine, answers a report" copy
say "machines-check: passed"
