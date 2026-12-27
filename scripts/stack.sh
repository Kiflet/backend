# shellcheck shell=bash
# Which stack the other scripts here work on: read by them, from the
# repository's root, and not run on its own.
#
# deployments/docker-compose.prod.yml with .env, unless ENV_FILE names
# another file, or COMPOSE_FILE, in the environment or in that file, names
# other compose files: a machine that has only a part of Kiflet sets it in
# its .env (docs/deploy.md, "More than one machine").
ENV_FILE="${ENV_FILE:-.env}"

# setting <name>: its value in .env.
setting() {
  [ -f "$ENV_FILE" ] || return 0
  # As Compose reads it: what is quoted as it is, the rest up to a comment.
  sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1 |
    sed -E "s/^\"([^\"]*)\".*/\1/; t; s/^'([^']*)'.*/\1/; t; s/[[:space:]]+#.*//; s/[[:space:]]+\$//"
}

COMPOSE_FILE="${COMPOSE_FILE:-$(setting COMPOSE_FILE)}"
export COMPOSE_FILE="${COMPOSE_FILE:-deployments/docker-compose.prod.yml}"

compose() { docker compose --env-file "$ENV_FILE" "$@"; }

# here <service>…: those of them this machine has.
here() {
  local all s
  all="$(compose config --services)"
  for s in "$@"; do
    if grep -qx "$s" <<<"$all"; then echo "$s"; fi
  done
}
