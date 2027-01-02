# AGENTS.md

## Project

Kiflet: offline-first shipment tracking and proof of delivery for Ethiopian
trucking companies. See `README.md` for what it does and how it fits together.

This is **Kiflet/backend**, one of three repositories in the
[Kiflet](https://github.com/Kiflet) organization, with
[Kiflet/web](https://github.com/Kiflet/web) (Next.js) and
[Kiflet/mobile](https://github.com/Kiflet/mobile) (the Expo driver app).
Kiflet/web has every page people see; this repository serves the API and,
until Kiflet/mobile replaces it, the driver PWA. The Go module is
`github.com/kiflet/backend`.

- `docs/functional_requirements.md`: the original requirements (FR numbers
  are referenced in code comments). Appendix D records where the product
  deliberately differs; add to it when you depart from a requirement.
- `docs/requirements.md`: which tests cover each requirement, and which
  none does. Generated (`make requirements`): an integration or
  end-to-end test names its requirement in its doc comment
  (`TestX (FR-023): ...`), or says `(operations)` when none covers it;
  `go test ./tests/` checks both.
- `docs/logistics.md`: background on the problem
- `docs/E2E_TEST_GUIDE.md`: manual walkthrough of every flow
- `docs/deploy.md`: production, backups, staging, connecting the providers
- `docs/audit-2026-11.md`: the audit of November 2026 and its fix record
- `docs/audit-2026-11-19.md`: the audit of 19 November 2026 (the data,
  the flows, the API, the tests), which revised the plan, and its fix
  record
- `docs/architecture.md`: the target architecture (backend modules,
  RabbitMQ, Redis, the Next.js web and Expo driver apps, deployment)
- `docs/migration.md`: the phased plan from this codebase to that one,
  backend first: the data and the flows (phase 1), one API and its
  contract (phase 2), the driver's part of it with Kiflet/mobile (phase 3),
  the web's with Kiflet/web (phase 4). Until a phase is done, the
  Architecture section below describes what is running.
- `architecture/`: how every part communicates, in diagrams, how far it
  scales, measured, and what is still ahead. It describes the system as it
  is: a change to what talks to what, or to a number there, changes it
- `CONTRIBUTING.md`: these rules at full length, with how the Go is written
- `ROADMAP.md`: what comes next, in order. Delete a section once it is done.
- `CHANGELOG.md`: what changed in each release. It is the only file that
  may name what the product was called before; CI checks.

## Architecture

One Go application. It serves the API (`/api/v1`), the live socket (`/ws`)
and the driver PWA (`internal/http/server/static/driver`), and runs the background
jobs.
A process may run only some of that (`config.Roles`: web, worker,
scheduler, relay; `internal/app` wires each), so background work must not
assume it shares a process with the request that queued it: wake it
through `internal/platform/work` or a queue.
It renders no pages: Kiflet/web has them, and took over from the Go ones,
deleted in December 2026. The PWA goes once Kiflet/mobile has taken its
place (`docs/migration.md`, phase 3); until then it is **frozen**: fixes,
and only what the pilot needs. A new feature is an operation of the API
(`docs/architecture.md`, section 11). Earlier Next.js and Expo apps were retired
before November 2026 and live only in git history; the new ones start from
the plan, not from those.

- `internal/app`: builds the app from its settings (providers, services, web
  server, background workers). `cmd/server` and the integration tests both
  use it, so new wiring goes here, not in `main.go`.
- `internal/http`: what every operation of the API shares: the generated
  server's settings, the shape of answers and errors, `Idempotency-Key`,
  `ETag` and `If-Match`. A module's operations implement the generated
  interface in its own `http` package, and the compiler checks that every
  operation of the specification has its implementation
  (`internal/app/modules.go`, `operations`)
- `internal/http/server`: the router. Every address and who may call it
  (`routes.go`, `routes_public.go`, `routes_office.go`), who is calling
  (`callers.go`), the rate limits (`limits.go`), what goes before every
  request (`requests.go`), the live socket (`live.go`), and the PWA's files
  (`driverapp.go`, `static/`). It is a package of its own because it knows the
  modules, which import `internal/http`
- `internal/modules/<name>`: the modules of `docs/architecture.md`
  (section 4), which hold all the business rules. A module owns its tables: `<name>.go`
  is what others may use of it, `domain/` its rules, `app/` its use
  cases, `store/` its sqlc package (queries in `store/queries/`, an entry
  each in `sqlc/sqlc.yaml`) and `http/` its operations of the API.
  Others call it only through an interface, and a write within another
  module's transaction takes that transaction as a `database.Conn`
  (`internal/platform/database`). All are written the same way:
  the root has types and errors, and
  whoever calls it declares the interface they need. A company is a
  `tenancy.Company`; what it pays for is billing's (`billing/domain.Account`).
  `internal/modules/boundaries_test.go` checks what each imports: the
  platform packages, `pkg/`, its own packages and other modules' root
  packages; and `internal/http`
  and `internal/platform/api` only from an `http` package. Errors a person
  can act on are `internal/platform/apperror`'s. Where to look: audit,
  tenancy, identity and fleet; shipments: its tables, rules,
  documents and charges, what the office does with a load
  (`shipments/app.Dispatch`: booking, importing, editing, assigning,
  reopening), how it gets on (`Moves`: status changes from the office, the
  driver's app and texts, delivery, cancelling), what is written about it
  (`Notes`), the list of them all with its file and saved views (`Board`,
  `Views`), a load's own page (`Page`), and its history, which
  `shipments/app.Service.Record` writes and publishes on the bus as
  `shipment.<type>`; proof: the deliveries that drivers record, their pictures,
  uploaded first or not, and the office's review of those held
  (`proof/app.Proofs`, `Uploads`); tracking: the positions that phones send, stored
  in batches (`tracking/app.Positions`) and told to the dashboards every five
  seconds (`Live`), a load's trail (`Trips`) and the fleet map (`Map`); messaging:
  the messages to every driver on the road (`messaging/app.Broadcasts`), published
  as `broadcast.sent`; driversync: the driver app's round trip
  (`driversync/app.Sync`), which calls the modules that its items are for, the feed
  of what each phone must hear of (`Feed`, written from the bus), the phones and
  their reports (`Phones`), and the app's configuration (its `http`); notify's
  texts, email and pushes to drivers' phones; alerts: what a company's office is told
  of (`alerts/app.Alerts`), from the bus, from the modules that raise their own and from
  the scheduler's checks (`Checks`), its list (`Inbox`), and the rules and who gets a
  copy (`Settings`); integrations: a company's API keys (`integrations/app.Keys`), its
  webhooks and what they were sent (`Webhooks`); billing: what each plan allows
  (`billing/app.Accounts`, `Usage`), choosing one (`Plans`), invoices and paying them
  (`Invoices`), what the providers report (`Ledger`), what falls due (`Jobs`), the
  platform operator's side (`Operator`), and the pages that play a provider while
  payments are simulated (its `http`); customer: tracking a load by its number, a
  phone's loads, and confirming a delivery (`customer/app.Tracking`, `Lookups`,
  `Confirmations`); support: a company's questions and the operator's answers
  (`support/app.Tickets`); reports: the figures (`reports/app.Reports`), the overview,
  whose parts each module's `http` fills in (`reports/http`), and how the system runs
  (`System`); and data, which owns no table: a company's download (`data/app.Exports`),
  removing people's and customers' details (`People`, `Keeping`), and deleting a company
  (`Companies`). Each module removes its own part (its `app/forget.go`).
- `internal/platform`: packages without business rules: `config`, `geo`,
  `phone`, `database`, `apperror`, `work` (gets queued texts, email
  and webhooks to their senders), `live` (what the dashboards are told while they
  are open), `jobs` (runs what is on time, one process at a time, and says how each
  went; the list is `internal/app/jobs.go`), `idempotency` (the answers to keyed
  requests), `disk`, `spreadsheet` (the CSV files people download),
  and `text`, the words customers read, in English
  (`en.go`) and Amharic (`am.go`)
- `store/`, in each module and in the platform packages that keep something:
  generated by sqlc from its `queries`. Don't edit by hand; run
  `make sqlc`. sqlc leaves the output of a queries file that has gone:
  delete it too (CI checks).
- `internal/sandbox`, `cmd/sandbox`: the provider sandbox, a separate service
  playing Ethio telecom, telebirr and CBE Birr for the real adapters
  (`make sandbox`, `make run-sandbox`)
- `migrations`: goose migrations, embedded and applied on start
- `internal/platform/events`: the bus. A change others react to is
  published as an event in its transaction; subscribers run `Within` it
  (their writes commit with the change) or `After` it commits (live
  updates, waking workers). With RabbitMQ, each event is also written to
  `event_outbox`, and `internal/app/relay.go` publishes it. An event
  carries what its subscribers read (a shipment's change carries its
  company, read once per transaction with `tenantIn`), so a subscriber
  doesn't look it up again inside the transaction.
- `pkg/filebackup`: the app's bucket in a backup, each file stored once and
  encrypted (`kiflet backup-files` and `restore-files`, which
  `scripts/backup.sh` and `restore.sh` run).
- `pkg/broker`: RabbitMQ (exchanges, queues, confirms, retries). The app
  works without RabbitMQ (`RABBITMQ_URL` empty), so keep that path working.
- `pkg/retry`: keeps a connection, making it again when it is lost. A loop
  that reconnects uses it, not a wait of its own.

## Working on it

Run commands from the repository root.

```bash
make db && make seed && make run   # http://localhost:8080, demo logins in README
make test                          # unit tests
make test-integration              # HTTP-level tests against PostGIS
make parity                        # the app answers and stores as an earlier commit of it did
make staging-up && make test-e2e   # production's images and compose file, over HTTPS
make vet
make lint                          # golangci-lint, node --check, gitleaks over the history
```

- `make run` and the other commands that run the app on this computer read
  `.env` (`scripts/with-env.sh`); the app itself reads only its environment.
  The tests and staging never see `.env`.
- The PWA's files are reloaded from disk with `DEV_RELOAD=true` (`make run`
  sets it). Its CSP is `script-src 'self'`, so no inline scripts.
- Every query is scoped by tenant. Keep it that way in new queries; one
  that is global on purpose says why on the line after its name
  (`-- tenant: none, <reason>`); `TestEveryQueryIsScopedByTenant`
  (`sqlc/`) fails on one that doesn't. A reference from one company's table to
  another includes the company: `(tenant_id, x_id) REFERENCES x
  (tenant_id, id)`, and a `SET NULL` names its column.
  `TestReferencesCarryTheTenant` checks every reference; the few an
  operator makes across companies are listed there with the reason.
- A list that is sorted ends with a column that no two of its rows share
  (`ORDER BY created_at DESC, id`), or its rows change places from one look to the
  next. One that something else settles says what above the query
  (`-- order: <reason>`); `TestEveryListHasAnOrder` (`sqlc/`) checks. A load's
  events have no such column on purpose: an ID would shuffle those of one moment.
- A column that may be NULL is a pointer in Go, and `database.OrNull` and
  `OrZero` turn "no ID" or "no time" into one and back. sqlc can't tell that
  an expression may be NULL and types it as if it never were, so reading a
  NULL there fails: the query gives the zero value for none
  (`COALESCE(…, '0001-01-01 00:00:00+00')::timestamptz`).
- What reads a lot and may miss the last seconds' changes (a report, an
  export) does it inside `Pool.FromCopy`, which asks the copy of the
  database when there is one. It may run twice, so it only reads.
- Behind that, Postgres shows a company's work that company's rows only
  (`internal/platform/database/company.go`). Whose work it is comes with
  the context, set where someone is authenticated; code with a context of
  its own (`context.Background()`) says `database.ForCompany` or
  `database.ForEveryCompany`, or its queries are refused. The queues and the
  timed jobs start as every company's: once one holds a company's row (a
  webhook claimed, an invoice to renew), it goes on with `ForCompany`, and
  `TestBackgroundWorkIsWalledOff` checks. A query that must
  look past the company inside its request says `ForEveryCompany` for that
  query alone, with the reason. Name the company on every table a query
  joins, not only the first: the plan is worse without. A new table with a
  `tenant_id` needs `SELECT wall_off('<table>')` in its migration; one
  without is listed in `noCompany` (`tests/integration/company_wall_test.go`).
- The PWA is deleted only once the flows its tests cover
  are tested through the modules and the API (`docs/migration.md`,
  section 8): a module's rules by unit tests, its queries by store tests
  with another company's IDs, each operation by API tests.
- What a customer reads of ours (their texts, a load's steps, what went
  wrong) comes from `internal/platform/text`, in English and Amharic: add the
  words to `en.go` and `am.go`. The pages' own words are Kiflet/web's. So do the
  words for every code (statuses, reasons, roles, alerts, invoice and
  payment states, the driver's moves and refusals), for the office, the
  customer and the driver: `text.Label`. A new code fails
  `TestEveryCodeHasWords` until it has words in both languages. A test checks
  that the two files match. A new action in the audit log gets its words in
  `internal/modules/audit/domain/actions.go` (`TestEveryAuditedActionHasWords`).
- Metrics live in `pkg/metrics`. Label them by route pattern or another short
  fixed list, never by company, user or shipment ID.
- Logging is `log/slog` through `pkg/logger`: a `*slog.Logger` is passed
  in, and a line is logged with the context (`WarnContext(ctx, …)`), which
  adds the request's and the trace's IDs. An error is `logger.Err(err)`.
  Add a secret's name to `hidden` there, and still don't log it.
- Traces live in `pkg/tracing` (`docs/deploy.md`, "Traces"). A span is named
  after the kind of work (a route, a query's name, a queue, a provider) and
  ended with `tracing.End`, which keeps the error's words out. Never put a
  company, user or shipment ID, a phone number or an address in one. Pass the
  request's `ctx` on, with `context.WithoutCancel` where work must outlive
  it: `context.Background()` loses the trace.
- `audit_logs` and `shipment_events` are append-only: a trigger rejects
  UPDATE, DELETE and TRUNCATE. Code that must remove them (company deletion,
  retention) runs inside the data module's `forgetting` (`data/app/app.go`), which
  sets `kiflet.purge` for its transaction only.
- `api/openapi/v1.yaml` is the contract of everything under `/api/v1`
  but the providers' callbacks, each operation tagged `app`, `public` or
  `driver`: change it with the route. `TestSpecificationMatchesTheAPI`
  checks the routes, and every answer the integration tests receive is
  checked against it. `api/asyncapi/live.yaml` and `webhooks.yaml` say
  what the live socket and the webhooks send; a new kind of live update
  or webhook event goes there too (`TestAsyncAPIMatchesTheCode`).
  `make lint` lints the specification. `make api` generates from it the
  Go types and strict server interface (`internal/platform/api`) and
  `@kiflet/api`'s TypeScript (`api/typescript`), published from `main`;
  CI fails if they differ from it, and on a breaking change to a `public`
  or `driver` operation (`make api-breaking`). One to an `app` operation
  needs the pull request's `api-break` label.
- The public API (`routes_public.go`) acts as its key's `identity.Actor`
  through the same modules as the dashboard; it has no rules of its own.
  `static/openapi.json`, which it serves, is `api/openapi/v1.yaml`'s
  public part, written by `make api` (never by hand), and
  `TestOpenAPIMatchesTheAPI` checks that it has the code's routes and
  fields.
- Webhooks subscribe to `shipment.*` on the bus and are written with the
  shipment's history: a new kind of event reaches them by adding it to
  `Events` and `EventsOf` in `internal/modules/integrations/domain/webhooks.go`.
  Their payload is the API's `shipments.JSON` and `EventJSON`
  (`internal/modules/shipments/json.go`).
- The driver app's status rules come from `/api/v1/driver/config`, which is
  derived from `AllowedTransitions` in `internal/modules/shipments/domain`.
  Change the rules there, not in JS.
- The driver app is ES modules with no build step. `app.js` starts it;
  what several modules change lives in `S` (`state.js`), since a module
  can't assign to another's variables. A new module needs a
  `<link rel="modulepreload">` in `driver/index.html`; `TestDriverBuild`
  checks.
- The driver app's service worker installs every file under
  `static/driver` as one version, listed in `/driver/build.json`
  (`internal/http/server/driverapp.go`), so a new file needs no list there. A deploy
  reaches a phone the next time the app starts after downloading it.
- The app's queries may go through PgBouncer, which gives each transaction
  whichever connection is free. What lasts as long as its session
  (`pg_advisory_lock`, `LISTEN`) opens its own with `database.Direct`; a
  setting or a temporary table lasts one transaction (`set_config(…,
  true)`, `ON COMMIT DROP`). `TEST_PGBOUNCER=1 make test-integration` runs
  every test through it, as CI does.
- The app may run as several instances (`APP_REPLICAS`). Keep state that
  must be shared in Postgres, not in memory: live updates already cross
  instances through RabbitMQ's `kiflet.live` (`internal/app/queues.go`)
  or, without it, `LISTEN`/`NOTIFY` (`internal/app/live.go`), and the
  rate limits are counted in Redis (`internal/http/server/limits.go`) or, without
  it, hold because Caddy keeps a client address on one instance.
- Live updates (`/ws`, `api/asyncapi/live.yaml`) say that something
  changed; Kiflet/web fetches it again. One only some roles may see is sent with
  `Roles` (`internal/platform/live.Update`; billing's go to `identity.CompanyRoles`);
  the hub gives it to no one else.
- The look is Kiflet/web's (its `docs/design.md`, section 16). The driver PWA
  keeps its own older one (`static/driver/app.css`).
- The sandbox imports only the standard library and `pkg/console` (a test
  enforces it): it implements the providers' side of each contract on its
  own. When a contract changes or is confirmed with a provider, change the
  adapter (`pkg/sms`, `pkg/payments`) and the sandbox together, and run
  `make test-integration`, whose sandbox tests run the adapters against it.
- Staging is `deployments/docker-compose.prod.yml` with
  `deployments/staging/compose.yml` on top, which only swaps in stand-ins for
  the outside world (the sandbox, Mailpit, SeaweedFS, Caddy's own CA). Change
  production's file and staging follows. `tests/e2e` runs against it; its
  last test restores a backup over staging's data.
- More than one machine is the same production file with
  `deployments/machines/app.yml` or `data.yml` on top. A setting that the
  machines must share is asked for there (`${X:?…}`), so that one without it
  doesn't start. `scripts/machines-check.sh` runs four on one computer. Two
  database machines are a main one and its copy (`DB_PEER`): only
  `scripts/database.sh` switches, and nothing may let both take writes.
  `store.yml` adds a node of Garage and of RabbitMQ to three of them. What
  waits for another machine needs a limit of its own: one that loses its
  power closes nothing. The scripts choose their stack through `scripts/stack.sh`.
- The Dockerfile and CI (`.github/workflows/ci.yml`) name the same Go
  release, the newest: change them together.
