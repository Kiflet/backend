# Kiflet

**Shipment tracking and proof of delivery for Ethiopian trucking companies.**
A *kiflet* (ቅፍለት) is a caravan.

| The dispatcher's overview | The driver app |
|---|---|
| <img src="docs/images/dashboard.png" alt="The overview: today's counts of active, late and waiting shipments, a live map of the trucks between Addis Ababa and Djibouti, and the alerts that need attention, with what to do about each" width="640"> | <img src="docs/images/driver-app.png" alt="The driver app on a phone: two active shipments with their status, route and due time" width="260"> |

A dispatcher books a load and assigns a driver. The driver's phone keeps
working with no signal: status changes, signatures, photos and GPS positions
(taken while the app is open) are saved on the phone and sent when a network
returns. The customer gets an SMS with a
tracking link when the load leaves, is delayed, arrives and is delivered, then
confirms receipt with one tap. Each delivery is recorded with the recipient's
name, their signature, up to three photos and where the phone was. A delivery
recorded far from the destination is flagged.

It is built for the road between Addis Ababa and Djibouti, not for a city with
perfect coverage. Drivers with feature phones report by SMS instead
(`ET 7K3M 3` means "arrived").

## What's in it

| For | Where | What they get |
|---|---|---|
| Dispatchers, fleet managers, admins | `/app` | A live fleet map (positions come while the driver app is open) with filters and route lines; a shipment board that updates as drivers report, with tabs, filters, saved views, sortable columns and bulk assignment; booking with a town list or a dropped pin, with the load's weight and pieces, or many at once from a CSV file; each shipment's documents (waybills, customs papers, invoices) and charges; status overrides; messages to one driver or to every driver on the road; alerts (late, not collected, problem reported, driver quiet with cargo, a long stop outside a town, moving away from the destination, delivered, papers running out) under rules the company sets, resolved with a note, with browser notifications and copies by email or SMS to whoever the company chooses; each trip's GPS history; reports by period, driver and route, with CSV and PDF; printable waybills; team, driver and vehicle management, with driving licences, insurance and annual inspections (ቦሎ) reminded before they run out; an audit log; company settings and SMS preferences; a download of all the company's data; answers and questions to the Kiflet team on the Help page, with support by phone, Telegram or email; a light and a dark theme |
| Drivers | `/driver/` | An installable, offline-first web app in English or Amharic: today's loads, one-tap status updates, delay and problem reports with reasons, messages to the office, delivery capture (name, signature, photos, GPS) with a warning away from the drop-off, distance and direction to the drop-off, battery saver, settings that follow the driver to a new phone, and a sync indicator that shows what is still waiting to send and when the signal is weak |
| Drivers on feature phones | SMS | `ET <last 4> <code> [note]`, codes 1 departed, 2 delayed, 3 arrived, 4 delivered, 5 problem |
| Customers and receivers | `/track`, SMS links | Texts and pages in English or Amharic, as the company chooses and the reader can switch: tracking by number or by phone (one-time SMS code), a coarse last-known position and the distance left, and a confirm-or-report-a-problem page after delivery, which goes to whoever took delivery when a shipment names a receiver apart from its customer |
| Company admins | `/app/billing` | The plan and this month's usage, plan changes, printable invoices, payment by telebirr or CBE Birr, or bank transfer details |
| A company's own systems | `/api/v1`, webhooks | A JSON API with keys an admin makes under Settings: book, list, change, assign and cancel shipments, read a shipment's history and last position, and list drivers, under the dashboard's rules. Webhooks, signed as Standard Webhooks describes and retried for a day, when a shipment is booked, changes status, is delivered or has a problem, with a log of every message. `/api/v1/openapi.json` describes both |
| The operator | `/app/platform` | Every company with its plan and activity, trial extensions, Enterprise terms, suspension and deletion; unpaid invoices, bank transfers to record, refunds to send, monthly recurring revenue; the companies' questions; every company's audit log; system health (database, background jobs, message queues, disk) |

Companies sign up on their own, confirming the admin's phone with an SMS code,
and either start a 14-day free trial or choose a plan and pay at once. Staff
who forget their password reset it with an emailed link.
Data is separated per company throughout, and there are five roles: driver,
dispatcher, fleet manager, admin and platform admin.

## Plans

| Plan | Drivers | Texts a month | Price |
|---|---|---|---|
| Free trial | 10 | 500 | free for 14 days |
| Starter | 10 | 500 | ETB 2,500 a month |
| Business | 50 | 3,000 | ETB 9,000 a month |
| Enterprise | agreed | agreed | agreed with the operator |

Every plan has the whole product, with unlimited office staff and shipments;
plans differ only in limits. Prices exclude 15% VAT, and a year costs ten
months. Texts beyond the allowance are never blocked, because a customer who
misses a delivery update costs more than the text: each costs ETB 0.50 on the
next month's usage invoice.

A company pays for each period in advance, by bank transfer, which the
operator records, or by mobile money. There is no real telebirr or CBE Birr
adapter yet: `pkg/payments` has the interface and the stand-ins, so a
production site takes bank transfers until one is written.

An upgrade applies once its prorated invoice is paid. A smaller plan, or the
other billing cycle, starts with the next period. A plan change waits while a
renewal or usage invoice is unpaid. Invoices are due 7 days after they are
issued.

A company becomes **read-only** when its trial ends, or when a renewal or
usage invoice is still unpaid 7 days after it was due. Read-only stops new
work only: booking shipments, assigning unassigned ones, and adding drivers,
vehicles or staff. Loads already on the road carry on, with driver updates,
proof of delivery, reassignment and customer SMS. Viewing, exporting and
paying always work, and paying lifts it at once. The operator can also
suspend a company, which signs everyone out.

Money that arrives for an invoice already paid or cancelled is not kept: the
operator sees it under **Refunds to send** and records the refund once it is
sent back.

### Data

- **Export.** A company admin downloads everything as one ZIP from
  Settings: CSV files of shipments, their history, deliveries, people and
  vehicles, with each delivery's signature and photos.
- **Removing a person.** Once a driver or staff member is deactivated, an
  admin can remove their details: the name becomes "Former driver" and the
  phone, email and sign-in are erased, while their history stays.
- **Retention.** Customer details, delivery photos and signatures are removed
  from shipments that finished more than `RETAIN_SHIPMENT_DAYS` ago (365 by
  default); the dates, route, driver and cargo stay for reports. GPS points
  are kept 90 days, alerts 90 days, and texts and emails 180 days.
- **Audit.** The audit log and shipment histories are append-only: a database
  trigger rejects changes and deletions. Deleting a company, which only the
  operator can do, is the exception: its data and media go, its invoices stay,
  and one entry in the platform's own log records it.

## Architecture

Kiflet is three repositories in the [Kiflet](https://github.com/Kiflet)
organization: this one, **Kiflet/backend**, with
[Kiflet/web](https://github.com/Kiflet/web) (Next.js) and
[Kiflet/mobile](https://github.com/Kiflet/mobile) (the Expo driver app).
Kiflet/web has every page people see. Kiflet/mobile is being built, and
until it takes over, drivers use the web app in this repository. The plans
are in [`docs/architecture.md`](docs/architecture.md) and
[`docs/migration.md`](docs/migration.md).

```
     browsers                 driver phones (PWA)       companies' systems, providers
        │  pages                      │  JSON sync              │  API, callbacks
  ┌─────▼──────┐ API, WebSocket ┌─────▼─────────────────────────▼────────────┐
  │ Kiflet/web ├───────────────▶│  kiflet (cmd/server)                       │
  │ (Next.js)  │                │  internal/http     the API, live updates   │
  └────────────┘                │  internal/modules  business rules          │
                                │  jobs: outboxes, alerts, billing, cleanup  │
                                └─────────────────────┬──────────────────────┘
                                              PostgreSQL + PostGIS
```

- **One API** (`/api/v1`, specified in `api/openapi/v1.yaml`) for the pages,
  the driver apps and companies' own systems. When something changes, a
  WebSocket tells the pages open on it, which ask again.
- **Driver app as a PWA** (`internal/http/server/static/driver`), in ES modules
  that run as written: `app.js` starts it, and each screen has its own
  module in `screens/`. A service worker keeps the app's files, one version
  whole: a new version is downloaded beside the old, each file checked
  against `/driver/build.json`, and takes over when the app next starts.
  IndexedDB holds shipments and an outbox, and `POST /api/v1/driver/sync`
  exchanges everything in one gzip-compressed request. Every change
  carries a client ID, so a resend after a lost response is harmless. When
  the phone and the office disagree, the office wins and the driver is
  told why. The app asks the browser to keep its data
  (`navigator.storage.persist()`), so unsent deliveries survive a full
  phone.
- **SMS, email and webhooks go through outboxes** in the database, sent by
  a background worker with retries, so a provider outage delays a message
  rather than losing it. Customers can text STOP to opt out.
- **Outside services have stand-ins.** SMS, email and payments default to
  providers that print what they would send in the server's terminal: codes,
  links and invoices, and to pages of the server that play telebirr's
  checkout and CBE Birr. A production deployment refuses to start with them
  unless `ALLOW_MOCK_PROVIDERS=true`.
- **A provider sandbox** (`cmd/sandbox`) plays Ethio telecom's SMS gateway,
  telebirr and CBE Birr as a separate service, so the real adapters can be
  run against something that answers like the providers, faults included.
- **Everything is embedded**: the driver app and the migrations are in the
  binary, which migrates the database on start.

Tradeoff: a web app records GPS only while it is open on screen. When the
phone locks or the driver switches apps, positions stop until the app is
opened again, so the map shows where the truck last was, and the "driver
quiet" and "moving away from the destination" alerts work from what the app
sent. The app can keep the screen on while charging for long drives. Status
changes, proof of delivery and SMS reporting don't depend on GPS. Tracking
with the screen off needs a native wrapper with background location.

### Code map

```
cmd/server/          main: serve, migrate, seed
cmd/sandbox/         the provider sandbox: serve, keys
internal/app/        builds the app from its settings: providers, modules, web server, workers
internal/http/       what every operation of the API shares; server/ is the router: routes, who may
                     call them, rate limits, live updates, the driver app (static/driver)
internal/modules/    the modules (docs/architecture.md, section 4), each with its rules (domain),
                     use cases (app), queries (store) and operations of the API (http)
internal/platform/   no business rules: config (the settings), database, events (the bus), jobs
                     (what runs on time), geo (Ethiopian towns, distances, transit-time
                     estimates), phone (number normalisation), text (the words customers
                     read, in English and Amharic)
internal/sandbox/    the providers' side of the SMS, telebirr and CBE Birr contracts, with
                     phones, wallets and faults (standard library only)
migrations/          goose migrations, embedded
pkg/                 SMS, email and payment providers, terminal stand-ins, storage (local or S3),
                     websocket hub, hashing
tests/integration/   end-to-end tests over HTTP against PostGIS
tests/e2e/           tests against staging, through Caddy over HTTPS
deployments/         production compose file, Caddy, Prometheus, Grafana; staging/;
                     dev/, the development database and the sandbox's settings
scripts/             backup and restore
```

## Run it locally

You need Go 1.26+ and Docker.

```bash
make db      # PostGIS on 5434, RabbitMQ on 5673, Redis on 6380 (DB_PORT=… and so on to change)
make seed    # migrate and load a demo company
make run     # http://localhost:8080: the API, and the driver app at /driver/
```

No settings are needed. To change some, put them in `.env` (git ignores it;
`.env.example` lists them all): `make run`, `dev`, `seed`, `migrate`, `sandbox`
and `run-sandbox` read it. The shell does the reading, so a value with spaces
needs quotes. One given with the command wins: `PORT=8090 make run`.

The pages are [Kiflet/web](https://github.com/Kiflet/web)'s. From a clone of
it, with this running (its README says what it needs first):

```bash
API_INTERNAL_URL=http://localhost:8080 pnpm dev   # http://localhost:3000
```

The demo company, Abay Freight PLC, has six weeks of delivered loads, a few
trucks on the road and two alerts:

| Sign in as | At | With |
|---|---|---|
| Administrator | `/login`, on Kiflet/web | `demo@kiflet.et` / `kiflet-demo` |
| Dispatcher | `/login`, on Kiflet/web | `dispatch@kiflet.et` / `kiflet-demo` |
| Platform admin | `/login`, on Kiflet/web | `admin@kiflet.et` / `kiflet-admin` |
| Driver | `/driver/` | `0912345601` … `0912345605`, PIN `2580` |

SMS, email and payments are simulated by default: codes, links and payment
prompts are printed in the terminal running `make run`. To try a
feature-phone driver, open Settings → Text messages and send
`ET <last 4 of a tracking number> 3` from a driver's number, or run
`go run ./cmd/server sms-in 0912345601 "ET 7K3M 3"`.

`make dev` rebuilds on Go changes (with [air](https://github.com/air-verse/air)).
The driver app's files are reloaded from disk on every request either way.

### The provider sandbox

The stand-ins live inside the app. The provider sandbox is a separate
service that plays Ethio telecom's SMS gateway, telebirr and CBE Birr over
HTTP, so the app runs its real adapters: tokens, signatures, callbacks,
retries and lost notifications happen as they would with the providers. It
plays the people too: phones that receive texts and reply, wallets with a
balance, and payers who pay or cancel. No text reaches a phone and no money
moves.

```bash
make sandbox       # terminal 1: the sandbox on http://localhost:8091
make run-sandbox   # terminal 2: the app on :8080, its providers pointed at the sandbox
```

Give both the same `PORT` to move the app. They read `deployments/dev/sandbox.env`,
so they agree on keys and logins, and the first run writes throwaway telebirr
key pairs to `sandbox-keys/`. Email is still printed in the app's
terminal. Then:

- Sign up, and read the code on the sandbox's phone page (`/phones/09…`).
- Book a shipment for a driver, open the driver's phone and reply
  `ET <ref> 1`.
- **Pay with telebirr** on an invoice: the app sends you to telebirr's
  checkout on the sandbox (any number, PIN `1234`), which brings you back.
  Pay another invoice by reference from its **Pay from a sandbox phone** link.
- On **Faults**, make the gateway go down or slow, bar numbers or put them
  out of reach, and drop, repeat, delay or forge notifications and
  confirmations. Calls a fault held back wait on the home page to be sent.
- **Log** shows every call in both directions with its headers and bodies,
  secrets masked.

`docker compose -f deployments/dev/compose.yml --profile sandbox up sandbox`
runs the sandbox in a container
instead, for an app on the host. Tests and scripts drive it through a JSON
API (faults, phones, texts, payments, held calls and the log; see
`internal/sandbox/api.go`).

The sandbox shares no code with the app: each side implements the contracts
on its own, so a mistake on either side shows up as a refused call rather
than two copies agreeing.

### Tests

```bash
make test               # unit tests
make test-integration   # end-to-end: signup → book → driver sync → POD → tracking → confirmation,
                        # replayed syncs, conflicts, tenant isolation, roles, SMS commands,
                        # accounts, billing from trial to renewal, upgrade and refund, and
                        # dispatch tools: bulk assign, saved views, broadcasts, alert emails,
                        # route deviation, location history and report filters, the
                        # driver app: settings across phones, deliveries away from the
                        # drop-off, suggested recipients, and the real SMS, telebirr and
                        # CBE Birr adapters against the provider sandbox, with its faults
```

The integration tests create a scratch database on the server from `make db`
and drop it afterwards. Without `TEST_DATABASE_URL` they start their own PostGIS
container instead. The S3 tests start a Garage container, and the RabbitMQ tests
a RabbitMQ one, and the shared limits a Redis one.

`make staging-up && make test-e2e` tests the production images and compose
file over HTTPS, with the providers played by the sandbox, and the driver
app in headless Chrome (see [Staging](docs/deploy.md#staging)).

### CI

`.github/workflows/ci.yml` runs on pull requests and pushes to main: vet,
unit tests, golangci-lint, `node --check`, a gitleaks scan of the whole
history, gofmt, `sqlc diff`, govulncheck and shellcheck; the integration
tests against a PostGIS service, with what they cover of the service and
web packages in the run's summary; and staging, with the end-to-end tests.
Dependabot proposes dependency updates weekly. Go
fixes security issues only in its two newest releases, so CI and the
Dockerfile stay on the newer one, together.

`.github/workflows/images.yml` builds the images on every merge to main
and every release tag, checks them with `scripts/clients-check.sh`, and
pushes them to `ghcr.io/kiflet/backend` and `ghcr.io/kiflet/sandbox`
(tagged `sha-<commit>`, `main` and the version). Kiflet/web's and
Kiflet/mobile's tests start them, with the demo company and the provider
sandbox, from `deployments/clients/compose.yml`:

```bash
docker compose -f deployments/clients/compose.yml up -d --wait   # http://localhost:8080
```

While Kiflet/web and Kiflet/mobile are built, `make clients-up` runs the
same stack from this working tree, with no registry: it builds the
images, then starts the app on :8080 with the demo company (the logins
above; driver 0912345601, PIN 2580) and the provider sandbox on :8091,
where the texts the phones get show; its email is on :8025. The database
is in memory, so each run starts from a fresh demo company.
`make clients-logs` follows it and `make clients-down` removes it.

## Deploy

One machine with Docker runs it: the app, PostGIS, and Caddy, which gets a
TLS certificate for `DOMAIN` and serves HTTP/2 and HTTP/3.

```bash
cp .env.example .env    # set DOMAIN, DB_PASSWORD, SMS_* and SMTP_* settings, BILLING_BANK_DETAILS
docker compose -f deployments/docker-compose.prod.yml --env-file .env up -d --build --wait
```

After that, `scripts/deploy.sh` brings in each new release with no gap: the
migrations once, then one instance at a time.

[`docs/deploy.md`](docs/deploy.md) has the rest: what production refuses to
start without, monitoring, backups and restoring them, staging, and
connecting telebirr, CBE Birr and Ethio telecom.

## Documents

- [`architecture/`](architecture/README.md): how every part communicates, in diagrams, and the audit of December 2026: whether it scales, and what to build next
- [`docs/architecture.md`](docs/architecture.md): the target architecture: backend modules, RabbitMQ, Redis, the web and driver apps, deployment
- [`docs/migration.md`](docs/migration.md): the phased plan from this codebase to that one, across the three repositories
- [`docs/deploy.md`](docs/deploy.md): running it in production, backups, staging and connecting the providers
- [`docs/functional_requirements.md`](docs/functional_requirements.md): the original requirements; Appendix D lists where the product deliberately differs
- [`docs/logistics.md`](docs/logistics.md): background on the problem
- [`docs/E2E_TEST_GUIDE.md`](docs/E2E_TEST_GUIDE.md): a manual walkthrough of every flow
- [`docs/audit-2026-11.md`](docs/audit-2026-11.md): the audit of November 2026, with what was fixed and what is still open
- [`docs/audit-2026-11-19.md`](docs/audit-2026-11-19.md): the audit of 19 November 2026 (data, flows, the API, the tests), which revised the plan
- [`CONTRIBUTING.md`](CONTRIBUTING.md): how to work on it, and the rules the code follows
- [`SECURITY.md`](SECURITY.md): how to report a vulnerability
- [`ROADMAP.md`](ROADMAP.md): what comes next, in order
- [`CHANGELOG.md`](CHANGELOG.md): what changed in each release

Kiflet is not open source. [`LICENSE`](LICENSE) says what that means.
