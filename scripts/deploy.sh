#!/usr/bin/env bash
# Deploys the release .env names (KIFLET_TAG, and WEB_TAG for the web app)
# with nobody noticing: the migrations once, then one instance at a time.
# Each instance's replacement starts beside it and must be healthy before
# the old one is told to stop, which finishes what it has in hand.
#
#   scripts/deploy.sh
#
# To go back, put the last release's tag in .env and run it again: every
# migration works with the release before it (docs/deploy.md, "Deploys").
#
# A release that doesn't start is taken away again and the old one carries
# on; the script then fails. The database, the queue and the other
# services are left alone: `docker compose … up -d` is for those.
# COMPOSE_FILE and ENV_FILE choose the stack, as for backup.sh.
set -euo pipefail

cd "$(dirname "$0")/.."
export COMPOSE_FILE="${COMPOSE_FILE:-deployments/docker-compose.prod.yml}"
ENV_FILE="${ENV_FILE:-.env}"
# How long a new instance may take to be healthy, and how long Caddy may
# take to find it before the old one goes: it looks every 5 seconds, and
# leaves an address that refused it alone for 5 (deployments/Caddyfile).
HEALTHY_WITHIN="${HEALTHY_WITHIN:-120}"
SETTLE="${SETTLE:-7}"
compose() { docker compose --env-file "$ENV_FILE" --progress quiet "$@"; }
say() { echo "$(date +%H:%M:%S) $*"; }
running() { compose ps --quiet --status running "$1" | sort; }

services="$(compose config --services)"
deployed=()
for s in worker app web; do
  if grep -qx "$s" <<<"$services"; then deployed+=("$s"); fi
done

# The images first: nothing changes if one can't be had. The app and the
# workers are one image.
had=""
for s in "${deployed[@]}"; do
  if [ "$s" = web ]; then name=web; else name=backend; fi
  # A service's own image is listed with those of what it depends on.
  images="$(compose config --images "$s")"
  image="$(grep -m 1 "/$name:" <<<"$images")"
  if [ "$image" = "$had" ]; then continue; fi
  had="$image"
  case "$image" in
    *:local) say "building $image from this checkout"; compose build --quiet "$s" ;;
    *) say "fetching $image"; compose pull --quiet "$s" ;;
  esac
done

say "migrations"
compose run --rm --no-deps -T migrate

healthy() {
  local id=$1 state deadline=$((SECONDS + HEALTHY_WITHIN))
  while [ "$SECONDS" -lt "$deadline" ]; do
    state="$(docker inspect --format '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{else}}healthy{{end}}' "$id" 2>/dev/null || true)"
    case "$state" in
      "running healthy") return 0 ;;
      running*|created*) sleep 1 ;;
      *) return 1 ;; # it stopped, or keeps restarting
    esac
  done
  return 1
}

replace() {
  local s=$1 id new
  local -a old
  # What has stopped would be started again instead of a new one.
  compose rm --force "$s" >/dev/null 2>&1 || true
  mapfile -t old < <(running "$s")
  for id in "${old[@]}"; do
    local before
    before="$(running "$s")"
    compose up -d --no-deps --no-recreate --no-build --scale "$s=$((${#old[@]} + 1))" "$s"
    new="$(comm -13 <(echo "$before") <(compose ps --all --quiet "$s" | sort))"
    if [ -z "$new" ] || ! healthy "$new"; then
      say "$s: the new release isn't healthy. The old one carries on. Its last words:" >&2
      if [ -n "$new" ]; then
        docker logs --tail 30 "$new" >&2 || true
        docker rm --force "$new" >/dev/null
      fi
      exit 1
    fi
    sleep "$SETTLE"
    docker stop "$id" >/dev/null
    docker rm "$id" >/dev/null
    say "$s: replaced ${id:0:12} with ${new:0:12}"
  done
  # As many as .env asks for now: the first ones, on a first deploy.
  compose up -d --no-deps --no-recreate --no-build --wait "$s"
}

# The workers first: they understand what the old release's web processes
# queue, while old workers may not know what the new one's do. The web app
# last, once the API it needs is there.
for s in "${deployed[@]}"; do replace "$s"; done
say "deployed"
