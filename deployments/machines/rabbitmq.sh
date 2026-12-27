#!/bin/sh
# Starts RabbitMQ as one of three (store.yml): tells it where the other two
# are, by the names their nodes have.
#
# Not its own name, which must stay this container's: RabbitMQ registers
# itself there as it starts, before anything answers at the machine's address.
set -eu

here=""
for node in "rabbitmq $STORE_1" "rabbitmq2 $STORE_2" "rabbitmq3 $STORE_3"; do
  name="${node% *}" address="${node#* }"
  if [ "$name" = "$(hostname)" ]; then
    here="$address"
  else
    echo "$address $name" >>/etc/hosts
  fi
done
if [ "$here" != "$PRIVATE_ADDRESS" ]; then
  echo "kiflet: this machine is $PRIVATE_ADDRESS, and $(hostname) belongs to ${here:-none of STORE_1 to STORE_3}. Set RABBITMQ_NAME in .env to rabbitmq on STORE_1, rabbitmq2 on STORE_2, rabbitmq3 on STORE_3." >&2
  sleep 10 # or it would say so many times a second
  exit 1
fi
exec docker-entrypoint.sh "$@"
