#!/usr/bin/env bash
# Runs production's files as three machines on this computer (two app
# machines and the data machine: deployments/machines) and takes parts of
# them away. Each is a stack with a network and an address of its own.
# Pebble, Let's Encrypt's test server, gives the certificates, and only
# ever asks the first machine for proof.
#
#   scripts/machines-check.sh            # on ghcr.io/kiflet/backend:local
#   KEEP=1 scripts/machines-check.sh     # leaves the machines running
#
# It uses the networks 10.77.1.0/24 to 10.77.3.0/24 and 10.77.9.0/24, or
# those of another CHECK_NET (10.78).
set -euo pipefail

cd "$(dirname "$0")/.."
CHECK_DIR="$(mktemp -d)"
CHECK_NET="${CHECK_NET:-10.77}"
export CHECK_DIR CHECK_NET
image="${PEBBLE_IMAGE:-ghcr.io/letsencrypt/pebble:2.10.3}"

say() { echo "$(date +%H:%M:%S) $*"; }
# on <machine> <docker compose arguments>
on() {
  local n=$1 part=app
  shift
  [ "$n" = 3 ] && part=data
  MACHINE=$n docker compose --progress quiet -p "kiflet-check$n" \
    --env-file deployments/staging/staging.env --env-file "$CHECK_DIR/$n.env" \
    -f deployments/docker-compose.prod.yml -f "deployments/machines/$part.yml" \
    -f "deployments/machines/check/$part.yml" "$@"
}
cleanup() {
  status=$?
  if [ "$status" -ne 0 ]; then
    for n in 1 2 3; do on "$n" logs --no-color --tail 40 || true; done
  fi
  if [ -z "${KEEP:-}" ]; then
    for n in 1 2 3; do on "$n" down --volumes >/dev/null 2>&1 || true; done
    docker rm --force kiflet-check-pebble >/dev/null 2>&1 || true
    docker network rm kiflet-check-acme >/dev/null 2>&1 || true
    rm -rf "$CHECK_DIR"
  fi
  exit "$status"
}
trap cleanup EXIT
fail() { echo "machines-check: $*" >&2; exit 1; }

# What each machine's .env has beside staging's. The providers are the
# app's own stand-ins: there is no sandbox here.
both="DOMAIN=kiflet.test
SANDBOX_URL=
SMS_PROVIDER=mock
MAIL_PROVIDER=mock
PAYMENT_PROVIDER=none
WAL_ARCHIVE=off"
cat >"$CHECK_DIR/3.env" <<EOF
$both
PRIVATE_ADDRESS=$CHECK_NET.3.1
COMPOSE_PROFILES=garage,rabbitmq,redis
EOF
for n in 1 2; do
  cat >"$CHECK_DIR/$n.env" <<EOF
$both
PRIVATE_ADDRESS=$CHECK_NET.$n.1
PEER_ADDRESS=$CHECK_NET.$((3 - n)).1
COMPOSE_PROFILES=workers
APP_SECRET=machines-check-app-secret-of-both-machines
DB_ADDR=$CHECK_NET.3.1:6432
DB_DIRECT_ADDR=$CHECK_NET.3.1:5432
REDIS_URL=redis://:staging-redis-password@$CHECK_NET.3.1:6379/0
RABBITMQ_URL=amqp://kiflet:staging-rabbitmq-password@$CHECK_NET.3.1:5672/
S3_ENDPOINT=http://$CHECK_NET.3.1:3900
GARAGE_ADDR=$CHECK_NET.3.1:3900
ACME_CA=https://pebble:14000/dir
EOF
done

# A machine without the secret they share must not start.
if (sed -i 's/^APP_SECRET=/NOT_SET=/' "$CHECK_DIR/2.env"; on 2 config --quiet) 2>/dev/null; then
  fail "an app machine starts without APP_SECRET"
fi
sed -i 's/^NOT_SET=/APP_SECRET=/' "$CHECK_DIR/2.env"

docker network create --subnet "$CHECK_NET.9.0/24" --gateway "$CHECK_NET.9.1" kiflet-check-acme >/dev/null
docker run --detach --name kiflet-check-pebble --network kiflet-check-acme \
  --publish "$CHECK_NET.9.1:14000:14000" --publish "$CHECK_NET.9.1:15000:15000" \
  --add-host "kiflet.test:$CHECK_NET.1.1" --add-host "files.kiflet.test:$CHECK_NET.1.1" \
  --env PEBBLE_VA_NOSLEEP=1 \
  --volume "$PWD/deployments/machines/check/pebble.json:/test/config/pebble-config.json:ro" \
  "$image" >/dev/null
# What signed Pebble's own certificate, for Caddy to trust.
docker cp --quiet kiflet-check-pebble:/test/certs/pebble.minica.pem "$CHECK_DIR/ca.pem"
chmod 755 "$CHECK_DIR"
chmod 644 "$CHECK_DIR/ca.pem"

on 3 up --detach --wait
say "the data machine is up"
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

# A phone's photos go through either machine to the data machine's Garage,
# which refuses this one's signature in words of its own.
for n in 1 2; do
  curl -sS --max-time 10 --cacert "$CHECK_DIR/root.pem" --resolve "files.kiflet.test:443:$CHECK_NET.$n.1" \
    "https://files.kiflet.test/kiflet/photo?X-Amz-Signature=wrong" | grep -q '<Error>' ||
    fail "machine $n doesn't lead to Garage"
done
say "both machines lead to Garage"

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
say "machines-check: passed"
