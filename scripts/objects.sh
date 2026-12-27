# shellcheck shell=bash
# The app's bucket in a backup (pkg/filebackup says how): read by backup.sh,
# fetch-backup.sh, ship-wal.sh and restore.sh, and not run on its own.

# rclone in a container, with the backups at /backups, as their owner.
offsite() {
  COMPOSE_FILE="${BACKUP_COMPOSE_FILE:-deployments/docker-compose.backup.yml}" \
    docker compose --progress quiet --env-file /dev/null run --rm --no-deps -T \
    --user "$(id -u):$(id -g)" -v "$BACKUP_DIR:/backups" offsite "$@"
}

# The app's settings: its own, or this machine's when it runs on others.
app_env() {
  if [ -n "$(here app)" ]; then compose exec -T app printenv "$1" 2>/dev/null || true; else setting "$1"; fi
}

# store_settings: where the app's bucket is, for the calls of `store`.
store_settings() {
  STORE_S3_ENDPOINT="$(app_env S3_ENDPOINT)" STORE_S3_REGION="$(app_env S3_REGION)" STORE_S3_BUCKET="$(app_env S3_BUCKET)"
  STORE_S3_ACCESS_KEY="$(app_env S3_ACCESS_KEY)" STORE_S3_SECRET_KEY="$(app_env S3_SECRET_KEY)"
  STACK_NETWORK="$(compose config | sed -n 's/^name: //p')_default"
  KIFLET_TAG="${KIFLET_TAG:-$(setting KIFLET_TAG)}"
  export STORE_S3_ENDPOINT STORE_S3_REGION STORE_S3_BUCKET STORE_S3_ACCESS_KEY STORE_S3_SECRET_KEY STACK_NETWORK KIFLET_TAG
}

# store [-v <mount>]… <command>…: the app's image, reading and writing the
# app's bucket, as the backups' owner.
store() {
  local -a mounts=()
  while [ "$1" = -v ]; do
    mounts+=(-v "$2")
    shift 2
  done
  COMPOSE_FILE="${BACKUP_COMPOSE_FILE:-deployments/docker-compose.backup.yml}" \
    docker compose --progress quiet --env-file /dev/null run --rm --no-deps -T \
    --user "$(id -u):$(id -g)" "${mounts[@]}" objects "$@"
}
