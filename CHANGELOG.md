# Changelog

What changed in each release, newest first.

## Unreleased

### Removed

- **The Go pages** (`docs/rewrite.md`, step 4): the dashboard, the operator's
  pages, tracking, confirming, signing in and up and the front page, with
  their templates, styles and scripts. [Kiflet/web](https://github.com/Kiflet/web)
  has them all, on the same addresses and the same session. **A deployment
  now needs it**: `web` in `COMPOSE_PROFILES` and `WEB_TAG` (`docs/deploy.md`,
  "The web app"). `WEB_PAGES` is gone, and so are `/app/live` (`/ws` replaces
  it), `/app/api/*`, `MAP_SATELLITE_URL` and `MAP_SATELLITE_ATTRIBUTION`: the
  satellite view went with the pages, and whether it returns is a decision in
  Kiflet/web's plan. The API, the driver app and the callbacks are as they
  were, which `make parity` checks.

### Moved

- **The platform packages** (`docs/migration.md`, phase 1, step 1):
  `internal/config`, `geo`, `phone` and `text` are now under
  `internal/platform/`, the packages without business rules that the
  modules will share. Nothing else changes.
- **The audit module** (phase 1, step 2): `internal/modules/audit` owns
  `audit_logs`, with its own sqlc store, and the rest of the code reaches
  it through its interface. Its rows are still written in the transaction
  of the change they record. The platform's audit page looks up company
  and user names instead of joining their tables. A test checks what
  each module imports, and CI checks that no generated file outlives its
  queries.
- **The tenancy module**: `internal/modules/tenancy` owns `tenants`, the
  companies, with the settings rules in its `domain` and their own unit
  tests. Every read of a company goes through it; a missing company is now
  "not found" rather than an internal error. The errors a person can act
  on moved to `internal/platform/apperror`, shared by the modules.
- **The identity module, its sessions**: `internal/modules/identity` owns
  `sessions`, and holds the roles, the `Principal` a request runs as and
  the `Actor` recorded with a change. Signing in, the session lookup on
  every request, signing out and ending sessions go through it; the old
  names stay as aliases until their callers move. Then its one-time codes,
  email links and waiting sign-ups: `verification_codes`, `email_tokens`
  and `pending_signups` are identity's. Last, `users`: every lookup,
  account change and sign-in record goes through the module, and a person
  who isn't there is now "not found" rather than an internal error. The
  drivers' profile columns of `users` wait for the fleet module.
- **The fleet module**: `internal/modules/fleet` owns `vehicles` and the
  drivers' profile (their vehicle, licence and app settings). The vehicle
  form's rules and the paper states are in its `domain`, with unit tests.
  The vehicles and drivers pages, which gather from several modules, stay
  as read models until reports moves.
- **The shipments module, its tables and rules**: `internal/modules/shipments`
  owns `shipments` and their history (`shipment_events`). The statuses,
  who may move a shipment between them, and the reasons given are in its
  `domain`. Booking, assigning and status changes follow; the lists, the
  map and the overdue checks stay as read models. Then documents and
  charges: `shipment_documents` and `shipment_charges` are the module's,
  with the checks on a file and a charge and the limits per shipment;
  storing the files stays with the service.
- **The events bus** (phase 1, step 4): `internal/platform/events`. A
  change publishes an event in its transaction, and the modules that
  react subscribe to its type, within the transaction (what must commit
  with the change) or after it commits. The bus writes the outbox, and
  webhooks are its first subscriber. Live updates followed: dashboards
  hear of every event in a shipment's history once it has committed,
  notes and the customer's answers included. Then the texts: what
  customers and drivers are sent when a load is booked, given to a driver,
  moves, changes destination or is cancelled is decided by a subscriber
  of the shipment's events, in the same transaction, instead of beside
  each change. A test now covers the cancellation texts. Then alerts:
  those a shipment's events raise or clear (problems and delays
  reported, deliveries, proof held or recorded away from the
  destination, a customer's complaint, a driver's message) come from a
  subscriber too. A new test covers the four that had none. Finally the
  shipments module records each event in a shipment's history and
  publishes it (`shipments.History.Record`, the event `shipments.Changed`),
  so booking and status changes can move into it next without knowing
  who reacts. `internal/app` makes the one bus and hands it to the module
  and the services.
- **To the Kiflet organization.** This repository is now
  [Kiflet/backend](https://github.com/Kiflet/backend), moved with its whole
  history and the `v0.9.0` tag from `Natnael-Alemayehu/kiflet`, beside
  [Kiflet/web](https://github.com/Kiflet/web) and
  [Kiflet/mobile](https://github.com/Kiflet/mobile). The Go module is
  `github.com/kiflet/backend` (it was `github.com/natnael-alemayehu/kiflet`):
  code that imports it changes its imports. `LICENSE` points at this
  repository's issues.

- **The customer module** (phase 4, wave 1): `internal/modules/customer`
  has what a customer sees and does without an account: following a load,
  finding a phone's loads, and confirming a delivery. The pages and the new
  API operations call it. `internal/service/shipment_public.go` is gone.

### Fixed

- **A driver's day begins at midnight in Addis Ababa** (`docs/rewrite.md`, section
  10). Their page counted what they delivered today and this month from midnight in
  UTC, so one delivered between midnight and three in the morning was counted as the
  day before's.
- **A message isn't sent for ever because of the answer to it** (`docs/rewrite.md`,
  section 10). When a webhook's receiver answered with a character that the database
  can't keep, or the SMS gateway with an error that was cut in the middle of a letter,
  how the message went wasn't stored, and it was sent again every five minutes. The
  answer is kept without them now.
- **A dashboard misses nothing in its first instant** (`docs/rewrite.md`, section
  10). With RabbitMQ, an instance asked for a company's live updates only after the
  company's first dashboard had connected, so one sent in between went nowhere, and
  the page showed what was no longer so until the next change. The connection now
  opens once the updates come, or after three seconds if RabbitMQ is away.
- **Lists keep their order** (`docs/rewrite.md`, section 10). The reports' twenty
  customers and routes, the texts, alerts, invoices, drivers, documents and thirty
  other lists were sorted by a count, a name or a time alone, so rows that share it
  could change places from one look to the next, and a row could be on two pages or
  on none. Each has something last now that settles it, and a test asks it of every
  query.
- **A change that fails because of its alerts says why** (`docs/rewrite.md`,
  section 10). When the alerts of a load couldn't be closed, or the deliveries
  still to review counted, the error was dropped and the change failed at its
  commit with another. The log has the cause now. What the person sees is the
  same: nothing was saved, try again.
- **The audit log has words for five more actions** (`docs/rewrite.md`, section
  10): adding and removing a shipment's document or charge, and reminding a driver
  of their licence. They were read as their codes, and the operator couldn't
  filter by them. A test now finds every action that the code records, and fails
  on one without words.
- **A company's own system is told when its filter is wrong** (`docs/rewrite.md`,
  section 10). `GET /api/v1/shipments` passed over a `driver_id`, a `priority` or
  a `sort` that it couldn't read and answered with every load. It refuses them
  now, naming the parameter, as the dashboard's list does. One sent empty still
  narrows nothing.
- **A load can be changed straight after it leaves** (`docs/rewrite.md`,
  section 10). The answer to "In transit" gave a version that was already old
  when working out the arrival had raised it again, so the next change made from
  that answer was refused as if someone else had changed the load.
- **Old sessions end with the old password or PIN, or nothing changes.**
  Changing a password, resetting a PIN and a driver's sign-in on another
  phone each ended the person's other sessions as a separate step, whose
  failure nobody was told of: the old sessions stayed signed in. Each is one
  transaction now.
- **Someone added to the team without a role is refused, with the reason.**
  The API answered with a server error, and nothing was stored.
- **A worker sends what was queued while it wasn't listening.** Where the web
  and the workers are separate processes, a text, an email or a webhook queued
  as a worker started, or while it was without its connection to Postgres,
  waited up to five seconds for the worker's next look. It looks as soon as it
  listens.
- **The shipments' spreadsheet has every shipment.** It stopped at 10,000
  without saying so in the file, and those alike in what they were sorted by (a
  status, a customer) could be in it twice or not at all. The shipments' list
  has the same settled order, so that none is on two pages.
- **A text sent again by the SMS provider counts once, whatever the provider
  calls its ID.** One that names it `messageId` or `MessageSid` had each driver's
  text handled again when it sent it again: the driver was answered twice, and a
  report was in the log twice.
- **A setting that must be true or false is refused when it is neither.**
  `TRUST_PROXY=yes` counted as its default, false, so that every request seemed
  to come from the proxy, and nothing said so. The app now doesn't start, and
  names the setting, as it does for a bad number. Those of its kind are
  `TRUST_PROXY`, `AUTO_MIGRATE`, `ALLOW_MOCK_PROVIDERS`,
  `WEBHOOK_PRIVATE_TARGETS`, `S3_USE_SSL`, `S3_FORCE_PATH_STYLE` and
  `DEV_RELOAD`: check a deployment's `.env` before it is updated.
- **The API's specification documents `Location`** on the answers to booking a
  load and adding a driver, a vehicle or a colleague, which have always sent
  it. The integration tests now fail on a `Location` or `ETag` an operation
  sends without saying so.
- **A text's delivery report is no longer lost when it arrives while the
  text is being saved.** The report looked for its text, found none, and was
  then not kept because the text had just been saved, so the text stayed
  without a report for good.
- **A text with a character the database can't keep is a bad value** (400), and
  not a fault of ours (500): a NUL (`"\u0000"`), or bytes that aren't UTF-8 in
  an address. A driver's note, report or delivery with one is refused for good,
  where the phone was told to send it again and did so for ever. When a load's
  history can't be written, the error is now the reason, and not that the
  change failed at its end.
- The API's specification says that adding a vehicle, inviting a colleague
  and bringing one back can be refused with a 402, which is what they answer
  while the company is read-only (its trial over, or an invoice long unpaid).
- The load test gives its phones five minutes to download their first loads: on a
  database that had just started, 12,000 took longer than the minute k6 allows,
  and the test stopped before it began.
- **A lost connection is made again within seconds, however often one was
  lost before.** The wait before trying again doubled with every loss and
  never went back, so after a few short outages, weeks apart, a worker took
  half a minute to come back to its queues (sign-in codes, texts, positions)
  and to pass on events (webhooks, pushes), and an instance as long to hear
  of live updates. It starts from a second
  again once a connection has held (`pkg/retry`). The RabbitMQ drill now
  checks that a dashboard left open hears of changes again; it used to make
  one change the moment a dashboard opened, which could be too early.
- **Nobody waits for Redis or RabbitMQ to come back.** With Redis stopped, a
  driver's sync took ten seconds: the client tries a lost connection five
  times, whatever its retries are set to. With RabbitMQ stopped it took up
  to sixteen, as whoever publishes next made the connection again and the
  others queued behind. Now Redis gets one try of 0.3 seconds before each
  instance counts the limits by itself, and RabbitMQ is reconnected to in
  the background: callers wait half a second at most, then store positions
  in Postgres themselves, as they were meant to.
- **A wrong phone number is answered in a full sentence** beside its field,
  on every form and in the API: it began with a small letter.
- **The audit log names two more changes**, to when a company is alerted
  and to who gets alerts, which it showed by their codes.
- **Resolving an alert that isn't the company's** answers that there is no
  such alert, where it said it was resolved (and changed nothing).
- **The overview's activity is in order**: a shipment booked with its
  driver could read as assigned before it was booked.
- **A shipment's page says when the database fails.** Its driver, truck or
  proof of delivery that couldn't be read was shown as not there.
- **A file too large sent with an `Idempotency-Key`** is refused as too
  large (413), not as unreadable.
- **The shipment list sorts by route and by driver**, and by status and
  customer from the last: those headings quietly gave the newest first.
- **A late shipment can be edited** when the office itself gave its due
  time: any change to it was refused because that time had passed. A new
  due time still can't be in the past.
- **An import books every row or none.** When a booking was refused half
  way through, the ones before it stayed booked. The check also names each
  mistake in a row with its column, not only the first.
- **A database that doesn't answer signs nobody out.** The dashboard took
  any failure to read a session for its end and cleared its cookie, so a
  few seconds without the database sent everyone at work to the sign-in
  page. It now shows an error, and the next request goes on.
- **A form names every field at fault.** Signing up, adding or editing a
  person or a vehicle, and asking Kiflet a question stopped at the first;
  now each has its message at once.
- **Papers due lists what it counts.** The vehicles page's tab also showed
  vehicles out of service, which its number left out.
- **A customer's answer is recorded once.** A confirmation link opened on
  two phones, or a button tapped twice, could put two confirmations in the
  shipment's history, and the same problem sent again was recorded, and sent
  to the company's webhooks, again.
- **Links that work for whoever holds them stay out of the log.** Every
  request's path was logged in full, so the log held the links that reset a
  password (good for an hour, once), confirm an email address, and show a
  customer their delivery with its signature and photos (for 30 days). They
  are now logged as their route, `/reset/{token}`.
- **Phones can reach storage.** With Garage beside the app, the driver
  app's uploads were signed for `http://garage:3900`, a name only the
  server's own network knows, so no photo or signature sent from a phone
  could arrive. In production they are now signed for
  `https://files.DOMAIN`, which Caddy passes to Garage, and only requests
  signed in their address. A deployment with Garage needs a DNS record for
  it (`docs/deploy.md`, "Files in Garage"). The app refuses to start with an
  `S3_PUBLIC_ENDPOINT` that phones can't reach, and staging's tests upload
  from outside, as a phone does.
- **A driver's text no longer undoes what their app has yet to send.** A text
  is dated by when it arrives, so after "start trip" by SMS an arrival still on
  the phone was refused as out of date, and lost; after "arrived" by SMS, the
  driver was told their earlier moves weren't applied. A move that was texted
  too now takes the phone's time, which also corrects when the load left and is
  expected, and gives a delay its reason. An older move that wasn't texted is
  kept in the history. The office's decisions still stand.
- **A slip in the recipient's phone number no longer loses the delivery.**
  The number is optional, but one the server couldn't read had the whole
  delivery refused for good, and the driver's phone then deleted it, with
  the signature and the photos. The delivery is now kept without the
  number.
- **On a phone**: the dashboard's path no longer starts with a stray arrow,
  the closed menu no longer shades the left edge, a figure's label no
  longer runs under its icon, the waybill and the webhooks page no longer
  scroll sideways, and the public pages' logo has a name for a screen
  reader.
- **CI builds with Go's newest patch release.** It took whichever 1.27 the
  runner had cached, so govulncheck failed every pull request on
  vulnerabilities of Go 1.27.4 that 1.27.5 had already fixed.
- **`make clients-up` runs again over its data.** Its seed step refused a
  database it had already seeded, so the app never started the second
  time. `server seed --if-empty` leaves loaded data alone, and the local
  stack's compose file uses it.
- **The cross-origin check covers the API** (audit A2). Every `/api/`
  path was exempt from it. Now only requests with an `Authorization`
  header (an API key or a driver's token, which a page on another site
  can't send by itself) and the providers' calls to `/api/callbacks` are,
  so a cookie that reaches `/api/v1` can't be used from another site.
- **Billing's live updates reach only admins** (`docs/migration.md`,
  phase 1, step 10; audit P1). A payment's or an invoice's live update
  went to every open dashboard of the company, dispatchers' included. A
  live message now names the roles that may receive it, and the WebSocket
  hub sends it to no one else, whichever way it crossed instances
  (in-process, Postgres or RabbitMQ).
- **A driver's load limit holds when loads are given at once** (audit D3).
  Two assignments to the same driver at the same moment each counted the
  driver's loads before either was saved, so both could pass the
  company's limit. The assignment now holds the driver's row while it
  counts (`FOR NO KEY UPDATE`, which doesn't hold up rows that refer to
  the driver), and the second waits for the first.
- **Delivery reports that come early are no longer lost.** A gateway may
  report on a text before the sender has saved its message ID; the report
  matched nothing and was dropped, so the text never showed delivered or
  undelivered. It is now kept (`sms_early_reports`, a day) and applied
  when the text is saved. This made `TestGatewayFaults` fail now and then
  on RabbitMQ (audit T5).
- **Texts refused together sign in once.** When Ethio telecom's gateway
  ends its token early, every text in flight was refused and each asked
  for a new token; now the first does and the others use it.
- **Local files can't leave their folder.** The local store (development
  and tests) opens every file through `os.Root`, so no name or link can
  reach outside `uploads/`; its folders are no longer readable by all.
- **A test that failed late in the UTC day.** The platform audit test's
  "tomorrow" is now Addis Ababa's, whose dates the filter reads.
- **Drivers sharing a carrier address.** The driver app's API was limited
  to 600 requests a minute from one address, so a few hundred drivers
  behind one Ethio telecom address would have had their syncs refused. It
  now counts each driver's requests instead (300 a minute, by token), and
  an address's only to bound requests without a good sign-in
  (`DRIVER_API_PER_ADDRESS`, 12,000 a minute).
- **Requests lost when the app stopped.** One sent on a connection just as the app
  closed it got a 502, and since it may have been acted on, Caddy couldn't send it
  again. The app now refuses new connections first, which Caddy may try elsewhere, and
  ends the ones it has with their next answer. And Caddy passed over an instance for 30
  seconds after it had refused a connection, even once it was back, so when the other
  one stopped meanwhile, requests got a 503; it is now 5 seconds.
- **The overview's numbers on a laptop.** At 1280 pixels wide, the five
  numbers at the top of the overview (and of the platform's health page)
  wrapped onto two rows; they now stay on one, and go three, then two, to
  a row on narrower screens.
- **The tests never give two people the same phone number.** A run of the
  integration tests takes about 800, at random until now: about one run in
  thirty got one twice, and a test failed for it.

### Added

- What the operator may do about each company (`actions`) comes with the list of them,
  as it does with a company's own page, so that one can be suspended or restored from
  the list.
- A load's page (`GET /shipments/{ref}/overview`) says what was said with its status
  (`status_note`), such as the driver's own words about a problem, and since when
  (`status_since`).
- **`make run` reads `.env`**, and so do `dev`, `seed`, `migrate`, `sandbox` and
  `run-sandbox` (`scripts/with-env.sh`). What is given with the command wins over
  it, and a mistake in it stops the command. The tests and staging don't read it.
- **A plan for rewriting the Go code** (`docs/rewrite.md`), module by module,
  with the same architecture, folders and API: what is wrong today, the rules
  the new code follows, a logger on the standard library, how nothing gets
  lost, and the steps. Its first step is in: the rules
  (`CONTRIBUTING.md`, "How the Go is written") and the linters that check
  them, with the folders not rewritten yet excused by name. The plan is
  carried out, so the document is gone; `git log -- docs/rewrite.md` has it.
- **The tests leave the Go pages** (`docs/rewrite.md`, step 2):
  what a test needs of a company (its sign-up, drivers, loads, staff) is
  done through the API, and so is every flow they check, end to end too.
  Tests that said again what an API test already checks are gone. The pages,
  until they are deleted, have two tests of their own: every one opens, and
  the public ones work.
- **Examples of every queued message** (`docs/rewrite.md`, section 8), as
  releases before the rewrite wrote them: a deploy's old and new processes
  read each other's, so a test fails if one can't be read or is written
  differently.
- **`make parity`** (`docs/rewrite.md`, section 8): the app beside itself as
  it was before the rewrite, on two copies of the same data. Both are sent
  the same 5,800 requests, and every answer and every stored row is
  compared. CI runs it on every pull request, and goes on doing so after the
  rewrite (`CONTRIBUTING.md`, "Check your change").
- **Traces** (`docs/deploy.md`, "Traces"): with the `traces` profile, Grafana
  shows where the time of a request went, through its queries and RabbitMQ to
  the worker that sent the text it caused. Every trace that failed or took over
  a second is kept for a week. They say what kind of work it was, never whose.
  The log has a request's `trace_id`.
- **The platform's own map** (`docs/deploy.md`, "The map"): with the `tiles`
  profile, Ethiopia and Djibouti to the street at `/tiles/`, from a file that
  `scripts/map.sh` fetches and replaces while it is served. Kiflet/web draws
  it with `MAP_TILES=on`.
- **Reports and exports read the copy of the database**, when there is one
  (`docs/deploy.md`, "A copy of the database"): the reports, the lists of
  shipments and positions as CSV, and everything a company downloads. A big
  one no longer slows dispatching. While the copy is away or behind, the main
  database answers. A list of shipments that fails halfway is now a failed
  download, not a shorter file.
- **One Prometheus for every machine** (`docs/deploy.md`, "Watching every
  machine"): each machine's Prometheus reads what runs beside it, and the one
  with `MONITOR_MACHINES` reads the others', so one Grafana shows them all and
  emails when a machine is gone. The new `metrics` profile is Prometheus
  without Grafana, for the others.
- **Failure drills** (`docs/migration.md`, phase 5): the end-to-end tests stop
  Redis, stop RabbitMQ, and kill a worker with positions and texts in its
  hands, while drivers sync and the office books loads. Nothing is lost, no
  position is stored twice, and every text goes out.
- **A second wall between companies** (the architecture audit, step 4):
  every query names its company, and now Postgres checks it. Work done for a
  company runs as the database role `kiflet_company`, which row-level
  security shows that company's rows and no others, so a query that names
  the wrong company, or forgets to, finds nothing of another's. The company
  comes from whoever was authenticated (a session, a driver's token, an API
  key) or from the load a public page has found, and a query for no one is
  refused. It travels with the query, so there is no round trip more.
  Nothing to set: the migration makes the role, which can't sign in, and
  `scripts/restore.sh` makes it on a new server. The migration waits five
  seconds at most for a table: during a backup it stops, and is run again.
- **The wall holds for work done in the background too**: a webhook is read
  and sent, a push worded, a payment applied, a subscription renewed,
  texts billed, a reminder emailed and an alert raised as the work of the
  company it is for. Until now the workers and timed jobs did all of it
  with every company's rows in reach.
- **Backups store each of the app's files once** (the architecture audit,
  finding 15): with the files in S3, `scripts/backup.sh` made an archive of
  all of them every night. Now it copies only the new ones, each encrypted
  on its own, and a backup is a list of the files there were. A file that
  the app has deleted leaves the backups once none lists it. `restore.sh`
  takes the list (`kiflet_<time>_objects.list.gz.age`), checks everything
  it will put back before it changes anything, and touches only what is
  missing, different or new. An archive made before this
  (`_objects.tar.gz`) is restored with the scripts of its own release.
- **Files and queues on three machines** (the architecture audit, finding 14):
  `deployments/machines/store.yml` adds a node of Garage and of RabbitMQ to both database
  machines and one app machine. Every file, and every message that waits, is on all three,
  and any one can be lost, or go silent, with both still working. `RABBITMQ_URL` takes
  several addresses. The app and the workers on an app machine reach Garage through its
  Caddy, which asks each node whether it is well, so they no longer need `S3_ENDPOINT`.
  `kiflet setup-storage` introduces the nodes to each other (`GARAGE_NODES`, now their
  addresses). Two alerts say when a node is missing (`docs/deploy.md`, "Files and queues on
  three machines").
- **A copy of the database to switch to** (the architecture audit, finding 14): a second
  database machine follows the main one, and `scripts/database.sh switch` makes it the
  main one. The app has both addresses and finds the one that takes writes within
  seconds. A database that was replaced doesn't start beside the new one, or stops
  taking writes if it is already running. The app gives up on a database machine that
  says nothing after 15 seconds, and alerts when no copy follows or it is behind
  (`docs/deploy.md`, "A copy of the database"). `backup.sh` keeps the database's backup,
  and says so, when the files can't be reached.
- **The app on two machines** (the architecture audit, findings 13 and 14):
  `deployments/machines/` runs Caddy, the app and its workers on each of two, with
  Postgres, Redis, RabbitMQ and Garage on a third, over a private network. Requests go
  to the least busy instance on either machine, and one machine, or the app on it, can
  be lost. A machine without a setting they must share doesn't start. The backup and
  restore scripts work from the data machine (`docs/deploy.md`, "More than one
  machine"). CI runs all three on one computer and takes parts of them away.
- **Deploys nobody notices** (the architecture audit, finding 14): `scripts/deploy.sh`
  applies the migrations once, then replaces one instance at a time, each new one
  healthy before the old one stops, and leaves the old one running when it isn't.
  Production can run the images CI builds and tests (`KIFLET_TAG`) in place of building
  its own (`docs/deploy.md`, "Deploys"). An end-to-end test deploys staging while
  clients keep sending requests.
- **PgBouncer** (the architecture audit, finding 11), with the `pgbouncer` profile and
  `DB_ADDR`: however many processes there are, they share a fixed number of connections
  to Postgres (`docs/deploy.md`, "PgBouncer"). The locks that choose a leader, `LISTEN`
  and migrations go past it, to `DATABASE_DIRECT_URL`, and the app refuses a pooler
  there. Off unless it is set; staging, and CI's tests on RabbitMQ, run with it.
- **The web app can be served** (phase 4): a `web` profile runs Kiflet/web's image
  beside the app, and `WEB_PAGES=on` has Caddy send people its pages in place of the
  app's own. Off unless it is set, and turned back the same way (`docs/deploy.md`,
  "The web app").
- **Kiflet's support address** with an invoice (`GET /invoices/{id}`), whose sheet it
  stands on, and with the plans (`GET /plans`), for the landing page's offer to agree a
  plan (phase 4, waves 7 and 9).
- **`GET /shipments/filters`** (phase 4, wave 5): the statuses, priorities,
  drivers, vehicles and towns the shipments page can be narrowed by, with
  drivers who have left and vehicles out of service.
- **`GET /support`** (phase 4, wave 3): how to reach Kiflet, where drivers get
  the app and where they text without data, for the help pages.
- **The clients' test backend gets email** (`deployments/clients/compose.yml`):
  a mailbox on :8025, so that Kiflet/web can test its links to choose a new
  password and to confirm an address, and it believes a proxy's
  `X-Forwarded-For`, so that the limits on signing in are tested for each
  person's address.
- **An architecture audit, with diagrams.** `architecture/` holds eleven SVG
  diagrams of how every part of the system communicates, today and at
  20,000 drivers, and a report: the app measured with 12,000 trucks on the
  road, what will not hold and why, and the order to continue in.
- **The architecture audit's fix record** (`architecture/README.md`): what
  was done about each finding, and where it differs from what was proposed.
  Its diagrams of the system show it as it is now.
- **The operator's pages in the API** (`docs/migration.md`, phase 4,
  wave 8), under `/api/v1/platform`, for Kiflet/web: every company with its
  plan and standing, searchable, and what the operator does to one (more
  days of a trial, Enterprise terms, suspending, deleting); the money, with
  transfers and refunds to record; the inbox of questions; every company's
  audit log; and the system's health, now with the last backup and the
  changes waiting for RabbitMQ. Suspending a company that isn't there is
  refused rather than recorded.
- **The plans in the API** (`GET /api/v1/plans`, wave 9), for the landing
  page.
- **Billing in the API** (`docs/migration.md`, phase 4, wave 7), for
  Kiflet/web: the plan, what it has used and what it allows, choosing and
  changing it, stopping its renewal, the invoices with the ways to pay
  each, paying at a provider's checkout, and how a payment stands.
- **Alerts, settings and integrations in the API** (`docs/migration.md`,
  phase 4, wave 7, all but billing), for Kiflet/web: the alerts with their
  tabs and filters, the rules and who gets a copy; the company's settings,
  with a preview of all six texts a customer gets in both languages, where
  the page shows one; the data export; API keys; webhooks, their secret and
  what they were sent; and the text messages. The settings, the alert rules
  and a webhook have versions: a change made from an old one is refused.
- **The overview and the fleet map in the API** (`docs/migration.md`,
  phase 4, wave 6), for Kiflet/web: `GET /api/v1/overview`, with the
  figures, what a new company has still to set up, the newest open alerts,
  a board of shipments, the last things that happened and, new, the
  drivers who are free for a load and where they are; and
  `GET /api/v1/map/fleet`, with each load's progress.
- **A shipment's page in the API** (`docs/migration.md`, phase 4, the rest
  of wave 5), for Kiflet/web: `GET /api/v1/shipments/{ref}/overview`, with
  the trip's stages, who has the load, its proof of delivery, deliveries
  held for review and what may be done now; its history in the office's
  words, the trail with its holes, the last positions and all of them as a
  spreadsheet, and the waybill; moving it on for its driver, reopening it,
  writing to the driver, accepting or dismissing a held delivery; and its
  documents and charges. The words for a trip's stages, the office's moves,
  kinds of document and where a change was made are in the catalogue, in
  both languages.
- **The shipments page, booking and imports in the API**
  (`docs/migration.md`, phase 4, the first part of wave 5), for
  Kiflet/web: `GET /api/v1/shipments/board` with its tabs, filters, orders
  and pages, and the same list as `/api/v1/shipments.csv`; a person's
  saved views; `POST /api/v1/shipments/assign`, several at once with what
  became of each; what the booking form chooses from, with why a driver
  can't take a load, and `GET /api/v1/estimate`; and importing a file:
  its columns, the check and the booking, once however often it is sent.
- **The public API takes the dashboard's session too**, as
  `docs/architecture.md` (section 11) has it: Kiflet/web books, edits,
  assigns and cancels with the operations companies' systems use, as the
  person signed in. Systems with an API key see no difference.
- **Drivers, vehicles, the team and messages in the API**
  (`docs/migration.md`, phase 4, wave 4), for Kiflet/web:
  `GET /api/v1/drivers/roster` with its tabs, search and pages, a driver
  with all their page shows, adding and editing drivers, vehicles and
  office staff, temporary PINs and passwords, deactivating, removing the
  details of someone who left, and `/api/v1/broadcasts`. An edit takes
  `If-Match`: one made from an old copy is refused with the record as it
  is now. A PIN or password is shown once, and never kept for a request
  sent again. `GET /api/v1/drivers`, for companies' own systems, is as it
  was.
- **Reports in the API** (`docs/migration.md`, phase 4, the rest of wave
  3), for Kiflet/web: `GET /api/v1/reports`, with the figures, the
  deliveries by day, week or month and the four tables, and
  `GET /api/v1/reports.csv`, one table as a spreadsheet, both narrowed by
  period, driver and route as the page is. A driver who isn't the
  company's is refused, where the page showed everyone's loads.
- **A person's account, questions to Kiflet and the audit log in the API**
  (`docs/migration.md`, phase 4, the first part of wave 3), for
  Kiflet/web: `PATCH /api/v1/me`, `POST /api/v1/me/password` and
  `/me/verify-email`, `GET` and `PUT /api/v1/me/alert-emails`,
  `GET /api/v1/me/sessions` with signing one or every other out;
  `GET` and `POST /api/v1/tickets`, a ticket, its replies and closing it;
  `GET /api/v1/audit`, an endless feed read from a place in it, so that
  what is recorded meanwhile moves nothing between its pages. A new index
  (`20261225000600_audit_feed`) reads each page without sorting the
  company's whole log.
- **Signing in, signing up and the dashboard's frame in the API**
  (`docs/migration.md`, phase 4, W3 and wave 2), for Kiflet/web:
  `POST` and `DELETE /api/v1/session`; `GET /api/v1/signup/options`,
  `GET` and `POST /api/v1/signup`, `/verify` and `/resend`;
  `POST /api/v1/password/forgot`, `GET` and `POST
  /api/v1/password/reset/{token}`, `POST /api/v1/password/reset-phone`;
  `POST /api/v1/email/verify/{token}`; and `GET /api/v1/me`: the person,
  company and role, the pages they see, the company's standing with what
  puts it right, and what waits for them. The session is the Go pages'
  cookie, so one sign-in serves both. The live updates are also at `/ws`.
  Refusals a program must tell apart have codes: `wrong_app`,
  `account_locked`, `account_inactive`, `password_change_required` and,
  for a request from another site, `cross_site`.
- **Tracking and confirmation in the API** (`docs/migration.md`, phase 4,
  wave 1), for Kiflet/web's first pages: `GET /api/v1/track/{number}`,
  `POST /api/v1/track/phone` and `/verify`, `GET /api/v1/track/mine`,
  `GET` and `POST /api/v1/confirm/{token}` and its pictures. Words and
  errors are in English or Amharic: the one asked for with `?lang=`, else
  the company's. They are the first operations tagged `app`: a request with
  an API key gets 403. They show what the pages show, and a problem can now
  also be reported after confirming, with the boxes open.
- **Deliveries name their uploaded files** (`docs/migration.md`, phase 3,
  M5): a sync's delivery may give `signature_file` and `photo_files`, each
  a storage key from `POST /api/v1/driver/uploads` with when and where it
  was taken, instead of data URLs (the PWA's way, still taken; not both).
  Each file must be the driver's, of its kind, and in storage; one not
  there yet answers the new code `files_missing`, with `retry`, in place
  of refusing the delivery. The files become the proof's `pod_media` with
  their size, MD5, time and place (AC-021.3, AC-021.4), and a refused or
  replayed proof leaves them where they are. `geo.Valid` checks a place.
  Uploads no delivery names are removed, with their files, by the hourly
  retention 30 days after they were prepared (`proof.Retention`), long
  enough for a driver offline for days.
  gitleaks no longer mistakes the specification embedded, gzipped, in
  `internal/platform/api/api.gen.go` for keys: an exception for its base64
  lines in that file only (`.gitleaks.toml`).
- **Uploads for the driver app** (`docs/migration.md`, phase 3, M5):
  `POST /api/v1/driver/uploads` takes each file of a delivery (its kind,
  size and MD5) and answers with a storage key, prefixed by the company,
  and a URL to PUT it to before 15 minutes are out. With S3 storage the
  URL is presigned with the file's `Content-MD5`, so Garage takes that
  file only; otherwise it is the API's own, `PUT
  /api/v1/driver/uploads/{id}`, signed by the server, which checks the
  size, MD5 and type before storing it. The same file asked for again gets
  the same key, marked `stored` once it is there. They are the new
  `proof` module's (`uploads` table); deleting a company removes its
  uploaded files too.
  Migration `tenant_references` now adds each company key only where it
  is missing instead of dropping and adding it, so that it still runs
  again (`TestMigrations`) with `uploads` referencing `users`; a database
  built from scratch gets the same schema.
- **Versions and idempotency keys in the public API** (`docs/migration.md`,
  phase 2, step 4). A shipment's answers carry its version as an `ETag`;
  a change, assignment or cancellation sent with `If-Match` goes ahead only
  on that version, checked once the shipment is locked, and is otherwise
  refused `412 version_mismatch` with the shipment as it is now. A booking
  sent with an `Idempotency-Key` books once: sent again within 24 hours it
  gets the first answer, `Location` and `ETag` included, marked
  `Idempotent-Replayed`; the key with another booking is refused `422
  idempotency_key_reused`. Only a success is kept, so a refused booking can
  be corrected and sent with the same key. Each API key has keys of its own.
- **The code generated from the API's specification, and
  `@kiflet/api`** (`docs/migration.md`, phase 2, step 2; audit A1).
  `make api` generates two things from `api/openapi/v1.yaml`:
  - the Go types and strict server interface, into
    `internal/platform/api` (oapi-codegen, numbers as `float64`), which
    the operations implement as they move to it;
  - `@kiflet/api`'s TypeScript types (openapi-typescript), with a
    client typed by them (openapi-fetch), in `api/typescript`.

  CI runs `make api` and fails on a difference. It also fails on a
  breaking change to a `public` or `driver` operation against the base
  branch (oasdiff, `make api-breaking`); one to an `app` operation needs
  the pull request's `api-break` label.
  `.github/workflows/api-package.yml` publishes the package to GitHub
  Packages from `main`, as `1.0.<run>`, whenever the specification or
  the package changes.
- **The API's specification** (`docs/migration.md`, phase 2, steps 1
  and 3; audit A1). `api/openapi/v1.yaml` describes everything under
  `/api/v1` but the providers' callbacks: the public API's 8 operations
  and its own document, tagged `public`, and the driver app's 7, tagged
  `driver`, as they are today. `api/asyncapi/live.yaml` describes the
  dashboard's live updates, and `webhooks.yaml` what the webhooks send.
  - **The contract test:** the integration tests' server checks every
    answer under `/api/v1` against the specification: its status is
    one the operation lists, and its body has the shape given. It found
    one gap, the 403 a suspended company's key gets when it reads, now
    listed in the specification and in `openapi.json`.
  - **The other checks:** `TestSpecificationMatchesTheAPI` compares the
    routes with the operations; `TestSpecificationHasThePublicAPI` keeps
    the public part equal to the published `openapi.json`; and
    `TestAsyncAPIMatchesTheCode` checks the live updates' kinds and the
    webhooks' events against the code. `make lint` lints the
    specification with Redocly's strict rules.
- **Which tests cover each requirement** (`docs/migration.md`, phase 0,
  step 5; audit T4). Each integration and end-to-end test now names in its
  doc comment the requirement it covers, or says it is about operations,
  and `docs/requirements.md`, generated by `make requirements`, lists the
  tests of each requirement and the requirements with none: only FR-025
  (offline maps), which is not built. `go test ./tests/` checks every test
  names one that exists and that the table is current. A new test,
  `TestDeliveryNotes`, covers FR-023, which no test did.
- **A coverage floor for every package** (`docs/migration.md`, phase 0,
  step 5). `make cover` runs the unit and integration tests, each
  measuring every package, merges what they cover, and checks each
  package against its floor in `tests/coverage-floor.txt`. CI runs it in
  place of the integration tests' report of two packages, and fails below
  a floor. `make coverage-floor` raises the floors to what was measured,
  a point under it for the runs' timing, and never lowers one. Together
  the tests cover 78% of the code's statements.
- **Idempotency keys** (`docs/migration.md`, phase 1, step 8; audit D7).
  `idempotency_keys` remembers a keyed create for 24 hours, by company,
  caller and key, with the request's hash and the first response.
  `IdempotencyService` (`Begin`, `Finish`, `Release`) is what phase 2's
  `Idempotency-Key` middleware will call. A replay gets the first
  response, the same key with another request is refused, a failure on
  our side gives the key back, and a request that died is given up after
  five minutes. Retention prunes the keys.
- **Versions** (`docs/migration.md`, phase 1, step 7; audit D7).
  Shipments, users, vehicles, companies, webhook endpoints and alert rules
  carry a `version`, raised by a trigger on every update that changes what
  a person edits, for phase 2's `If-Match`. Bookkeeping (`updated_at`,
  sign-in counters, the SMS billing month) and credentials don't raise it,
  so a dispatcher's edit won't be refused because a driver signed in
  meanwhile; no query can set it.
- **Every query's company checked** (`docs/migration.md`, phase 1, step 5;
  audit D5). `TestEveryQueryIsScopedByTenant` (`sqlc/`) reads every
  queries file and fails on a query that neither names `tenant_id` nor
  says why on the line after its name (`-- tenant: none, <reason>`). The
  124 global queries (queue workers, retention, sign-in, public look-ups,
  the company's own row) now say why; reading their callers found none
  that should have been scoped.
- **gosec in `make lint`** (audit P2). Its findings were checked one by
  one: none was a vulnerability. The exceptions are in `.golangci.yml`,
  or beside the line, each with its reason.
- **Images for the clients** (audit G2). Every merge to main and every
  release tag builds `ghcr.io/kiflet/backend` and `ghcr.io/kiflet/sandbox`,
  checks them (`scripts/clients-check.sh`: ready, the demo driver has
  loads, texts reach the sandbox) and pushes them. Kiflet/web's and
  Kiflet/mobile's tests start a given tag with the demo company and the
  sandbox from `deployments/clients/compose.yml`. `make clients-up` runs
  that stack from the working tree, for the front ends' development,
  without the registry.
- **The load test** (`docs/deploy.md`, "Load test"). `make load-seed`
  puts `LOAD_PHONES` drivers on the road in staging, signed in, with
  `kiflet seed-load`. `make test-load` then plays their phones with k6: a
  sync a minute from each, and 3,000 coming back with two hours of
  positions. It fails the run if a live sync's 95th percentile is over
  300 ms, and reports how long positions waited for the tracking worker.
- **Timed jobs through RabbitMQ** (`docs/deploy.md`, "RabbitMQ"). With
  `RABBITMQ_URL`, one scheduler, holding a Postgres lock, names each job
  on `jobs.scheduled` as it falls due, and the workers run them, each job
  under a lease of its own (`job_leases`): the alert checks no longer
  wait behind a long retention run, and a scheduler that takes over
  carries on from the record of runs. `WORKER_JOBS=inprocess` switches back.
- **Texts, email and webhooks through RabbitMQ** (`docs/deploy.md`,
  "RabbitMQ"). With `RABBITMQ_URL`, the workers take them from
  `notify.sms`, `notify.email` and `webhook.deliver`. Each is still written
  to its table, which stays the record with its lease and retry schedule;
  a message names the rows due and a worker claims them by ID, and each
  worker's sweeper publishes what is due whenever its queue is empty.
  A worker told to stop finishes what it has in hand and hands the rest
  back. `WORKER_SMS`, `WORKER_MAIL` and `WORKER_WEBHOOKS` switch each back.
  CI runs the integration tests a second time with every worker on
  RabbitMQ.
- **Separate processes** (`docs/deploy.md`, "Separate processes").
  `kiflet serve --roles=web,worker,scheduler,relay` (or `ROLES`) runs only
  some of Kiflet; all of it by default. Production's compose file has a
  `worker` service (profile `workers`, `WORKER_REPLICAS`) for texts,
  email, webhooks, GPS fixes, the timed jobs and the event outbox, with
  `APP_ROLES=web` for the app's instances. Work queued on a web process
  wakes the workers through Postgres. Staging runs this way, and the
  restore scripts stop and start the workers with the app.
- **Redis** (`docs/architecture.md`, section 7; `docs/deploy.md`,
  "Redis"). Production's compose file runs it with
  `COMPOSE_PROFILES=redis`, staging and `make db` always. With
  `REDIS_URL` set, the request limits (sign-in, codes, lookups, each API
  key) are counted for all the instances together, not by each one; if
  Redis doesn't answer within 100 ms, each counts on its own until it
  does (`kiflet_limits_local`).
- **RabbitMQ** (`docs/architecture.md`, section 6; `docs/deploy.md`,
  "RabbitMQ"). Production's compose file runs it with
  `COMPOSE_PROFILES=rabbitmq`, staging and `make db` always, and the app
  uses it when `RABBITMQ_URL` is set. GPS fixes from phones then wait in
  the `tracking.ingest` queue for the tracking workers rather than being
  written while the phone waits, and are written directly if RabbitMQ
  can't take them. Live updates cross instances on it rather than on
  Postgres's `NOTIFY`. Every event in a shipment's history is written to
  the event outbox with its change and published to `kiflet.events` by
  the outbox relay (one instance leads). `WORKER_TRACKING` and
  `WORKER_LIVE` switch each part back. A message that keeps failing is
  parked in its queue's `.dead` queue. `pkg/broker` is the connection:
  confirms, retries through delay queues, and metrics.

- **Garage for files** (`docs/architecture.md`, section 5). Production's
  compose file runs [Garage](https://garagehq.deuxfleurs.fr/) beside the
  app with `COMPOSE_PROFILES=garage`, and `kiflet setup-storage`, run
  before the app at every deploy, makes its layout, imports the app's key,
  makes the bucket and sets its rules through Garage's admin API
  (`pkg/storage/garage`). `.env.example` has the settings and
  `docs/deploy.md`, "Files in Garage", how to move the files a machine
  already has. Staging runs it in place of SeaweedFS, and the integration
  tests start it. `S3_FORCE_PATH_STYLE` and `S3_PUBLIC_ENDPOINT` are new
  settings, and the S3 store signs upload URLs for phase 5's uploads.
- **The bucket in the backups.** With `STORAGE_TYPE=s3`,
  `scripts/backup.sh` also archives every object of the app's bucket
  (`kiflet_<time>_objects.tar.gz`), encrypted and copied off the machine
  like the rest, and `scripts/restore.sh` takes it as a third archive and
  makes the bucket the same as it. Files kept in S3 weren't backed up
  before. Prometheus reads Garage's own figures.

- **The event outbox** (`docs/migration.md`, phase 2). Two tables for the
  move to RabbitMQ: `event_outbox`, where a change will write the events
  others must hear about in its own transaction, for a relay to publish,
  and `processed_messages`, where a consumer records what it has handled
  so a message delivered twice does nothing the second time. Nothing
  writes to them yet. Retention keeps sent events three days and handled
  messages seven.

- **The plan for three codebases.** `docs/architecture.md` (a Go modular
  monolith run as API, realtime, worker, scheduler and relay processes
  over RabbitMQ and Redis; the Next.js web app; the Expo driver app with
  SQLite; deployment on VMs; capacity at 20,000 drivers) and
  `docs/migration.md` (six phases from today's single application).
  Kiflet/web and Kiflet/mobile each have their own architecture and
  migration documents for their phases. `ROADMAP.md`'s "One codebase"
  decision is replaced, and screen-off tracking points at the Expo app.

- **Support by phone and Telegram.** `SUPPORT_PHONE`, `SUPPORT_TELEGRAM`
  (a username) and `SUPPORT_HOURS` add those ways to reach support to the
  Help page, beside the email address. Each is left off when not set.

- **Positions are stored in batches.** A tracking worker takes up to 500
  phones' syncs at a time and writes them in one transaction, instead of one
  or more for each phone. A sync that can't be written is tried again
  alone, for five minutes before it is parked (it was 50 seconds, shorter
  than a database's failover).
- **Lighter live updates.** Where trucks have moved to goes to a company's
  dashboards in one `locations` message every five seconds, in place of one
  message for each phone's sync; status changes and alerts still go at once.
  With RabbitMQ, an instance is sent only the updates of companies with a
  dashboard open on it. Positions a phone saved while offline no longer move
  its truck back on an open map.
- **Cheaper checks for long stops and wrong directions.** Each truck's row
  in `driver_positions` now says where it has been standing and since when,
  kept as positions are stored, so the minute's checks no longer read hours
  of every truck's positions. A stop is measured from where the truck came
  to stand. The public tracking page finds a load's place from the same row.
- **Codes don't wait behind other texts.** Sign-in codes and passwords have
  a queue and a sender of their own (`notify.code`), and each sender has four
  texts on their way at a time instead of one. Texts to one phone still go in
  the order they were written.
- **Lighter syncs.** A sync no longer loads all of the driver's loads to
  check a few positions, nor all of the company's vehicles to name one
  truck, nor looks through every company's open alerts for the driver's.
- **Searching shipments takes half the time,** and one part of the hourly
  data retention failing no longer keeps the others from running.
- **Notifications on drivers' phones** (phase 3, M5):
  `POST /api/v1/driver/push-token`, and pushes through Expo for a new load,
  a change, a cancellation and a message from the office, in the driver's
  language and without the customer's name, for as long as the driver is
  signed in on the phone. Off in production until `PUSH_PROVIDER=expo`.
- **Positions take half the space, and are stored once.** A row of
  `tracking_events` with its indexes is 244 bytes, from 526. Positions a
  phone sends again because the answer was lost are no longer stored twice:
  their times come out a moment apart, which the old key took for new ones.
- **The driver app's versions** (phase 3, for Kiflet/mobile's M6):
  `DRIVER_APP_MINIMUM` and `DRIVER_APP_RECOMMENDED`. An app older than the
  minimum is answered `426 app_too_old` wherever it signs in or sends, and
  the config names both versions for each platform. The PWA is never too old.
- **Each phone's health.** The app says with each sync which phone it is on,
  what the phone allows, whether it is recording the trip and what is waiting
  (`device`, in `SyncRequest`). It is kept for each phone (`driver_devices`)
  and shown on the driver's page. The office is alerted when a trip on the
  road hasn't been recorded for ten minutes, unless the driver has turned
  sharing off, and the alert resolves itself.
- **Reports from drivers' phones**: `POST /api/v1/driver/diagnostics` keeps
  the app's own log for support to read from the driver's page, twenty for
  each driver and for 30 days.

- **Alerts on what the audit found unwatched.** Grafana now emails when
  messages are parked in a RabbitMQ queue, when a queue hasn't emptied for 15
  minutes, when events aren't published or RabbitMQ takes no positions, when
  Postgres or a process runs out of connections, when the last backup is more
  than 28 hours old, and when Prometheus can't reach a part of the system.
  The alert on stopped jobs had missed the long-stop check. A test checks
  that every rule names metrics the app has, and staging's that Grafana can
  evaluate them all.
- **`kiflet parked`** counts the messages each RabbitMQ queue has given up
  on, and `kiflet parked retry <queue>` puts a queue's back once the cause
  is fixed (`docs/deploy.md`, "Parked messages").
- **Database settings** (`docs/deploy.md`, "Database connections"):
  `DB_MAX_CONNS`, how many connections a process opens, was fixed at 20, and
  production's Postgres ran with its image's settings for a laptop. It now
  has 512 MB of shared buffers and takes 200 connections, each a setting.
  The first deploy of this restarts Postgres.

### Changed

- **`architecture/` describes the system as it is now,** not as the audit of
  25 December 2026 found it. All eleven diagrams were checked against the
  code: pushes read the events, screens ask again only for the parts that
  changed, and the modules show the 46 tables they and the platform own. The
  audit's test was run again: with 12,000 trucks, one worker stores 1,300 to
  1,800 syncs a second (17 to 106 before), no position waits more than 28
  seconds, and one takes 241 bytes (526). Its README says what became of each
  finding. `docs/architecture.md` and `ROADMAP.md` have the same figures.
- **One package gets queued texts, email and webhooks to their senders**
  (`internal/platform/work`), where each of the three had its own copy of
  the loop, the wake-up and the hand-off to RabbitMQ. Nothing changes in how
  or when they are sent.
- **The fleet module is rewritten** (`docs/rewrite.md`, step 5), the first of
  the modules and the pattern for the rest: vehicles, their papers and the
  reminders of them, and the drivers' profile. Its rules are apart from its
  use cases, one file each, and it has its own operations of the API. The
  drivers' pages and accounts follow the identity module. What clients
  see and the database keeps is the same, but for one thing: a parameter of
  the vehicles' list sent twice (`?tab=all&tab=road`) is refused, where the
  first was taken.
- **The notify module is rewritten too** (`docs/rewrite.md`, step 5), and has
  the words of the texts about a load, which were in
  `internal/service/notify.go`. What an event means for a driver, and what a
  push says of it, are rules of their own, tested without a database. Nothing
  a customer or a driver reads changes.
- **The audit and tenancy modules are rewritten** (`docs/rewrite.md`, step 5).
  A company has a type of its own, without billing's columns; changing its
  settings and suspending it are tenancy's, and the words for what is recorded
  and what a record says changed are audit's, each with its operations of the
  API. What clients see and the database keeps is the same, but for this: a
  parameter of the audit log sent twice (`?after=x&after=y`) is refused, where
  the first was taken; suspending a company and recording it are one
  transaction; and a value that can't be kept in the log is said in the
  server's, where it was left out in silence.
- **Signing in is rewritten, in the identity module** (`docs/rewrite.md`,
  step 5): signing in and out, sessions, codes, links by email, forgotten
  passwords and PINs, choosing a new one and giving a temporary one, with
  their part of the API (`internal/modules/identity/http`). The API is as it
  was. A new password or PIN, its entry in the log and the end of the other
  sessions are now one transaction wherever they happen; the link in an email
  resets the password of an operator whose own company is suspended, as a code
  already did; and a fault while a PIN is reset is told as one, not as a wrong
  code.
- **So are signing up, the office's team and one's own details**
  (`docs/rewrite.md`, step 5), with the dashboard's frame (`GET /me`) and who
  sees which page. Opening, changing and closing an account is one thing
  (`identity/app.Accounts`), which the drivers' pages use too. What clients see
  and the database keeps is the same, but for this: the team's search sent
  twice (`?q=a&q=b`) is refused, where the first was taken.
- **The drivers' pages and accounts are in the fleet module**
  (`docs/rewrite.md`, step 5): the roster, a driver's page and their phone's
  state, adding and changing them, deactivating them and letting them back in,
  a new PIN, and removing the details of one who left. Fleet asks identity for
  the account, and keeps the vehicle and the licence. How lately a phone was
  heard from is a rule of driversync. What clients see and the database keeps
  is the same, but for this: the roster's `q`, `tab` or `page` sent twice is
  refused, where the first was taken; somebody of the office is "Driver not
  found." wherever a driver is asked for, where some said "Not found."; a
  driver whose position or phone can't be read is an error, where the page left
  it out in silence; and a change of both the vehicle and the licence raises
  the driver's version by one less.
- **The proof module is rewritten** (`docs/rewrite.md`, step 5), and has the
  proofs themselves now, not only the files that the apps upload first:
  recording a delivery, holding it for review when the office changed the load
  meanwhile, accepting and dismissing one, and its pictures. Who may read them is
  asked in one query that names the company and the load. A picture of a refused
  delivery that can't be deleted is now said in the log, and one that fails
  half-way through is cut off, as a document is. Clients see no difference.
- **The tracking module has the positions** (`docs/rewrite.md`, step 5): what the
  phones send, stored in batches and told to the dashboards every five seconds; the
  trail of a load, the list of its positions and their file; the fleet map; and the
  tables of the days. What may be a real position, when a truck is standing, which
  part of a driver's day is a load's trip and where a trail has a gap are rules of
  their own, apart from the database. What the dashboards are told while they are
  open is written in one place (`internal/platform/live`). Clients see no
  difference.
- **The customer module is rewritten** (`docs/rewrite.md`, step 5), and answers
  its own operations: tracking a load, listing a phone's loads and confirming a
  delivery, with what went wrong in the language of the page. Clients see no
  difference, except that a body that isn't JSON is refused before the link it
  was sent to is looked for.
- **The messaging module has the messages to every driver** (`docs/rewrite.md`,
  step 5): who is on the road, what was sent, and sending one. It publishes
  `broadcast.sent`, and the drivers' feed listens for it like it does for what
  happens to loads, where sending a message used to write the feed itself.
- **The driver app's sync is in the driversync module** (`docs/rewrite.md`,
  step 5), with the app's configuration and the reports that drivers send from its
  Help. Taking in what a phone sent, reading what it should hold, and its feed and
  its state are apart now, and what a phone's clock means, when a cursor can be
  carried on from and why an item is refused are rules of their own. The cursors
  that phones hold stay good. An error in closing the alert of a driver not heard
  from, or in reading the driver's company or usual vehicle, is no longer passed
  over in silence. Clients see no difference.
- **The router is `internal/http/server`** (`docs/rewrite.md`, step 7, the last):
  `internal/web` is gone. Who may call each address is read in one place, by
  audience; who is calling, the limits and the live socket are each a file of their
  own. The compiler now checks that every operation of the specification is
  implemented, and no folder is excused from the linters any more. Every address,
  answer and limit is as it was. The driver app's files have moved with it, to
  `internal/http/server/static/driver`.
- **What the modules stand on is up to the rules** (`docs/rewrite.md`, step 6):
  `pkg`, `internal/platform`, the provider sandbox and the demo data. Long files and
  functions are split by what they do, the clock and the context are handed in, what
  nothing used is gone, and no error is dropped without a reason beside it. A message
  that RabbitMQ can't be told is done ends its connection and is reported; before, no
  one heard of it. The providers' contracts, the messages, the backups' format and the
  demo data are as they were.
- **The support, reports and data modules** (`docs/rewrite.md`, step 5): a
  company's questions and their answers; the figures, the overview and how the
  system runs; and a company's download, the removal of people's and customers'
  details, and deleting a company. Each module removes its own part of what is
  removed. The timed jobs are a list in `internal/app`, run by
  `internal/platform/jobs`, and the events that wait for RabbitMQ are
  `internal/platform/events`'. `internal/service`, `internal/db` and
  `internal/model` are gone: every rule and query is in the module it belongs to.
  A file that can't be deleted from storage is no longer passed over in silence.
  Clients see no difference.
- **The billing module has what companies pay for** (`docs/rewrite.md`, step 5):
  the plans, choosing one, renewing it, turning that off, invoices, paying them,
  what the providers report, the texts beyond a month's allowance, the reminders,
  the operator's side and the pages that play a provider while payments are
  simulated. What a choice of plan comes to, when a period runs, what a company
  owes and may still do, and the words of every email are rules of their own, apart
  from the database, so each case is one line of a test. A provider that can't be
  reached, when noting that fails too, and an offer whose open invoice can't be
  read are no longer passed over in silence. Clients see no difference.
- **The integrations module has API keys and webhooks** (`docs/rewrite.md`, step
  5): making, revoking and recognising a key; a company's webhooks; what each was
  sent, sending it again, and the sending itself. Which changes to a load are sent,
  how a message is signed, when it goes again and which addresses are the server's
  own are rules of their own, apart from the database and the network. The leases
  that texts, email and webhooks are sent under are one piece of code now
  (`internal/platform/work`). When a webhook can't be written, the change it is
  about fails with that reason: it failed before too, with another. Clients see no
  difference.
- **The alerts module has what the office is told of** (`docs/rewrite.md`, step
  5): what happens to a load that the office should know of, and what of it that
  settles; the checks, every minute, for what nobody reports; the papers that run
  out and the texts that do; the list, the company's rules, and who gets a copy by
  email or text. What each change means for the alerts, and what every alert says,
  are rules of their own, apart from the database. When an alert can't be raised, or
  those who get a copy can't be read, the change that raised it now fails with that
  reason: it failed before too, with another. A database that doesn't answer while
  someone's alerts are being chosen is an error, where it was "Person not found."
  Clients see no other difference.
- **What the office does with a load is in the shipments module**
  (`docs/rewrite.md`, step 5), the first of its three parts: booking one, from
  a form or a file, changing what was booked, the estimate, giving loads to
  drivers and taking them back, and reopening one that was cancelled. What
  makes a booking right, and who and what may carry a load, are rules of their
  own, apart from the database. Amounts are read and written in one place
  (`internal/platform/money`). What clients see and the database keeps is the
  same, but for this: a parameter of the estimate or of the booking form's
  options sent twice is refused, where the first was taken; a body that isn't
  JSON is refused before anyone looks for the load it is about (400, where a
  load that isn't there was 404); and a vehicle whose ID is all zeroes is
  refused, where the load went without one.
- **A load's page is in the shipments module** (`docs/rewrite.md`, step 5), the
  last of its five parts: what the page sums up, its history in the office's words,
  the waybill, and for a company's own systems a load and its history. The proofs
  shown on it are the proof module's type (`proof.Delivery`), and why one was held
  is said there. Clients see no difference, but that a history whose drivers' names
  can't be read is an error, where it called each of them "a driver".
- **A load's documents and charges are in the shipments module**
  (`docs/rewrite.md`, step 5), the fourth of its five parts: keeping a file with a
  load, showing it, removing it, and what the customer is charged. A document's
  file that can't be deleted from storage is now said in the log, and a download
  that fails half-way is cut off, as the spreadsheets are, unless it is the
  browser that left. Clients see no difference.
- **The list of loads is in the shipments module** (`docs/rewrite.md`, step 5),
  the third of its parts, now five: the board with its tabs and filters, the
  plain list for a company's own systems, the spreadsheet of every load, what the
  list can be narrowed by, and the views people save. The overview shows its first
  loads the same way. What the files people download have in common is in one
  place (`internal/platform/spreadsheet`), and an answer that fails once it has
  begun is cut off in one place (`internal/http`, `Unfinished`). Clients see no
  difference, but that a parameter sent twice is refused, where the first was
  taken.
- **How a load gets on is in the shipments module** (`docs/rewrite.md`,
  step 5), the second of its three parts: the statuses that the office, the
  driver's app and the driver's texts give it, its delivery, cancelling it, and
  the notes and messages about it. The three ways to move a load are one use
  case, in which who asks decides what may follow what; what a phone sends late,
  or after its driver's texts, is a file of its own. Clients see no difference,
  but that a body that isn't JSON is refused before anyone looks for the load it
  is about (400, where a load that isn't there was 404).
- **Texts and email are in the notify module** (`docs/rewrite.md`, step 5):
  queueing them within a company's limits, sending and trying again, the
  provider's reports, the texts drivers send, and the page that lists them
  move from `internal/service/sms.go` and `mail.go`, and their handlers from
  `internal/web`. Whether a message holds a secret now follows from what it is
  for, where each caller used to say so. What clients see and the database
  keeps is the same, but for two things: `page` or `per_page` sent twice to the
  texts' list is refused, where the first was taken, and a database error in
  finding whose number a text came from is answered as one, where the sender
  was taken for a stranger. Errors in storing what became of a message were
  dropped and are now logged.
- **`internal/http` has what every operation shares** (`docs/rewrite.md`,
  step 3), once each: the shape of answers and errors, `Idempotency-Key`,
  `ETag` and `If-Match`, and the server generated from the specification, to
  which the operations move module by module, beside those that haven't. The
  Go types tell `null` from a field left out in a partial update. Nothing a
  client sees changes.
- **`cmd/server` has a file for each command, and `internal/app` a function
  for each thing it builds** (`docs/rewrite.md`, step 3): the connections,
  the providers, the modules, and the background loops of each role. What
  they do is as it was.
- **The settings come in groups** (`docs/rewrite.md`, step 3):
  `cfg.Database`, `cfg.SMS`, `cfg.Storage` and the rest, a file for each,
  which loads and checks it. The environment variables, their defaults and
  what a wrong one is told are as they were.
- **One transaction type** (`docs/rewrite.md`, step 3): `Pool.InTx` runs a
  function with a `*database.Tx`, which is the connection to write on and
  keeps what runs just before the commit and after it. It replaces
  `afterCommit`, `events.Tx` and `events.Scope`. An event is always
  published in a transaction now, as every one already was.
- **Plain types from the database** (`docs/rewrite.md`, step 3): sqlc gives
  IDs as `uuid.UUID`, times as `time.Time` and what may be missing as a
  pointer, set once for every module in `sqlc/sqlc.yaml`. The conversions to
  and from `pgtype` are gone from the hand-written code, but for decimals.
  Answers, stored rows and queued messages are as they were.
- **When a row was made and last changed is never missing**: the columns of
  users, vehicles, companies, sessions, sync and the audit log that say so
  are `NOT NULL` now. Nothing wrote NULL to them; a migration says it.
- **The logs are written by the standard library** (`docs/rewrite.md`,
  step 3): `pkg/logger`, on `log/slog`, replaces zerolog. The fields keep
  their names. New: every line of a request has its `request_id` and
  `trace_id`, not only the last; the values of passwords, PINs, codes and
  tokens are hidden wherever they are logged; and `time` has fractions of a
  second. Four messages are constant now, with what varied as a field:
  `the server is running` (`app`), `stand-ins: …` (`for`), `retention`
  (`removed`) and `setting up storage` (`step`). On a terminal the log is
  plain `key=value` text, without colours.
- **No caches in Redis** (`docs/architecture.md`, section 7): the plan had
  sessions, companies and positions kept there. Measured with 12,000 trucks,
  they would save Postgres 8% of a core, and could be out of date. Redis
  keeps the request limits.
- **The drivers' report counts each driver's problems in one pass**, not by
  reading the company's history again for every driver. With a year of 5,000
  loads the reports page answers in 50 ms, from 120.
- **Too many codes has a code of its own.** When a number has asked for too
  many codes, or the day's budget of them is spent, the API's error code is
  now `too_many_codes` or `codes_paused`, not `plan_limit`, which is about
  a company's plan. The status is still 402.
- **The dashboard, the operator's pages and the public pages have
  Kiflet/web's look**, an exception to the freeze agreed on 2026-12-24, so
  that people see one look while the pages move there. Commercial-plate
  green and white instead of beige and black, by day and by night; Barlow,
  with Barlow Condensed for headings, figures, plates and tracking numbers,
  and Noto Sans Ethiopic for Amharic, instead of Geist; the ቅ plate as the
  logo and the tab's icon. Each status has its own shape as well as its
  colour. Yellow is only for what is late or due: an open invoice, a
  simulated provider, a temporary password and a ticket waiting for an
  answer are outlined, and a job that fails or a delivery recorded away
  from its address is red. A status is legible on paper, where browsers
  leave backgrounds out. The pages show and do what they did, and the
  driver PWA keeps its look.
- **The driver config has the app's settings** (`docs/migration.md`,
  phase 3, M4), so they can be tuned by a deploy rather than a release of
  the app: `gps` (today's rules from the PWA's `gps.js`: 75 m, a position
  a minute and at least every 5 minutes, parked after 10 minutes, battery
  saver under 20%), `photo_max_px` (1280) and `photo_quality` (0.6),
  `sync_interval_s` (60) and `sync_interval_saving_s` (300),
  `sms_commands` (`ET {ref} 3` for arrived, from the codes the server
  reads) and `sms_fallback_after_s` (15 minutes), from
  `driversync.DefaultSettings`; and `map_styles`, the MapLibre styles
  named by the new `MAP_STYLE_URL` and `MAP_STYLE_DARK_URL`, absent until
  they are set.
- **The driver config has the moves in order, the driver's words and an
  ETag** (`docs/migration.md`, phase 3, M3). `transitions` lists a
  driver's next step first (arrived from in transit; the office's stay in
  lifecycle order), and `moves` gives each status's buttons, main one
  first, with the code of their words: `resume` for back on the road, and
  recording the delivery first once arrived (`shipments/domain.DriverMoves`).
  `labels` has the driver's words for every status, reason, priority,
  move, refusal, removal and held delivery, in English and Amharic; the
  removals' words are new. The config's `ETag` is a hash of it, answered
  `304` to `If-None-Match`, and each sync names it as `config_etag`.
  `pod_from` comes from `CanRecordDelivery`, as the transition rules do.
- **The sync's refusals have stable codes** (`docs/migration.md`, phase 3,
  M2), the ones the app chooses its words by: `cancelled` (a move made
  after the office cancelled the load), `reassigned` (the load is another
  driver's), `stale` (the office changed it after the move was made, or
  the move no longer fits), `held_for_review` (a delivery kept for the
  office), `not_found`, `invalid` and `server_error`, in place of the
  error kinds. A paused company's driver gets `403 tenant_suspended` (an
  API key too), and a request too large `413 too_large`, also when it is
  only too large unzipped: a gzipped sync was cut short at 32 MB and
  answered as bad JSON.
- **The public API's shipments and webhooks take the conventions**
  (`docs/migration.md`, phase 2, step 6). A shipment's `status`,
  `status_reason` and `priority`, and an event's `from_status`, `to_status`
  and `reason`, are `{code, label}`, the label the office's words in the
  language of `Accept-Language` (English or Amharic; the webhooks' in
  English). A shipment has its `actions` (`update`, `assign`, `unassign`,
  `cancel`, as its status allows, from `shipments/domain.Actions`) and its
  `version`. Priorities have words in both languages. The breaking change
  is listed in `api/breaking-accepted.txt`, whose new `webhooks:` line
  leaves the webhooks out of `make api-breaking` (oasdiff can't list a
  webhook's change): no company integrates yet.
- **The public API's `openapi.json` is generated** from
  `api/openapi/v1.yaml` (`docs/migration.md`, phase 2, step 6): `make api`
  writes its public operations, the webhooks and the components they use,
  with the `public` tag's text as the description (`api.Document`,
  `apisurface -document public`). It is what was written by hand, and it
  now lists `GET /openapi.json` itself. CI fails when it isn't current, as
  does `TestOpenAPIIsThePublicPart`.
- **The API's errors take the conventions** (`docs/migration.md`, phase 2,
  step 4). Codes are lowercase snake case (`validation_error`,
  `not_found`, `rate_limited`; they were upper case) and open: the
  specification lists them without an enum. `field` became `fields`,
  every invalid field at once with its message; booking a shipment names
  them all (the dashboard's form still shows the first). Each error has
  its `request_id`, and every answer an `X-Request-Id`, the caller's own
  when it is a short token. A 429 has always had `Retry-After`; the
  specification says so now. The breaking change to the public and driver
  operations is listed, with its reason, in `api/breaking-accepted.txt`,
  which `make api-breaking` reads: no company integrates yet, and the PWA
  ships with the server.
- **The providers' callbacks moved to `/api/callbacks`** (`docs/migration.md`,
  phase 2, step 5): the SMS gateway's `/api/callbacks/sms/inbound` and
  `/sms/status`, and each payment provider's `/api/callbacks/payments/<code>/…`,
  out of `/api/v1`, which is the API and its specification alone. The
  sandbox, telebirr's notify URL, `.env.example`, `SECURITY.md` and
  `docs/deploy.md` follow. No provider had been given the old addresses.
- **A shipment's change carries its company** (`docs/migration.md`,
  phase 1, step 11; audit D9). The texting subscriber read the company
  again inside every transaction that changed a shipment. A transaction
  now reads its company once (`tenantIn`, kept in the transaction's
  scope), and each change it records carries it on the event, so the
  subscribers that run within it look nothing up for it. This completes
  phase 1 but for the release that drops the old columns.
- **One catalogue of words for codes** (`docs/migration.md`, phase 1,
  step 9; audit D8). `internal/platform/text` holds the office's and the
  driver's words for every code, beside the customer's. That covers
  statuses, reasons, roles, alert types, why a delivery was held, invoice
  and payment states, the driver's moves (the PWA's buttons) and the
  sync's refusal codes (`driversync.Refusals`, for phase 3), in English
  and Amharic. `text.Label(lang, audience, kind, code)` reads them, with
  the office's words where an audience has none of its own.
  `StatusLabel`, `ReasonLabel`, `RoleLabel`, `AlertLabel` and the held
  messages now read the catalogue instead of their own maps.
  `TestEveryCodeHasWords` fails on a code without words. The driver's
  Amharic comes from the PWA's `text.js`. The office's Amharic is new and
  goes to the native speaker's review (ROADMAP).
- **Delivery media in `pod_media`** (`docs/migration.md`, phase 1, step 6;
  audit D6). Each stored file of a proof of delivery is a row: the
  signature at position 0, the photos after it, with its key, type, size
  and MD5, and when and where it was taken when the app says (the PWA
  doesn't; Kiflet/mobile's uploads will). Signatures were already files.
  The shipment page, the review of held proofs, the receiver's
  confirmation page, the data export, anonymising and company deletion
  read it; `/media/{n}` keeps its numbering. Existing proofs are filled in
  by the migration, without size or MD5. `signature_url` and `photo_urls`
  are still written for a release, for a rollback, and then dropped.
- **Money in santim** (`docs/migration.md`, phase 1, step 4; audit D4). A
  load's cargo value and its charges are kept in whole santim
  (`cargo_value_santim`, `amount_santim`), as billing is, instead of birr
  with two decimals in floating point on the way. Forms and the import
  take birr as typed, with commas and at most two decimals, and refuse
  more; the pages and exports show birr as before. **The public API's
  cargo `value_etb` (a number of birr) is now `value_santim` (an integer
  of santim)**: no company uses the API yet. The old columns stay, unread,
  for a release, so a rollback finds them.
- **The tenant in every reference** (`docs/migration.md`, phase 1, step 2;
  audit D2). Each of the 39 references between companies' tables is now
  `(tenant_id, x_id) REFERENCES x (tenant_id, id)`, so the database
  refuses a row pointing at another company's, where before only the code
  kept them apart. Deletes do as before; a `SET NULL` clears only its
  column. `broadcast_recipients` gains `tenant_id`. The four references
  the platform's operators make across companies (the audit log's user,
  an invoice's maker, a payment's recorder, a support answer's author)
  stay on the ID. `TestReferencesCarryTheTenant` fails on a new
  reference without the tenant.
- **The driver sync reads a change feed** (`docs/migration.md`, phase 1,
  step 1; audit D1). Every change a driver's phone must hear of writes an
  entry in `driver_feed`, in the transaction of the change, numbered in
  that driver's own sequence: a load that changed or was taken away (with
  the reason: `reassigned`, `unassigned` or `cancelled`), a note from the
  office, a message to every driver. A sync sends what the entries after
  its cursor name, each load once as it is now, instead of every load
  touched in the last week; a change whose transaction committed after a
  sync began is no longer missed. The cursor is an opaque string, and
  the profile is sent only when it changed. A cursor that can't be
  carried on from (missing, another driver's, older than the 30 days the
  feed keeps, or a timestamp from a PWA loaded before this) gets a full
  download (`full`), which the PWA now honours. The new driversync module
  owns the feed; the load test syncs from a cursor, as phones do.
- **The plan, revised after an audit** (`docs/audit-2026-11-19.md`):
  backend first. `docs/migration.md` is rewritten in new phases: the data
  and the flow (a change feed for the driver sync, the tenant in every
  reference, santim, delivery media, versions and idempotency keys, one
  catalogue of words), then one versioned API, `/api/v1`, for every client
  with one OpenAPI specification, then the driver's part of it with
  Kiflet/mobile and the web's with Kiflet/web. `docs/architecture.md`
  (section 11 rewritten: the API, its conventions and the driver sync)
  and `ROADMAP.md` follow. The Go pages and the driver PWA are frozen:
  fixes, and what the pilot needs. `main` is protected again, now in all
  three repositories, and private vulnerability reporting is on.
- **PostgreSQL 17** (PostGIS 3.6), from 15, in development, production,
  CI and the tests. Its data is in a new volume (`postgres17-data`; in
  development `postgres17_data`), so the old one is untouched:
  `docs/deploy.md`, "Upgrading PostgreSQL", moves production's data
  across with a backup and a restore, and in development `make seed`
  fills the new one.
- **GPS positions partitioned by day.** `tracking_events` is now one
  table per UTC day, made a week ahead by an hourly job (on the health
  page as "Days of GPS positions made ahead"). Retention drops a whole
  day at 90 days instead of deleting its rows, which leaves nothing for
  vacuum. The migration moves the existing positions across. A position
  is now told apart by its device, client ID and time together, which a
  phone sending it again repeats, so retries still store nothing twice.
  The index on positions' coordinates is gone: no query used it.

- **A new dark theme.** Night is now a neutral dark grey instead of a teal
  one, in the dashboard, the public pages and the driver app: surfaces
  lighten as they rise, text is off-white, buttons are the light theme's
  ink inverted, and the status colours are toned down so they don't glare
  on a dark screen. Every text colour is at least 4.5:1 against every
  surface (WCAG AA).
- **The road a truck took, on the maps.** Picking a load on the overview's
  map draws its truck's GPS trail so far, then a straight line for the
  rest of the way; it was a straight line from the pickup before. On the
  overview and a shipment's page, a stretch where the phone sent nothing
  for over 20 minutes while the truck moved (the app was closed, or no
  signal) is dashed, with how long, rather than drawn as road driven.
- **Demo trails along the roads.** `make seed` gives every demo trip,
  delivered ones included, a GPS trail along the real road (through Adama
  and Awash to Djibouti, for one), not a straight line, and none at all
  for the delivered ones before.
- **The driver app in the dashboard's look** (the redesign, part 9). The
  same colours (Desk, and Night in dark mode), the Geist font, bundled so
  it works offline, the dark mark in place of the blue one, and the
  dashboard's status badges, buttons, fields and cards, kept at the
  driver app's larger sizes for one hand and bright sun. The app's icon,
  the browser's colour around it and the mini-map's markers follow.
  Drivers see it the next time the app starts after downloading it.
- **The maps in the theme's colours.** Routes, the truck's area, the start
  and a delivery on the dashboard's and tracking page's maps now use the
  palette (and Night's in dark mode) instead of a fixed blue; so does the
  browser tab's icon.
- **The public pages redesigned** (the redesign, part 8).
  - **Tracking**: the carrier first, then the status, the expected time,
    the distance left by road and where the truck was last seen; when
    each stage was reached; the delivery's details, what happens on
    arrival, and a button to call the carrier beside the map.
  - **Sign in**: a choice of phone or email, which only changes the field;
    links for drivers, new companies and customers below.
  - **Find my shipments**: a box for a tracking number under the phone
    form.
  - On a phone, the public pages' header fits on one line.
- **The company's pages redesigned** (the redesign, part 7).
  - **Help**: answers to common questions by topic, with a search that
    narrows them as you type, then your questions to the Kiflet team and
    how to reach support.
  - **Team**: members, those invited who haven't signed in yet (resend or
    cancel), and former staff, with a search; the invite form and what
    each role can do beside them.
  - **Settings**: in sections with a menu beside them, the customer texts
    as switches, and a preview of the text a customer gets, in the
    language chosen, with how many SMS it costs.
  - **Billing**: the plan's price first, this month's numbers, the
    invoices as a full table, and how to pay and what the invoice says
    beside them.
  - **Reports**: the six numbers in one row, and on-time bars by route.

- **Alerts redesigned, with rules** (the redesign, part 6). A company sets
  when it is alerted: problems reported by drivers, running late (by how
  much), phone offline (for how long), a long stop outside a town (new) and
  leaving the route (by how far), each of which can be turned off. An
  alert is resolved with a note of what was done, and the page lists what
  was resolved today and by whom. An administrator chooses who also gets
  alerts by email or SMS, every alert or problems only. The office's
  "customer reported a problem" alerts now offer to text the customer, as
  they were meant to.
- **Drivers and vehicles redesigned, with their papers** (the redesign,
  part 5). A driver has a licence expiry date, and a vehicle its insurance
  and annual inspection (ቦሎ) dates. The office is alerted 30 days before
  each, and critically once it has passed; recording the new date resolves
  it. A driver whose licence has run out can't be given a trip. The drivers
  page has tabs (on a trip, available, off duty), each driver's current
  load and where their phone was last heard from; the vehicles page has the
  fleet at a glance and "papers due in 30 days". A driver can be texted a
  reminder to renew. The dates are in the company's export. Alerts can now
  be about a vehicle.
- **A shipment's documents and charges** (the redesign, part 4). Two
  tabs on a shipment's page. **Documents** keeps files with a load (the
  signed waybill, customs papers, invoices), up to 10 MB each, PDFs and
  photos only, checked by their content; only the company sees them.
  **Charges** lists what the customer is charged, line by line with a
  total, discounts as negative lines. Both are in the company's export.
  The keeping period removes documents with the customer's other details,
  while charges stay for reports.
- **Booking redesigned, and pieces on a load** (the redesign, part 3).
  The booking form is in sections (customer, route and pickup, load,
  driver and priority) with a summary beside it that follows what you
  type: the distance and time on the road (from your own past trips on
  the route when there are enough), when it would arrive, and how full
  the chosen truck will be. A load can say how many pieces it is, such
  as "152 bales": on the shipment's page, the waybill, the list, both
  exports, the CSV import, the API (`cargo.pieces` and `cargo.unit`)
  and the driver app.
- **Dispatch pages redesigned** (the redesign, part 2). The overview
  opens on the date, the figures with icons, the map, what needs
  attention (with buttons to call the driver or customer) and a shipments
  board in tabs: on the road, needing attention, waiting for a driver,
  delivered. Each load shows how far along its route it is. The shipment
  list has counts on its tabs, search and filters in a toolbar, a
  progress column and a menu on each row. A shipment's page has a strip
  of the stages it has passed, the distance left, its speed and where it
  was last seen, with its history and messages in an Activity tab, and
  the driver, customer and load beside it.
- **A new look for the dashboard** (the redesign, part 1). A dark side
  menu with the company at the top and your account at the bottom, a top
  bar with where you are, search (press `/`) and alerts, and a footer on
  every page. Buttons, fields, tables, tabs and status badges follow the
  new design throughout, in the Geist typeface (served from Kiflet itself),
  and dark mode has its own palette. The pages themselves are redesigned
  in the parts that follow.
- **Restoring to the minute** (the rest of audit O1). With
  `WAL_ARCHIVE=on`, Postgres archives every change; `scripts/ship-wal.sh`,
  from cron, encrypts it and copies it to the backup bucket, `backup.sh`
  adds a base backup, and `scripts/restore-pitr.sh` restores the database
  to any moment of the last two weeks. `fetch-backup.sh` brings the base
  and WAL back on a new machine. Staging archives, and the end-to-end
  tests restore to a moment between two sign-ups.
- **The app can run as two instances** (audit O4). `APP_REPLICAS=2`
  starts two behind Caddy, which keeps each client address on one of them
  so that the rate limits hold, and tries the other when one is down. Live
  updates now pass through Postgres, so a dashboard sees a change whichever
  instance made it, and instances starting together take turns at the
  migrations. Staging runs two. With one, nothing changes.
- **Dependencies updated**: the Go modules Dependabot proposed (pgx 5.13,
  chi 5.5, httprate 0.16, goose 3.30 and others), Alpine 3.24, and
  Prometheus 3.16, Grafana 13.3, rclone 1.76, Mailpit 1.33 and
  SeaweedFS 4.53 in the deployments.
- **The live map reads one row a driver** (audit O3). Each driver's
  newest position is kept in its own table as positions arrive, where
  the map used to search a week of them on every load. The migration
  fills it from the last week. A phone's saved positions now go to the
  database a thousand to a statement, not one by one. Nothing looks
  different.
- **The driver app is in modules.** Its 1,686 lines of `app.js` are now 19
  ES modules: the state, the text in both languages, IndexedDB, the
  server, the outbox and sync, settings, GPS, the router, the signature
  box, and one module per screen. They run as written, with no build
  step, and `index.html` preloads them all so start-up doesn't wait on
  one import after another. Nothing changes for drivers.
- **The driver app updates as a whole.** Its service worker used to fetch
  each file afresh whenever there was signal, so an update cut short on a
  weak signal could leave old and new files mixed. Now the server lists
  every file of the app with its SHA-256 in `/driver/build.json`. When the
  app starts, and hourly while it runs, the worker downloads a new version
  beside the old one and keeps it only once every file matches. The new
  version takes over the next time the app starts, or sooner when the
  driver comes back to the app with no form open. The app now starts from
  the cache at once, signal or not, where before it waited up to three
  seconds for the network.

### Added

- **Webhooks** (FR-047). An admin adds an address under **Settings →
  Webhooks** and chooses what it is told: a shipment booked, a status
  changed, a delivery, or a problem reported by the driver or the
  receiver. Each message is the shipment as the API sends it and what
  happened, signed as the Standard Webhooks specification describes, so
  any of its libraries can check it. A receiver that doesn't answer 2xx is
  tried again six times over about a day. Each webhook's page lists the
  last 30 days of messages with their answers, and can send a test, send
  one again, pause, take a new secret or remove the webhook. In
  production a webhook must be HTTPS on a public address, checked again
  as each message connects (`WEBHOOK_PRIVATE_TARGETS` allows others, for
  development).
- **A public API** (FR-046). A company's own systems can book, list,
  change, assign and cancel its shipments, read each one's history and
  where its truck was last seen, and list its drivers, in JSON at
  `/api/v1`. An admin makes keys under **Settings → API keys**, named after
  what uses them; a key shows once, only its SHA-256 is kept, and revoking
  it stops it at once. A key acts for the whole company under the
  dashboard's rules, texts included, and the shipment's history and the
  audit log record what it did under its name. Each key may make 300
  requests a minute. `/api/v1/openapi.json` describes every endpoint and
  field, and a test keeps it true to the code. Every plan has it.
- **Shipments can be booked from a CSV file** (FR-013). **Import CSV** on
  the shipment list takes a spreadsheet saved as CSV, up to 200
  shipments. Every row is checked as the booking form would check it and
  shown with what is wrong, before anything is booked; a file with a row
  that can't be booked books nothing, so it can be corrected and sent
  again whole. The page lists the columns and offers a template, and the
  list's own export can be edited and sent back: columns the import
  doesn't know are ignored. Commas or semicolons both work. Each
  shipment is booked as the form books it, texts included, and the audit
  log records the import. Drivers are assigned afterwards from the list.
- **A shipment can name its receiver** (audit W4). The booking form has
  a second, optional person: who takes delivery at the destination, when
  that isn't the customer who booked. Both get the booked, departed,
  delayed and cancelled texts. What belongs to the handover goes to the
  receiver alone: the arrival text, the driver's Call button and
  suggested names in the driver app, and the link to confirm receipt.
  The customer is told the delivery was made, with the tracking link.
  Either finds the shipment with their phone on `/track/phone`. The
  shipment page, the search, both exports and the waybill (Shipper and
  Consignee) carry the receiver, and the keeping period removes them
  with the customer. A shipment without one works as before: the
  customer receives. Texts double for a shipment with two people.
- **Customers can be written to in Amharic** (audit W1, the customers'
  half). Settings has a language for customers, English or Amharic. A
  company that chooses Amharic sends its customers Amharic texts, and
  their tracking and confirmation pages open in Amharic. Every customer
  page has a switch to the other language, and remembers the choice; the
  pages that belong to no company (`/track`, finding shipments by phone)
  follow the choice, then the browser's language. Dates stay in the
  Gregorian calendar, with the months spelled out. A text in Amharic
  holds 70 characters to a part, so most go as two or three parts of the
  allowance, and Settings says so. The words are in `internal/text`, one
  file to a language. **The Amharic was written without a native
  reviewer and needs one** before a company turns it on. The dashboard,
  the mail and the drivers' texts are still English only.
- **Backups leave the machine, encrypted** (audit O1). With `backup.env`
  (`backup.env.example` is the template), `scripts/backup.sh` encrypts each
  backup with age, to public keys whose private keys are kept off the
  server, and copies it to an S3-compatible bucket, which keeps it 90 days.
  It won't copy a backup that isn't encrypted. `scripts/fetch-backup.sh`
  brings one back from the bucket with neither `.env` nor a running stack,
  and `scripts/restore.sh` restores an encrypted one with `AGE_IDENTITY`,
  decrypting it before anything is replaced. `docs/deploy.md` has the
  set-up, restoring on a new machine, and the drill, which `make test-e2e`
  runs on staging. It now needs age.
- **A backup holds the machine's settings too**: `.env`, `backup.env` and
  `deployments/secrets/`, in a third file, `kiflet_<time>_settings.tar.gz`,
  so a new machine can be set up from the backup alone.

### Fixed

- **A change made during a sync waited for the next one.** What the
  driver recorded while a sync was under way, a status, a message or a
  delivery, stayed on the phone until the next regular sync, a minute
  later or five with battery saver. On a weak signal, where a sync with
  photos can take a minute, that would be often. It now goes as soon as
  the sync under way ends.
- **The signature box could drop the first stroke.** It measured itself
  on the first frame after the delivery form opened, and ignored a stroke
  begun before then. It now measures itself on the first touch if the
  frame hasn't come yet.

## 0.9.0 (2026-11-15)

The first tagged release. Kiflet isn't live yet: `1.0.0` comes with the
first paying customer.

**History was rewritten before the tag.** Every commit now carries the
right author name and a no-reply address, and the co-author lines are
gone. The files are exactly as they were, but every commit has a new hash,
so a clone made earlier has to be made again. The audit quotes the new
hashes.

### Added

- **A licence.** `LICENSE` says all rights are reserved: the code may be
  read, and nothing else, without written permission.
- `SECURITY.md`, on reporting a vulnerability and where to look for one,
  and `CONTRIBUTING.md`, on running, testing and changing the code.
- `docs/deploy.md`: production, monitoring, backups, staging and connecting
  the providers, moved out of the README.
- **The driver app is tested in a browser.** An end-to-end test runs it in
  headless Chrome against staging: signing in, starting a trip, and with
  the signal gone, a delivery form that survives a reload and a delivery
  sent once the signal is back. `make test-e2e` needs Chrome or Chromium
  for it, and skips it without one, except in CI.
- **More checks in CI.** `make lint` runs golangci-lint (errcheck,
  ineffassign, staticcheck and unused), parses every script with Node, and
  scans the whole history for secrets with gitleaks; CI runs it on every
  pull request. The integration job adds to each run's summary how much of
  `internal/service` and `internal/web` its tests cover. Dependabot
  proposes updates each week for the Go modules, the Actions and the images.

### Changed

- **One migration instead of 21.** `migrations/20261115000100_baseline.up.sql`
  holds the whole schema, and `git log -- migrations/` shows the migrations
  that built it. A database they built keeps its data and takes the
  baseline as done, since every statement in it can run again; a new one
  gets the same schema, line for line.
- **Everything moved out of `backend/`** to the repository root, which is
  now where `go.mod`, the `Makefile` and `.env` live and where every command
  runs. The development compose file and the sandbox's settings are in
  `deployments/dev/`; `make db`, `make sandbox` and `make run-sandbox` find
  them.
- The long documents moved to `docs/`: the requirements, the background,
  the manual test guide and the audit, which is now
  `docs/audit-2026-11.md`.

### Removed

- **The Twilio SMS adapter**, with `TWILIO_ACCOUNT_SID`, `TWILIO_AUTH_TOKEN`
  and `TWILIO_FROM_NUMBER`. Nothing used it and the provider sandbox never
  covered it. `SMS_PROVIDER` is `mock` or `ethiotelecom`; with `twilio` the
  app now refuses to start.
- Code nothing called: the live feed's per-driver and per-shipment rooms
  and its message types (the dashboard only ever had one feed for each
  company), and a handful of unused helpers.

### Fixed

- **A photo stored on disk is only kept whole.** Local storage ignored the
  error from closing a file it had just written, which is where a full disk
  can show up, and could keep half a photo. It now reports the error and
  removes the file.
- **Staging no longer hangs on start.** The job that makes the stand-in S3
  bucket could wait for ever on one call, holding up the app and CI. Each
  call now has five seconds, and `make staging-up` gives up after ten
  minutes.
- `TestRateLimits` no longer fails on a busy machine. When its requests run
  into a new clock minute, which resets the limiter's count, it runs again
  from the start of the next one.
- **Maps work in every build.** The map library (Leaflet 1.9.4) had never
  been committed: an ignore rule meant for Go's `vendor/` directory also
  matched `static/vendor/`. It was served on the machine the product was
  developed on and returned a 404 everywhere else, including CI, staging
  and any production image. It is in the repository now, a unit test fails
  when a page, script or stylesheet names a static file that isn't
  embedded, and the end-to-end tests request the library from staging.

### Renamed

The product is now called **Kiflet** (ቅፍለት, a caravan). Until this release
it was called Menged, a name another transport app in Ethiopia already uses.

Nothing behaves differently, but the name was in many identifiers, so an
installation made before the rename has things to move:

- **Compose projects** are `kiflet`, `kiflet-dev` and `kiflet-staging`.
  Compose names volumes after the project, so the new project starts with
  empty ones. Move a server's data with `scripts/backup.sh` under the old
  project and `scripts/restore.sh` under the new one; don't start the new
  project on top of it.
- **A deployment's `.env`** keeps what it says. Change `APP_NAME`,
  `MAIL_FROM`, `SUPPORT_EMAIL`, `ETHIO_TELECOM_SENDER_ID` and anything else
  there that carries the old name; `.env.example` shows the new values.
- **Backups** default to `/var/backups/kiflet` and are named
  `kiflet_<time>.dump`. `scripts/backup.sh` only prunes files with that
  prefix, so older backups stay until removed by hand.
- **The database** setting that permits purging the append-only tables is
  `kiflet.purge`. A migration recreates the trigger function for databases
  made before the rename.
- **Metrics** are `kiflet_*`. The Grafana dashboard and alert rules use the
  new names; history recorded under the old ones is not carried over.
- **The driver app** keeps its unsent work in a database whose name
  changed. Sync every phone before updating, or that work is lost.
- **In the browser**, a dispatcher's hidden columns and notification
  setting reset once.
- **The Go module** is `github.com/natnael-alemayehu/kiflet`, and the
  binaries are `kiflet` and `kiflet-sandbox`.
- **Demo logins** are at `kiflet.et`, with the password `kiflet-demo`.
