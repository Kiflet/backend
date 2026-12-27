# Deploying Kiflet

One machine with Docker runs it: the app, PostGIS, and Caddy, which gets a
TLS certificate for `DOMAIN` and serves HTTP/2 and HTTP/3.

```bash
cp .env.example .env    # set DOMAIN, DB_PASSWORD, SMS_* and SMTP_* settings, BILLING_BANK_DETAILS, SUPPORT_*
docker compose -f deployments/docker-compose.prod.yml --env-file .env up -d --build --wait
```

In production the app refuses to start without an `https://` address (the
compose file sets `PUBLIC_URL` from `DOMAIN`), with a stand-in provider or
`SANDBOX_URL` unless `ALLOW_MOCK_PROVIDERS=true`, or with a provider whose
settings or key files are missing, and says which. The database password is
passed to the app on its own, not in a URL, so it may contain any character.
Provider keys, such as telebirr's key files, go in `deployments/secrets/`,
which the app sees at `/run/secrets` (see the README there). Signatures and
photos go to the `app-data` volume, or to Garage beside the app (below,
"Files in Garage"), or to another S3-compatible store with
`STORAGE_TYPE=s3`.

Each container has a read-only root filesystem where it can, no Linux
capabilities beyond what it needs and no privilege escalation, and its logs
rotate. When the app is stopped or replaced, it refuses new connections,
goes on answering for 5 seconds on those Caddy has open, closing each with
its answer, and then gives the requests in progress, and the text or email
being sent, 30 seconds to finish. Messages it hadn't started are left for
the next start to send at once.

`APP_REPLICAS=2` runs two instances of the app, so that one carries on
while the other restarts or is busy; staging runs two. Caddy finds them by
name and sends each client address to the same one, so the rate limits,
which each instance keeps in memory, still hold per address. An API key's
allowance is per instance, so a key used from several addresses may get up
to that many times 300 requests a minute. Live updates pass between the
instances through Postgres (`LISTEN`/`NOTIFY`), so a dashboard sees every
change whichever instance made it. Instances starting together take turns
at the migrations, and the background jobs take a Postgres advisory lock,
so they never run twice. Each instance holds up to 20 database
connections. `docker compose up -d` still replaces every instance at once;
`scripts/deploy.sh` (below) replaces them one at a time.

Add `--profile monitoring` for Prometheus and Grafana: set `METRICS_TOKEN`, and
put the same value in `deployments/prometheus/metrics_token`. Grafana listens
on `127.0.0.1:3000` (reach it over an SSH tunnel) and comes with a **Kiflet**
dashboard: requests, errors and response times by route, driver sync, texts
and emails sent and waiting, background jobs, and memory. `/metrics` labels
requests by route pattern (`/app/shipments/{id}`), never by company or ID.

The maps' satellite view uses Esri World Imagery, which needs an ArcGIS
licence for commercial use. Point `MAP_SATELLITE_URL` at your own imagery
provider, or set it to `off`. The driver app's map is drawn in the
MapLibre styles `MAP_STYLE_URL` (day) and `MAP_STYLE_DARK_URL` (night)
name; until the platform serves its own tiles they are unset, and the app
shows distance and direction only.

Point your SMS provider's webhooks at `https://DOMAIN/api/callbacks/sms/inbound`
(texts from phones) and `https://DOMAIN/api/callbacks/sms/status` (delivery
reports), with `SMS_INBOUND_SECRET` in an `X-Webhook-Secret` header or a
`secret` parameter.

Health checks: `/healthz` (process up) and `/readyz` (database reachable).

## Deploys

A new release reaches a running server without anyone noticing:

```bash
git pull                  # the compose file and Caddy's settings
# In .env: KIFLET_TAG=sha-1234567, and WEB_TAG if the web app is on.
scripts/deploy.sh
```

`KIFLET_TAG` names an image CI built and tested: `sha-` and the first seven
characters of a commit on `main`, or a release (`v0.10.0`). They are
private, so sign Docker in to `ghcr.io` once, with a token that may read
the organization's packages. Without `KIFLET_TAG`, the script builds the
image from this checkout.

`deploy.sh` fetches the images, applies the migrations once, and then
replaces the workers, the app and the web app, one instance at a time: the
new one starts beside the old, must be healthy within two minutes
(`HEALTHY_WITHIN`), and Caddy has found it (`SETTLE`, 7 seconds) before the
old one is told to stop. With `APP_REPLICAS=1` two run for that moment, so
leave the memory for it. It takes about 20 seconds an instance.

- **A release that doesn't start** is taken away again and the old one
  carries on; the script prints its last words and fails. What was
  replaced before it stays replaced.
- **To go back**, put the last tag in `.env` and run it again. Every
  migration works with the version before it (`docs/migration.md`), so
  there is nothing to undo in the database for one release back.
- **On more than one machine** (below), run it on each app machine in
  turn. Only the first finds migrations to apply.

It leaves the database, the queue, the files and Caddy alone. After a
change to those, and for the first start, use `docker compose … up -d
--wait`, which replaces everything that changed at once.
`TestDeployLeavesNoGap` runs it on staging while clients keep sending
requests, and none may fail.

## Backups

```bash
scripts/backup.sh
scripts/fetch-backup.sh [<time>]
scripts/restore.sh <kiflet_….dump[.age]> [<kiflet_…_files.tar.gz[.age]> [<kiflet_…_objects.list.gz[.age]>]]
```

`backup.sh` writes three files to `/var/backups/kiflet` (`BACKUP_DIR`),
readable by their owner only:

- the database (`pg_dump`);
- the app's volume: photos and signatures kept on disk, and the app secret
  that sessions and codes depend on;
- the machine's settings: `.env`, `backup.env` and `deployments/secrets/`.

It deletes those older than two weeks (`KEEP_DAYS`). Run it nightly:

```
MAILTO=you@example.et
15 2 * * *  cd /srv/kiflet && { scripts/backup.sh >>/var/log/kiflet-backup.log 2>&1 || tail -n 20 /var/log/kiflet-backup.log; }
```

It exits with an error when any step fails, the copy off the machine
included. Cron emails `MAILTO` only what a job prints, so the line above
prints the end of the log when it fails.

With `STORAGE_TYPE=s3` the app's bucket is backed up too: Garage keeps no
versions, so this is the only copy of a file deleted by mistake. Each file
is stored once, in `objects/`, and every backup is a list of the files there
were that night (`kiflet_<time>_objects.list.gz`). So a night copies only
that day's new files, and the first one all of them. A file that the app has
deleted stays for as long as a backup lists it, and is then deleted from the
backups too: `objects-gone.txt` says since when it is gone. The files are
called by a digest, so their names say nothing about whose they are.

If some files can't be copied, the backup is made without them, and
`backup.sh` fails and says which.

Once everything is done, the copy off the machine included, `backup.sh`
records it in the database, and with the monitoring profile an alert is
emailed when the last one is more than 28 hours old, or none was ever made.

### Off the machine, encrypted

A backup on the machine it protects is lost with it. With `backup.env`,
each backup is encrypted with [age](https://age-encryption.org) as it is
written and copied to an S3-compatible bucket:

1. Install age on the server: `apt install age`.
2. On your own computer, not the server, make a key pair with
   `age-keygen -o kiflet-backup.key`. It prints the public key (`age1…`).
   Keep the private key where a lost server can't take it: in a password
   manager, and on a USB stick in a safe. Make a second pair for a second
   person, so that one lost key loses nothing.
3. Make a private bucket with a provider other than the server's (Backblaze
   B2, Cloudflare R2, Wasabi and AWS all work), with versioning or object
   lock if it offers them, and keys that can list, read and write it.
4. Copy `backup.env.example` to `backup.env`, beside `.env`, and fill in the
   public keys, the bucket and its keys. It is kept out of `.env` so the app
   never sees them.

Nothing leaves the machine unencrypted: with a bucket and no key,
`backup.sh` stops before it starts. The server holds only the public keys,
so neither the bucket's provider nor anyone with the bucket's keys can read
a backup. Without a private key nobody can, you included: keep the keys as
carefully as the data. The bucket keeps backups 90 days
(`BACKUP_S3_KEEP_DAYS`; 0 leaves it to the bucket's own rules, which must
expire only what is named `kiflet_*` and never `objects/`: those files are
as old as their photos, and every backup needs them). The copying is rclone
in a container (`deployments/docker-compose.backup.yml`), so the server
needs only Docker and age.

The app's files go to the bucket and stay nowhere else, so the bucket holds
their one copy outside Garage. That makes its versioning or object lock worth
having. After a change of keys, the next backup stores every file again, for
the new keys: keep the old private keys until the backups made for them have
expired. After a year at the planned size (`docs/architecture.md`, section
15), a night sends some 6 GB of new files and a list of about 0.7 GB.

### Restoring

`restore.sh` asks for the stack's name, then stops the app, replaces the
database (and the files, if given) with the backup's, and starts it again.
An encrypted backup needs `AGE_IDENTITY`, the private key's file. All of it
is decrypted first, so the wrong key or a damaged copy changes nothing.

Give it the list of the app's files too (`_objects.list.gz.age`), and it
makes the app's bucket what it was that night: it puts back what is missing
or different, and deletes what was added since. It needs only the files it
puts back, so where the bucket is whole, a backup from this machine restores
without fetching anything. Otherwise `fetch-backup.sh` brings the files, all
of them, into `/var/backups/kiflet/objects`: that takes as much disk as they
do in Garage.

On a new machine, the old one gone:

1. Install Docker and age, clone the repository at the release that was
   running (or a newer one: the app brings an older database up to date),
   and copy a private key onto the machine.
2. Write `backup.env` with the bucket's settings, and fetch the newest
   backup with `scripts/fetch-backup.sh`. `scripts/fetch-backup.sh
   20261104_021500` fetches an older one. It doesn't need `.env`, which is
   in the backup.
3. Unpack the settings into the checkout:
   `age -d -i kiflet-backup.key /var/backups/kiflet/kiflet_<time>_settings.tar.gz.age | tar -xzf -`
4. Start the stack with the `docker compose` command at the top of this
   page, then restore:
   `AGE_IDENTITY=kiflet-backup.key scripts/restore.sh` with the `.dump.age`,
   `_files.tar.gz.age` and `_objects.list.gz.age` files, as `fetch-backup.sh`
   printed it.
5. Point the domain at the new machine, and delete the private key from it.
   The next backup clears `/var/backups/kiflet/objects`, once it has seen
   that the bucket has each file.

### To the minute

A nightly backup loses the day's work since. With `WAL_ARCHIVE=on` in
`.env`, Postgres keeps every change as it is made (its WAL), so the database
can be restored to any moment: just before a mistake, or to the last few
minutes before the machine was lost.

1. Set `WAL_ARCHIVE=on` and run `docker compose up -d` (the database
   restarts). Postgres writes each closed segment of WAL, compressed, to the
   `wal-archive` volume, at least every five minutes while there are
   changes (`WAL_ARCHIVE_TIMEOUT`, in seconds).
2. `backup.sh` now also writes `kiflet_<time>_base.tar.gz`: the database's
   files as they are, which the WAL brings forward.
3. Ship the WAL every five minutes:

   ```
   */5 * * * *  cd /srv/kiflet && { scripts/ship-wal.sh >>/var/log/kiflet-wal.log 2>&1 || tail -n 20 /var/log/kiflet-wal.log; }
   ```

   It encrypts each file to the same keys, keeps it in
   `/var/backups/kiflet/wal`, copies it to the bucket under `wal/`, and
   only then removes it from the volume. WAL is kept two weeks, here
   (`KEEP_DAYS`) and in the bucket (`BACKUP_WAL_KEEP_DAYS`): that is how
   far back a restore to the minute reaches. Before that, the nightly
   dumps remain.

If shipping stops, the WAL piles up in the volume and fills the disk.
Grafana's disk alert measures the app's volume, which is on the same disk
as the others in Docker's usual set-up, and cron emails `MAILTO` when
`ship-wal.sh` fails.

To restore, pick the newest base backup from before the moment, and a time
with its offset:

```bash
AGE_IDENTITY=kiflet-backup.key scripts/restore-pitr.sh \
  /var/backups/kiflet/kiflet_20261117_021500_base.tar.gz.age '2026-11-17 14:04:00+03'
```

It decrypts what it needs first, asks for the stack's name, stops the app,
replaces the database with the base backup, and replays the WAL (from
`/var/backups/kiflet/wal` and whatever the volume holds not yet shipped) up
to that moment. Without a time it replays all there is. The app's files
aren't touched. Afterwards the database is on a new timeline: run
`backup.sh` at once, so the next restore has a base. On a new machine,
`fetch-backup.sh <time>` brings back the base backup and the bucket's WAL
along with the rest.

### The drill

A backup nobody has restored may not restore. Once a quarter, and whenever
`backup.env` changes, follow the steps above on a spare machine, with a
private key from where it is kept, and check that the newest data is there.
`make test-e2e` runs the same round trip on staging for every change: an
encrypted backup copied to a bucket, the copies on the machine lost, and
the backup fetched and restored, the app's files with it, and a restore to a moment between two
sign-ups from a base backup and WAL fetched from the bucket.

## Files in Garage

[Garage](https://garagehq.deuxfleurs.fr/) is the store for signatures,
photos and documents (`docs/architecture.md`, section 5). It runs beside
the app as one node, with the `garage` profile:

1. In `.env`, the block under "Files" in `.env.example`:
   `COMPOSE_PROFILES=garage`, two secrets for Garage, and the app's `S3_*`
   settings with a key in Garage's format (`GK` and 24 hexadecimal
   characters; a secret of 64).
2. `docker compose … up -d --wait`. Garage starts, then `garage-setup`
   (`kiflet setup-storage`) makes its layout, imports the app's key, makes
   the bucket, allows `PUBLIC_URL` to use presigned URLs, and has
   unfinished uploads cleaned up after a day. It runs at every deploy and
   changes only what is missing; the app starts once it has finished.
3. A DNS record for `files.DOMAIN`, to this machine, beside `DOMAIN`'s.
   The driver app puts its photos and signatures straight into storage, at
   addresses the app signs for `https://files.DOMAIN`, and Caddy passes
   those, and only those, to Garage. Without the record the office works
   and every delivery sent from a phone waits for its photos. For another
   name, change the site in `deployments/Caddyfile` and set
   `S3_PUBLIC_ENDPOINT` to its address. The app refuses to start with one
   that phones can't reach.

To check it, `curl -i https://files.DOMAIN/` answers 404 from Caddy, with a
valid certificate; `TestDelivery` in `tests/e2e` uploads through it on
staging.

Garage keeps one copy of each file on this machine, and no older versions:
the backups (above) hold the bucket, and take it off the machine. Its
admin API, on port 3903, is reachable only from the compose network; with
the monitoring profile, Prometheus reads its figures there with
`METRICS_TOKEN`.

A machine that kept its files in the `app-data` volume moves them across
before the app is switched, with the app stopped so nothing is written
meanwhile: stop the app, start `garage` and `garage-setup` with the new
`.env`, copy the volume's `uploads` folder into the bucket with rclone
(`rclone copy --checksum`, from a container on the stack's network with
the volume mounted read-only and the app's keys), then start everything.
The keys are the same in both, so the files are found where they were.
The files stay in the volume, which is the way back (`STORAGE_TYPE=local`
again); remove them once Garage has run for a month.

## RabbitMQ

[RabbitMQ](https://www.rabbitmq.com/) (`docs/architecture.md`, section 6)
runs beside the app with the `rabbitmq` profile. With it:

- GPS fixes from phones wait in the `tracking.ingest` queue for the
  tracking workers instead of being written while the phone waits. A
  phone is told its fixes are stored once RabbitMQ holds them on disk.
- Live updates cross instances on RabbitMQ instead of Postgres's
  `NOTIFY`.
- Every event in a shipment's history is written to `event_outbox` with
  the change, and published to the `kiflet.events` exchange once it
  commits, for the consumers to come.
- The timed jobs are named on `jobs.scheduled` by the leading scheduler
  and run by the workers, each job on whichever worker takes it, so a long
  retention run doesn't hold up the alert checks. A job not taken before
  its next turn is dropped rather than run twice in a row.
- Texts, email and webhooks reach the workers through `notify.code`
  (codes and passwords, which someone is waiting for), `notify.sms`,
  `notify.email` and `webhook.deliver`. Each is still written to its
  table first, which keeps its record, its lease and its retry schedule:
  a message names the rows to send, and a worker claims them by ID, so a
  message seen twice sends nothing twice. Each worker's sweeper publishes
  what is due whenever a queue is empty: retries whose time has come, and
  anything whose message was lost. A worker sends four codes and four
  other texts at a time, which caps how hard it presses on the SMS
  gateway.

To turn it on, in `.env`:

1. `COMPOSE_PROFILES=rabbitmq` (`garage,rabbitmq` with Garage).
2. `RABBITMQ_PASSWORD`, letters and digits only (`openssl rand -hex 24`),
   and `RABBITMQ_URL=amqp://kiflet:<the password>@rabbitmq:5672/`.
3. `docker compose … up -d --wait`.

Each part can be switched back to the old way on its own, with
`WORKER_TRACKING`, `WORKER_LIVE`, `WORKER_SMS`, `WORKER_MAIL`,
`WORKER_WEBHOOKS` or `WORKER_JOBS` set to `inprocess`. Without
`RABBITMQ_URL` the app works as it did, and if RabbitMQ can't take a
phone's fixes, the app writes them itself, so a phone never waits on it.

A message whose handler keeps failing is tried again after a delay, and
after its last attempt it is parked in its queue's `.dead` queue (for
example, `tracking.ingest.dead`) and logged. With the monitoring profile,
`kiflet_broker_consumed_total{result="parked"}` counts them, and
`kiflet_event_outbox_oldest_seconds` shows how far the outbox lags, and
RabbitMQ's own figures (queue depths, consumers) are scraped from it.

### Parked messages

An alert is emailed as soon as a message is parked. The worker's log says
why (`message parked after its last attempt`, with the error). Positions
parked in `tracking.ingest.dead` are missing from the map and the history
until they are put back. Once the cause is fixed:

```bash
docker compose -f deployments/docker-compose.prod.yml exec app kiflet parked
docker compose -f deployments/docker-compose.prod.yml exec app kiflet parked retry tracking.ingest
```

The first counts them, by queue. The second puts one queue's back, each
with all its attempts again. It is safe to repeat: every handler ignores
what it has already done.

RabbitMQ keeps its queues in the `rabbitmq-data` volume. The backups
leave it out: what is in it is either in the database already or on its
way there.

## The web app

[Kiflet/web](https://github.com/Kiflet/web) has every page of the dashboard, the
operator's pages, tracking, confirming and the front page. It runs beside the app
with the `web` profile, and people keep getting the app's own pages until
`WEB_PAGES` is on. In `.env`:

1. Sign Docker in to `ghcr.io` with a token that may read the organization's
   packages: the image is private.
2. Add `web` to `COMPOSE_PROFILES`, and set `WEB_TAG` to the commit of Kiflet/web's
   `main` to run (its CI publishes `ghcr.io/kiflet/web:<commit>`).
3. `docker compose … up -d --wait`. Nothing changes for anyone yet.
4. `WEB_PAGES=on`, and `up -d` again: Caddy sends the pages named in
   `deployments/Caddyfile` to it. The API, the live sockets, the driver app and the
   providers' callbacks stay the app's.

`WEB_PAGES=off` and `up -d` take it back at once: the session is the same cookie for
both, so nobody signs in again either way. A page left open keeps working, since the
app still answers what its own pages ask for (`/app/live`, `/app/api/*`), but a form
sent from an old page to an address that has moved is refused, so turn it on when few
people are working.

Before it is on in production: the platform's own map is on (below), since
OpenStreetMap's own servers may not be used there, the pages have been walked through on staging
(Kiflet/web's `docs/migration.md`, section 9), and with more than one instance of the
app, Redis counts the limits, since the web app's calls reach any of them.

Staging starts it the same way, with the profiles it has:

```bash
COMPOSE_PROFILES="$(sed -n 's/^COMPOSE_PROFILES=//p' deployments/staging/staging.env),web" \
  WEB_TAG=<commit> WEB_PAGES=on make staging-up
```

The end-to-end tests still use the app's own pages, so they run with it off.

## The map

The web app can draw the platform's own map instead of asking OpenStreetMap's
servers, which are not for production apps. It is one file of about 700 MB,
Ethiopia and Djibouti to the street, served beside the app with the `tiles`
profile at `https://DOMAIN/tiles/`: the same address as the pages, so it needs
no DNS record and no certificate of its own.

1. `scripts/map.sh` fetches it from [Protomaps](https://docs.protomaps.com/basemaps/downloads)'
   newest daily build of OpenStreetMap into `deployments/map/`. It needs about
   1.5 GB free, for the old map and the new one together.
2. Add `tiles` to `COMPOSE_PROFILES`, and `MAP_TILES=on` in `.env`.
3. `docker compose … up -d --wait`.

New roads arrive when it is fetched again. Monthly, from cron:

```
0 1 5 * *  cd /opt/kiflet && scripts/map.sh >/dev/null
```

It replaces the map only with a whole one that it has checked, while the
service runs; if anything fails it keeps the old one, and says so. Browsers
keep a piece for a day. The backups leave the map out, since it can be fetched
again. With two app machines, each has its own: do this on both.

`MAP_TILES=off` and `up -d` go back to `MAP_TILE_URL`. The app's own pages and
the driver PWA use that one either way: they can't draw this kind of map.

## Traces

A trace shows where the time of one request went: each query, each message, the
worker that took it up and the provider it called, on one line of time. With the
`traces` profile a collector takes them from the web app, the app and the
workers, and Tempo keeps them for a week, for Grafana to show. In `.env`:

1. Add `traces` to `COMPOSE_PROFILES`, beside `monitoring`.
2. `OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318`.
3. `docker compose … up -d --wait`.

In Grafana, under Explore, choose Tempo. The log's line of a request has its `trace_id`
to paste there, and a query finds traces by what they were:

```
{ name = "POST /api/v1/driver/sync" && duration > 500ms }
{ name = "call telebirr" && status = error }
```

The collector keeps every trace that failed or took more than a second, and one
in twenty of the rest to compare them with (`TRACES_KEEP_PERCENT=5`). A trace is
judged ten seconds after it began. A span says what kind of work it was: a
route, a query's name, a queue. It never says whose, and has no phone number,
address or error message: those are in the log.

With more than one machine, the machine that watches the others has the `traces`
profile, and every other names it:
`OTEL_EXPORTER_OTLP_ENDPOINT=http://10.0.0.6:4318`. Port 4318 has no password and
is on the private address only. While the collector is away nothing waits for it:
the traces of that time are lost, and the log says so.

With 12,000 trucks on the road, tracing every request takes a fifth of a core
more of the app's (1.1 instead of 0.9), about 5 ms of the overview's 40, and 2%
of a core and 140 MB for the collector. Should that be too much,
`OTEL_TRACES_SAMPLER=parentbased_traceidratio` and `OTEL_TRACES_SAMPLER_ARG=0.1`
begin one trace in ten, and then only one failure in ten is kept.

## Separate processes

By default each instance of the app does everything. The same program can
run only some of it, `kiflet serve --roles=…` (or `ROLES`):

- `web`: the pages, the APIs, and live updates to the dashboards open on it
- `worker`: texts, email and webhooks, and GPS fixes from RabbitMQ
- `scheduler`: the timed jobs. Without RabbitMQ one scheduler runs them
  all at a time; with it, one scheduler (holding a lock) names each job
  on `jobs.scheduled` as it falls due and the workers run them
  (`WORKER_JOBS`)
- `relay`: publishing the event outbox to RabbitMQ (one leads)

To give the background work processes of its own, so that a burst of
texts or positions doesn't slow the pages and the pages can be scaled on
their own, add `workers` to `COMPOSE_PROFILES` and set `APP_ROLES=web`
(and `WORKER_REPLICAS`, 1 by default). The `worker` service runs
`--roles=worker,scheduler,relay`. Set both or neither: web processes alone
queue texts that nothing sends. Work a web process queues wakes the
workers through Postgres at once; missed, they find it within seconds.
A process without the web role answers only `/healthz`, `/readyz` and
`/metrics`. Staging runs this way.

## Redis

Redis (`docs/architecture.md`, section 7) runs beside the app with the
`redis` profile. It holds the request limits (sign-in, codes,
lookups, each API key), counted for all the instances together rather
than by each one. In `.env`:

1. Add `redis` to `COMPOSE_PROFILES` (`garage,rabbitmq,redis`).
2. `REDIS_PASSWORD`, letters and digits only (`openssl rand -hex 24`), and
   `REDIS_URL=redis://:<the password>@redis:6379/0`.
3. `docker compose … up -d --wait`.

Nothing in it needs keeping: lost, the limits start counting again. If
Redis doesn't answer within 100 ms, each instance counts on its own until
it does, which `kiflet_limits_local` shows. Redis logs a warning at start
about the host's memory overcommit setting; its file is only a
convenience here, so the warning can be left.

## The driver app's versions

`DRIVER_APP_RECOMMENDED` has the app suggest an update, and
`DRIVER_APP_MINIMUM` has the server refuse anything older with `426`: the
driver sees the update screen, and nothing on the phone is lost. Each is a
version for every platform (`1.4.0`) or one for each
(`android=1.4.0,ios=1.5.0`), in `.env`; unset, any version goes. Raise the
minimum only once the newer version can be had from both places the update
screen leads to, and never past one that may have to be taken back. The
driver's page shows which version each phone has.

## Database connections

Each process opens at most `DB_MAX_CONNS` connections (20 by default), and
Postgres accepts 200 (`POSTGRES_MAX_CONNECTIONS`), a few of them kept for
its administrator. Every process has its own: `APP_REPLICAS` plus
`WORKER_REPLICAS`, times `DB_MAX_CONNS`, stays under 150, which leaves room
for a deploy, when old and new run together, and for the backups. An alert
is emailed at 80%, and when one process has all of its own in use for five
minutes: that is more often a slow query than too few connections.

Postgres's memory is set for a machine of 4 GB or more that it shares with
the app: `POSTGRES_SHARED_BUFFERS=512MB` and `POSTGRES_CACHE_SIZE=1536MB`
(what it may count on the system to cache). On a machine of its own, give
them a quarter and three quarters of its memory. All of these go in `.env`,
and the first `docker compose … up -d` after a change restarts Postgres.

## PgBouncer

Past seven or so processes, their own connections no longer fit in what
Postgres accepts. PgBouncer stands between: every process's queries share
`PGBOUNCER_POOL_SIZE` connections (100 by default), each serving one
transaction and then whoever is next. In `.env`:

1. Add `pgbouncer` to `COMPOSE_PROFILES`.
2. `DB_ADDR=pgbouncer:6432`.
3. `docker compose … up -d --wait`.

`DB_MAX_CONNS` is then the most a process asks PgBouncer for, and it is
`PGBOUNCER_POOL_SIZE` that stays under 150. Without the two lines the app
goes back to Postgres itself, at the next `up -d`. Staging runs this way.

Some things last as long as their connection, and can't share one: the
locks that choose which scheduler and which relay leads, listening for live
updates and for work, and migrations. They go to Postgres itself, at
`DB_DIRECT_ADDR` (`postgres:5432` by default), four connections a process
at most. The app refuses an address that leads to a pooler there, because
the harm would be silent: a lock left behind on a shared connection stops
the timed jobs for good, or lets two processes lead.

While Postgres restarts, requests wait for it up to 30 seconds instead of
failing. To see who is waiting (`cl_waiting`) and what is in use:

```bash
docker compose … exec pgbouncer sh -c \
  'PGPASSWORD=$DB_PASSWORD psql -h 127.0.0.1 -p 6432 -U logistics pgbouncer -c "SHOW POOLS"'
```

## More than one machine

With the app on two machines, one can be lost, or restarted, and people
carry on through the other. What they share is on a third:

```mermaid
flowchart LR
  DNS["DNS: DOMAIN and files.DOMAIN,<br/>an address for each app machine"]
  subgraph A1["app machine 1"]
    C1["Caddy"] --> P1["app, web app"]
    W1["workers"]
  end
  subgraph A2["app machine 2"]
    C2["Caddy"] --> P2["app, web app"]
    W2["workers"]
  end
  subgraph D["data machine"]
    PB["PgBouncer :6432"] --> PG["Postgres :5432"]
    R["Redis :6379"]
    Q["RabbitMQ :5672"]
    G["Garage :3900"]
  end
  DNS --> C1 & C2
  C1 -- "8081-8084, 3001-3002" --> P2
  C2 -- "8081-8084, 3001-3002" --> P1
  P1 & W1 & P2 & W2 --> D
  C1 & C2 -- files --> G
```

Each Caddy sends a request to the least busy instance on either machine,
and asks each every two seconds whether it is up. The data machine is one:
while it is down, so is Kiflet. A fourth machine can keep a copy of the
database to switch to, and with it the files and the queues can be on three
(both below).

All are the same checkout, each with an `.env` that says which part it
is. They need a private network between them. What crosses it isn't
encrypted, so where the provider shares it with other customers, put
WireGuard under it. Only the app machines' ports 80 and 443 may be reached
from the internet. Docker opens a port past `ufw`, so it is
`PRIVATE_ADDRESS` that keeps the others off it: never a public address.

**The data machine's `.env`** has what one machine's has, and:

```bash
COMPOSE_FILE=deployments/docker-compose.prod.yml:deployments/machines/data.yml
PRIVATE_ADDRESS=10.0.0.5
COMPOSE_PROFILES=garage,rabbitmq,redis
STORAGE_TYPE=s3
S3_ENDPOINT=http://garage:3900      # the S3_* settings, for the backups
```

**Each app machine's `.env`** has the same settings as the other's, but for
the two addresses:

```bash
COMPOSE_FILE=deployments/docker-compose.prod.yml:deployments/machines/app.yml
PRIVATE_ADDRESS=10.0.0.3            # this machine
PEER_ADDRESS=10.0.0.4               # the other app machine
COMPOSE_PROFILES=workers            # and web
APP_ROLES=web
APP_SECRET=…                        # the same on both
DB_ADDR=10.0.0.5:6432
DB_DIRECT_ADDR=10.0.0.5:5432
REDIS_URL=redis://:<REDIS_PASSWORD>@10.0.0.5:6379/0
RABBITMQ_URL=amqp://kiflet:<RABBITMQ_PASSWORD>@10.0.0.5:5672/
GARAGE_ADDR=10.0.0.5:3900
```

A machine that lacks one of these doesn't start, and says which. **Coming
from one machine, `APP_SECRET` is what `/data/keys/app_secret` holds
there**: another would end every code and link already sent. Files kept on
that machine's disk go to Garage first ("Files in Garage").

1. Start the data machine: `docker compose --env-file .env up -d --wait`.
   With `COMPOSE_FILE` in `.env`, no `-f` is needed.
2. Start the first app machine the same way, with DNS naming only it.
3. Start the second. Its certificate needs a proof that Let's Encrypt asks
   the first machine for, which passes it on.
4. Add the second machine's address to both DNS names.

Browsers and phones try the other address when one doesn't answer.
`scripts/deploy.sh` runs on each app machine in turn, and `APP_REPLICAS` may
be up to 3 on each. Backups run on the data machine, whose settings archive
has no `APP_SECRET`: keep the app machines' `.env` with the private keys.
`restore.sh` and `restore-pitr.sh` run there too; the app machines are shut
out meanwhile and carry on by themselves.

`scripts/machines-check.sh` runs four on one computer and takes parts of
them away; CI runs it.

### Watching every machine

Each machine has a Prometheus that reads what runs beside it, and one of them
reads the others' and has Grafana. Choose one that isn't an app machine or the
data machine, so that it is still there to say they are gone: the copy's
machine, if there is one.

1. On every machine, set `METRICS_TOKEN` to the same value, and put it in
   `deployments/prometheus/metrics_token`.
2. On the others, add `metrics` to `COMPOSE_PROFILES`.
3. On the one that watches, add `monitoring` instead, with the `GRAFANA_*`
   settings, and name the others, with spaces between them:

   ```bash
   MONITOR_MACHINES=10.0.0.3 10.0.0.4 10.0.0.5
   ```

4. `docker compose --env-file .env up -d --wait` on each, the others first.

The dashboard adds up all machines, and an alert is sent when one hasn't
answered for five minutes. Port 9090 has no password and is on the private
address only; it tells how much is going on, never whose. Nothing watches the
machine that watches: to have two do it, give a second one `monitoring` and
`MONITOR_MACHINES` too. Both then send every alert.

## A copy of the database

A second database machine follows every change of the main one, usually
within a second, and becomes the main one with a command. It takes a person
to give it: two machines can't tell a lost one from a cut cable, and
switching for the wrong reason makes two main databases.

**To set it up**, on a machine like the data machine:

1. Its `.env` is the data machine's, with `PRIVATE_ADDRESS` its own,
   `DB_PEER` the data machine's address, `COMPOSE_PROFILES=` empty and
   `S3_ENDPOINT` the data machine's Garage (`http://10.0.0.5:3900`), or its
   own (`http://garage:3900`) once it has one (the next section).
2. On the data machine, add `DB_PEER=` with the new machine's address, and
   `docker compose --env-file .env up -d --wait`. Postgres restarts.
3. The same command on the new machine. It copies the database, which takes
   as long as reading it over the network, then follows it.
4. On each app machine, name both, and deploy:

   ```bash
   DB_ADDR=10.0.0.5:6432,10.0.0.6:6432
   DB_DIRECT_ADDR=10.0.0.5:5432,10.0.0.6:5432
   ```

5. Cron for `backup.sh` and `ship-wal.sh` on the new machine too. The backup
   does nothing while the machine has the copy.

`scripts/database.sh`, on either, says which has the main database and how
far behind the copy is. Alerts are sent when no copy follows, and when it is
over a minute behind.

**Reports and exports read the copy**, once the app machines name both, so
that a big one never slows dispatching. What they show may be some ten
seconds old. While the copy is away, or further behind than that, they read the
main database again, by themselves. `kiflet_database_copy_reads_total` says
which of the two answers.

**When the main database is lost**, on the machine with the copy:

```bash
scripts/database.sh switch
```

It refuses while the main one still answers, says when the copy's last
change is from, and asks. The app finds it by itself, within seconds.
Changes the main database had taken and not yet passed on, about the last
second's, are lost. Then run `backup.sh` there: an earlier base backup may
not reach past the switch. While Garage is away with the other machine, it
backs up the database, says that the files are missing, and fails.

**When the other machine is back**, its database notices it was replaced and
doesn't start. Make it the copy: `scripts/database.sh copy`, on it, deletes
its database and copies the main one.

**To work on the main machine**, stop its database first and nothing is
lost: `docker compose --env-file .env stop pgbouncer postgres`, then
`switch` on the other.

How two main databases are kept from happening:

- The app only uses a database that takes writes, and PgBouncer runs only
  beside the main one.
- One that was replaced doesn't start while the other answers. If both run,
  as when a cut network heals, the older stops taking writes within
  seconds. What it took since the switch isn't in the new one.
- A new copy that can't reach the main database waits. It never makes an
  empty database.

What it doesn't cover: RabbitMQ and Garage, unless they are on three
machines (the next section). With them on the data machine alone, photos and
signatures can't be stored or shown while it is gone, and work waiting in
RabbitMQ waits. After
`restore-pitr.sh` on the main database, make the copy again
(`scripts/database.sh copy`); after `restore.sh` it follows by itself. A copy
that was away for more than 4 GB of changes (`DB_WAL_KEEP`) has to be made
again too.

## Files and queues on three machines

Garage and RabbitMQ each work as long as two of three nodes do. So they go on
three of the four machines above: both database machines and one app machine.
Each file, and each message that waits, is then on all three, and any one can
be lost with none lost and none refused. Redis stays on the data machine
alone: without it, each instance of the app counts the request limits by
itself.

**To set it up**, on each of the three, in `.env`:

```bash
# After data.yml, or on the app machine after app.yml:
COMPOSE_FILE=deployments/docker-compose.prod.yml:deployments/machines/data.yml:deployments/machines/store.yml
STORE_1=10.0.0.5                    # the data machine, the same on all three
STORE_2=10.0.0.6                    # the copy's machine
STORE_3=10.0.0.3                    # the app machine
RABBITMQ_NAME=rabbitmq              # rabbitmq2 on STORE_2, rabbitmq3 on STORE_3
RABBITMQ_COOKIE=…                   # openssl rand -hex 24, the same on all three
```

`GARAGE_RPC_SECRET`, `GARAGE_ADMIN_TOKEN` and `RABBITMQ_PASSWORD` are the
data machine's on all three. The data machine keeps
`COMPOSE_PROFILES=garage,rabbitmq,redis`; the others don't need the first two.
Then, on **both** app machines, name all three, with spaces for Garage and
commas for RabbitMQ:

```bash
GARAGE_ADDR=10.0.0.5:3900 10.0.0.6:3900 10.0.0.3:3900
RABBITMQ_URL=amqp://kiflet:<password>@10.0.0.5:5672/,amqp://kiflet:<password>@10.0.0.6:5672/,amqp://kiflet:<password>@10.0.0.3:5672/
```

*New machines:* `docker compose --env-file .env up -d` on all three, within
five minutes of each other: the data machine waits for the others.

*Coming from one Garage and one RabbitMQ with something in them*, take a
backup first (`scripts/backup.sh`) and choose a quiet hour: files can't be
stored or shown from step 1 to step 4.

1. On the data machine, stop Garage and put aside its layout, which is for one
   copy. The files stay:

   ```bash
   docker compose --env-file .env stop garage
   docker run --rm -v kiflet_garage-meta:/meta alpine mv /meta/cluster_layout /meta/cluster_layout.one
   ```

2. Change its `.env`, and start both there. **Wait until RabbitMQ is up before
   the next step.** The others join what they find, and if they find nothing
   they start without it:

   ```bash
   docker compose --env-file .env up -d garage rabbitmq
   until docker compose --env-file .env exec rabbitmq rabbitmqctl -q await_startup; do sleep 2; done
   ```

3. Change the `.env` of the two others, and on each, at the same time:
   `docker compose --env-file .env up -d --wait garage rabbitmq`. It fails if
   the three RabbitMQs aren't one (below).
4. On the data machine, `docker compose --env-file .env up -d --wait`. Each
   queue gets its copies within a minute or two.
5. **Until they are copied, the older files are still on the data machine
   alone**, though Garage calls itself healthy. After a minute, look at each
   node's queue: they are on all three when it is at 0.

   ```bash
   docker compose --env-file .env exec garage /garage stats -a | grep 'resync queue'
   ```

6. Deploy both app machines with the new addresses.

**If the RabbitMQs aren't one**, `docker compose ps` calls them unhealthy, and
`rabbitmqctl cluster_status` lists fewer than three. Texts sent to one would
never reach a worker that listens to another. On each that isn't with the data
machine's, which loses what waits there:

```bash
for step in stop_app reset 'join_cluster rabbit@rabbitmq' start_app; do
  docker compose --env-file .env exec rabbitmq sh -c "rabbitmqctl $step"
done
```

**When one of the three is lost**, nothing needs doing: the app goes on with
the other two, and an alert says so. If the machine went silent rather than
stopped, files take five seconds or more each for up to half a minute. If it
comes back with its disk, it catches up by itself. If it is replaced, give the
new one the same address and `.env`, then:

- RabbitMQ: on another, `docker compose --env-file .env exec rabbitmq
  rabbitmqctl forget_cluster_node rabbit@<its RABBITMQ_NAME>`, and start the
  new one.
- Garage: start it, and give it the old one's place
  (`/garage layout assign <new id> --replace <old id> -z <zone> -c <size>`,
  then `/garage layout apply`; `/garage status` and `/garage layout show` have
  the values).

**With two of the three lost, neither works**: no photo can be stored, and what
goes through RabbitMQ is done without it or waits in the database. So take only one
machine down at a time, and wait until the three are together again:
`docker compose --env-file .env exec garage /garage status` lists three healthy
nodes.

Three copies aren't a backup. A file deleted by mistake is deleted on all
three, and comes back only from a backup ("Backups", above).

## Upgrading PostgreSQL

The compose file runs PostgreSQL 17 (PostGIS 3.6), with its data in the
`postgres17-data` volume. A machine that ran PostgreSQL 15 has its data in
`postgres-data`, which 17 can't open. It moves across as a dump: the app is
down for as long as the restore takes (minutes before the first customer).

1. While the old version still runs, before pulling the new compose file,
   take a backup: `scripts/backup.sh`. Its `.dump` is all that's needed.
2. Pull the new version and start only the database, which comes up empty
   on its new volume: `docker compose -f deployments/docker-compose.prod.yml
   --env-file .env up -d postgres`.
3. Restore the dump into it: `scripts/restore.sh
   /var/backups/kiflet/kiflet_<time>.dump` (with `AGE_IDENTITY` if it is
   encrypted). The files archive isn't needed: the app's volume is
   unchanged.
4. Start everything: `docker compose … up -d --wait`. The app applies the
   newer migrations on start.
5. With `WAL_ARCHIVE=on`, take a new base backup at once
   (`scripts/backup.sh`): base backups and WAL from PostgreSQL 15 can't
   bring a 17 database forward. Keep the old ones until their 90 days are
   out, for a restore onto a 15 server if one is ever needed.

The old volume stays until it is removed by hand (`docker volume rm
kiflet_postgres-data`), which is the way back: the old compose file and
image open it as it was at step 1. Remove it once the new version has run
for a week.

## Staging

Production's compose file and images, with `deployments/staging/compose.yml`
standing in for the outside world: the provider sandbox for Ethio telecom,
telebirr and CBE Birr (the app runs its real adapters, and the sandbox calls
back over HTTPS through Caddy), Mailpit for SMTP, and Caddy's own
certificate authority. Garage is production's, with a second bucket that
stands in for the backups' provider. Prometheus and Grafana are on.

```bash
make staging-up     # build, start, and copy Caddy's root certificate to tmp/staging-ca.crt
make test-e2e       # the end-to-end tests, against staging
make staging-down   # remove staging and its data
```

| | |
|---|---|
| The app | https://kiflet.localhost:8443 |
| The sandbox: phones, wallets and faults | https://sandbox.kiflet.localhost:8443 |
| Email sent (Mailpit) | https://mail.kiflet.localhost:8443 |
| Grafana, as `admin` / `staging-grafana-password` | https://grafana.kiflet.localhost:8443 |

It listens on 127.0.0.1 only, and `*.localhost` names reach this machine
without DNS. Trust `tmp/staging-ca.crt` in the browser, or give it to curl
with `--cacert`. `make staging-logs` follows the logs.

The end-to-end tests (`tests/e2e/`) reach staging as browsers and the
providers do. A company signs up with the code from the sandbox's phone and
the link from Mailpit. A driver works a load in the driver app, with its
photo stored in S3 and the dashboard told over a WebSocket. Invoices are
paid with telebirr and CBE Birr. The tests also check the HTTPS edge (the
redirect, the headers, and that a client can't claim another address) and
the figures in Prometheus and Grafana, and last, take a backup and restore
it.

One test runs the driver app itself in headless Chrome, the size of a
phone: signing in and choosing a PIN, starting a trip, then, with the
signal gone, a delivery form that survives the app being loaded again and
a delivery that is sent once the signal is back. It finds Chrome or
Chromium on the `PATH`, or the program named in `E2E_CHROME`, and is
skipped without one, except in CI.

### Load test

The load test (`tests/load/`) plays the driver app's phones against
staging with [k6](https://k6.io/), from its image:

```bash
make staging-up
make load-seed                    # LOAD_PHONES=12000 drivers on the road, signed in: tmp/load-phones.json
make test-load                    # 15 minutes (LOAD_DURATION), then how long positions waited
```

- **Seeding:** `make load-seed` runs `kiflet seed-load` in the app's
  container. It makes companies of 200 drivers on the Enterprise plan,
  each driver with a shipment on the road from Addis Ababa to Adama, and
  signs every driver in. It refuses unless `--on` names the host of
  `PUBLIC_URL`, and refuses a second time on the same data. 12,000 drivers
  take about ten minutes.
- **The run:** every phone syncs its newest position once a minute (the
  `live` scenario). After five minutes, 3,000 phones come back from two
  hours without signal, with a position every 30 seconds (`reconnect`).
- **The targets** (`docs/architecture.md`, section 15):
  - k6 fails the run if a live sync's 95th percentile is over 300 ms, or
    more than 1% of requests fail.
  - `tests/load/report.sql` then reads, from the database, how long live
    positions waited before the tracking worker wrote them. The target is
    under two minutes for every one.

k6 sends every phone's requests from one address, so `make load-seed`
restarts the app with `tests/load/compose.yml`, which lifts the driver
API's allowance per address (`DRIVER_API_PER_ADDRESS=0`). Each driver's
own allowance stays. A laptop shares its cores between k6 and staging, so
its figures are a floor. The test the plan asks for runs on a machine the
size of production's, with k6 on another (set `BASE_URL`, and copy
`tmp/load-phones.json` there).

## Notifications on drivers' phones

The driver app is notified of a new load, a change, a cancellation and a
message from the office through Expo's push service, which hands them to
Google and Apple. Until it is turned on, production sends none, and the
phones hear of a change with their next sync.

1. Make the app's project at expo.dev and give it the Firebase key
   (Kiflet/mobile's `docs/migration.md`).
2. In Expo's account, make an access token and turn on "Enhanced security
   for push notifications", so that no one else can notify the drivers.
3. Set `PUSH_PROVIDER=expo` and `EXPO_ACCESS_TOKEN`, and restart the app
   and the workers. They call `https://exp.host` (`EXPO_PUSH_URL` sends
   them elsewhere, for a test).

`kiflet_messages_total{channel="push"}` counts them: `sent`, `retry`,
`skipped` (the phone no longer has the app) and `failed`. `failed` is a
wrong key or token: the log says which.

## Connecting the real providers

The adapters follow what each provider publishes, and the sandbox plays the
same contract. What to settle when the credentials arrive:

| Provider | Contract | Settle at onboarding |
|---|---|---|
| telebirr | H5 C2B web checkout as published: token, preOrder, checkout, notify, queryOrder | the signature (RSA-PSS with SHA-256 is assumed, as in the maintained SDKs), the `order_status` values queryOrder returns (one table in `pkg/payments/telebirr.go`), and whether notifications are retried |
| CBE Birr | none published: pay by reference, with query, validation and confirmation callbacks behind Basic authentication, as in `pkg/payments/cbebirr.go` | the field names, result codes and login, or adapt that file to CBE's |
| Ethio telecom | none published: token, send, delivery reports and inbound texts, as in `pkg/sms/ethiotelecom.go` | the whole contract |

Then:

1. Set the providers' settings (see `.env.example`): telebirr's API and
   checkout URLs, app and merchant IDs, app secret and the two key files;
   CBE Birr's merchant ID and callback login; Ethio telecom's API URL, key
   and sender ID. Unset `SANDBOX_URL`.
2. Give the providers the app's addresses: telebirr is sent
   `https://DOMAIN/api/callbacks/payments/telebirr/notify` with each order; CBE
   Birr calls `https://DOMAIN/api/callbacks/payments/cbebirr/query`, `/validation`
   and `/confirmation`; Ethio telecom posts to the SMS webhooks above.
3. Where a provider's contract differs from ours, change the adapter and the
   sandbox's side (`internal/sandbox/sms.go`, `telebirr.go`, `cbebirr.go`)
   together, and run `make test-integration`: its sandbox tests run the real
   adapters against the sandbox.
4. Pay a small invoice with each provider, and send a text to a driver's
   phone, before opening sign-ups.
