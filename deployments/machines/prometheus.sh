#!/bin/sh
# Prometheus on one of several machines (app.yml, data.yml). Each reads what
# runs beside it. The one with MONITOR_MACHINES, the private addresses of the
# others with spaces between them, reads all of theirs too
# (docs/deploy.md, "Watching every machine").
set -eu
for machine in ${MONITOR_MACHINES:-}; do
	echo "- targets: ['$machine:9090']"
done >/prometheus/machines.yml
exec /bin/prometheus --config.file=/etc/prometheus/prometheus.yml --storage.tsdb.path=/prometheus
