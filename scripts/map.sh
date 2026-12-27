#!/usr/bin/env bash
# Fetches the map of Ethiopia and Djibouti, to the street, for the `tiles`
# service (docs/deploy.md, "The map"): from Protomaps' newest daily build of
# OpenStreetMap, only the part inside BOUNDS, about 700 MB. Run it once
# before the service is started, and monthly for a newer map.
#
#   scripts/map.sh             # the newest build
#   scripts/map.sh 20261227    # the one of that day (they keep about a week)
#
# The map in use is replaced only by a whole one, in one step, and the
# service reads the new one without a restart. It goes to deployments/map
# (MAP_DIR).
set -euo pipefail

cd "$(dirname "$0")/.."
if [ $# -gt 1 ]; then
  echo "usage: $0 [<yyyymmdd>]" >&2
  exit 2
fi
# shellcheck source=scripts/stack.sh
. scripts/stack.sh

BUILDS=https://build.protomaps.com
# West, south, east, north: Ethiopia, Djibouti and the roads between.
BOUNDS=32.9,3.3,48.1,15.0
ZOOM=15

MAP_DIR="${MAP_DIR:-deployments/map}"
mkdir -p "$MAP_DIR"
MAP_DIR="$(cd "$MAP_DIR" && pwd)"

exec 9>"$MAP_DIR/.lock"
flock -n 9 || { echo "The map is already being fetched." >&2; exit 1; }

there() { curl -fsI --max-time 20 -o /dev/null "$BUILDS/$1.pmtiles"; }
build="${1:-}"
if [ -z "$build" ]; then
  for ago in 0 1 2 3 4 5 6; do
    day="$(date -u -d "$ago days ago" +%Y%m%d)"
    if there "$day"; then build="$day" && break; fi
  done
  [ -n "$build" ] || { echo "$BUILDS has no build of the last week." >&2; exit 1; }
elif ! there "$build"; then
  echo "$BUILDS has no build of $build." >&2
  exit 1
fi

# pmtiles <command>…: the service's own image, as whoever runs this.
pmtiles() {
  compose --progress quiet run --rm --no-deps -T --user "$(id -u):$(id -g)" -v "$MAP_DIR:/new" tiles "$@"
}
trap 'rm -f "$MAP_DIR/next.pmtiles"' EXIT

echo "Fetching the map of $build."
pmtiles --quiet extract "$BUILDS/$build.pmtiles" /new/next.pmtiles --bbox="$BOUNDS" --maxzoom="$ZOOM"
pmtiles --quiet verify /new/next.pmtiles

size() { stat -c %s "$1" 2>/dev/null || echo 0; }
new="$(size "$MAP_DIR/next.pmtiles")"
old="$(size "$MAP_DIR/kiflet.pmtiles")"
if [ "$new" -lt $((old / 2)) ]; then
  echo "The map of $build is $((new / 1000000)) MB, less than half of the one in use. Kept the old one." >&2
  exit 1
fi
chmod 644 "$MAP_DIR/next.pmtiles"
mv "$MAP_DIR/next.pmtiles" "$MAP_DIR/kiflet.pmtiles"
echo "The map is of $build, $((new / 1000000)) MB."
