# Working on Kiflet

Kiflet is not open source: see [`LICENSE`](LICENSE). This is for people who
have been asked to work on it. [`AGENTS.md`](AGENTS.md) is the short
version of the same rules.

## Set up

You need Go 1.27 and Docker. Query changes also need
[sqlc](https://sqlc.dev) 1.30, `make lint` needs Node to check the
JavaScript, and the end-to-end tests need [age](https://age-encryption.org)
for the backups and Chrome or Chromium for the driver app.

```bash
make db      # PostGIS on localhost:5434, RabbitMQ on 5673, Redis on 6380
make seed    # migrate and load a demo company
make run     # http://localhost:8080
```

The demo logins are in [`README.md`](README.md#run-it-locally). SMS, email
and payments are simulated: codes and links are printed in the terminal
running `make run`. `make sandbox` and `make run-sandbox` run the real
provider adapters against the provider sandbox instead.

Settings of your own go in `.env`, which these commands read
(`scripts/with-env.sh`) and the tests and staging don't.

## Check your change

```bash
make vet
make lint                          # golangci-lint, the JavaScript parsed, a secret scan
make test                          # unit tests
make test-integration              # over HTTP, against PostGIS
make parity                        # beside the app as an earlier commit had it
make staging-up && make test-e2e   # production's images and compose file, over HTTPS
make staging-down
```

CI runs all of it on every pull request, with gofmt, `sqlc diff`,
govulncheck and shellcheck. It measures what the unit and integration
tests cover of each package together (`make cover` does the same), adds
the table to the run's summary, and fails if a package is covered less
than its floor in `tests/coverage-floor.txt`. The floor only goes up:
when your tests cover more, raise it from the profile CI measured, which
its run keeps as the `coverage` artifact (`gh run download <run> -n
coverage`, then `make coverage-floor`), and commit the file with them. A
profile made on your machine won't do unless your Go release is CI's:
another release counts statements differently. A package that loses statements to a move
(code going into a module) may fall below its floor; lower that line by
hand, in the same pull request, and say why.

`make parity` runs the app beside itself as it was at an earlier commit
(`before`, in `tests/parity/apps_test.go`), sends both the same 5,800
requests, and fails on any difference in an answer or in a row they stored. So
a change that only moves code shows that it changed nothing: keep it apart
from one that changes behaviour. A difference made on purpose is listed in
`tests/parity/compare.go`; when the list grows long, or the old release can't
run on the new schema any more, move `before` on to a newer commit and empty
it.

Each integration and end-to-end test names in its doc comment the
requirement it covers, `// TestDeliveryNotes (FR-023, AC-023.4): ...`,
or says `(operations)` for what no requirement covers (backups, the
broker). `make requirements` writes `docs/requirements.md` from them,
the table of which tests cover each requirement and which requirements
none does; `go test ./tests/` fails when a test names nothing, names a
requirement that doesn't exist, or the table is out of date.

`make lint` reports everything it finds, so there is no backlog to hide a
new finding in. What it should let pass is excused where it is, with the
reason: in `.golangci.yml` for a kind of finding (closing what was only
read, for one), with a `//nolint:<linter> // why` comment for a single
line, and in `.gitleaks.toml` for a line the secret scan mistakes for a
key. Dependabot proposes updates each week for the Go modules, the
Actions and the images. The linters' versions, in the `Makefile`, and
the Go release, in CI and the Dockerfile, move by hand.

## Send it

- One change, one pull request, on a branch off `main`. CI must pass.
- Merge with a merge commit. Documents quote commit hashes, and squashing or
  rebasing on GitHub changes them.
- Commit subjects read `area: what changed`, in the present tense, and the
  body says why. `fix: put the map library in the repository` is one.
- If someone using or running Kiflet would notice the change, add a line to
  `CHANGELOG.md` under "Unreleased".
- If the change finishes something in `ROADMAP.md`, delete that part of it.
- If the change departs from `docs/functional_requirements.md`, record it
  in that file's Appendix D.
- If it changes the overview or the driver app's first screen, retake the
  README's screenshot of it in `docs/images/`.

## Rules

### Where code goes

- A module under `internal/modules` holds the rules of its part of the
  business, laid out as `docs/architecture.md` (section 4) says. New code
  goes into a module.
- `internal/app` builds the app from its settings. `cmd/server` and the
  integration tests both use it, so new wiring goes there, not in `main.go`.
- `internal/modules/shipments/domain` holds the statuses and the table of
  allowed transitions.
  The driver app gets its rules from `/api/v1/driver/config`, which is
  derived from that table. Change the rules there, not in JavaScript.

### How the Go is written

`make lint` checks the rules marked ●, in every folder: none is excused.

- A function does one thing: at most 80 lines and a complexity of 15 ●. It
  takes at most 6 parameters ●, then a struct, with `context.Context`
  first ●. A line has at most 120 characters ●.
- One file for each use case (`app/assign.go`), not one for each topic.
- No type that holds everything: a use case has the few things it needs.
  Whoever uses something declares a small interface for it; a constructor
  returns the concrete type.
- IDs are `uuid.UUID` and times `time.Time`; what may be missing is a
  pointer. Statuses, roles and kinds are types of their own, and a `switch`
  over one covers every value ●. Where the shape is known, use a struct, not
  a `map[string]any`.
- Every error is handled, returned or logged once. Dropping one takes a
  `//nolint:errcheck // why` ●. An error that crosses a package gains
  context: `fmt.Errorf("assign shipment: %w", err)`. What a person can act
  on is an `apperror`.
- Logging goes through a `*slog.Logger` that is passed in, never the global
  one ●, with constant messages and typed attributes ●.
- The clock and the context are passed in: `time.Now` and
  `context.Background` belong where the program is put together ●. No
  `init` ●, no package-level state that changes, no `panic` outside
  start-up.
- Every package and exported name has a comment that starts with its
  name ●. Imports come in three groups: the standard library, others,
  ours ●.

### The database

- Every query is scoped by company (`tenant_id`). A query that is global
  on purpose (a queue worker, retention, a look-up by tracking number or
  token) says why on the line after its `-- name:`,
  `-- tenant: none, <reason>`; any other query without `tenant_id` is a
  security bug, and `go test ./sqlc` fails on it.
- Postgres checks it again: a company's work runs as the role
  `kiflet_company`, which sees that company's rows only. The company comes
  with the context (`database.ForCompany`, `database.ForEveryCompany` in
  `internal/platform/database`), and a query whose context names neither is
  refused. Background work claims its rows for every company, then does each
  one's as that company's. A migration that adds a table with a `tenant_id` calls
  `wall_off('<table>')`; `TestEveryTableIsWalledOff` fails on one that
  doesn't.
- The `store/` packages are generated by sqlc from the `queries` beside
  them. Never edit them:
  change the query and run `make sqlc`. A query of a module's table
  belongs in that module's store, and other modules reach it through the
  module's interface.
- A migration is one goose file, `<timestamp>_<name>.up.sql`, holding both
  the Up and the Down, written so that running it twice does no harm
  (`IF NOT EXISTS`, `IF EXISTS`, `CREATE OR REPLACE`). Migrations are
  embedded and applied when the app starts. `TestMigrations` runs each a
  second time before the next, then all of them down and up again, on a
  scratch database.
- The schema starts from one migration, `…_baseline.up.sql`. The 21 that
  came before it are in git history (`git log -- migrations/`).
- `audit_logs` and `shipment_events` are append-only: a trigger rejects
  UPDATE, DELETE and TRUNCATE. The code that has to remove rows (deleting a
  company, retention) runs inside the data module's `forgetting`
  (`internal/modules/data/app/app.go`), which sets `kiflet.purge` for its
  transaction only.

### The driver app and what people read

- **The PWA is frozen since 2026-11-19.** It gets fixes, and only what the
  pilot needs, until Kiflet/mobile replaces it (`docs/migration.md`). A new
  feature is an operation of the API, with its tests. The pages are
  Kiflet/web's: this repository has none. The two that play a payment
  provider while payments are simulated (`internal/modules/billing/http`)
  are for trying a payment out, never for customers.
- The Content Security Policy is `script-src 'self'`, so there are no
  inline scripts.
- What a customer reads of ours comes from `internal/platform/text`, in
  English and Amharic: their texts, a load's steps, and what went wrong.
  Add the words to `en.go` and `am.go` under one key. A test checks that
  the two files hold the same keys filling in the same values. The words of
  the pages themselves are in Kiflet/web.
- Every static file the PWA names must be in `internal/http/server/static`. A test
  checks.
- The driver app is ES modules, run as written. `app.js` starts it, and
  each screen is a module in `screens/`. A value that more than one module
  changes goes in `S` (`state.js`): a module can't assign to another's
  variables. A new module needs a `<link rel="modulepreload">` in
  `driver/index.html`, so the phone loads them all at once; a test checks.
  `make lint` parses them as modules.

### Outside services

- The provider sandbox (`internal/sandbox`, `cmd/sandbox`) imports only the
  standard library and `pkg/console`, and a test enforces it. It implements
  the providers' side of each contract on its own, so a mistake on either
  side shows up as a refused call. When a contract changes, change the
  adapter (`pkg/sms`, `pkg/payments`) and the sandbox together, and run
  `make test-integration`.
- Staging is `deployments/docker-compose.prod.yml` with
  `deployments/staging/compose.yml` on top, which only swaps in stand-ins
  for the outside world. Change production's file and staging follows.

### Keeping it clean

- Metrics live in `pkg/metrics`. Label them by route pattern or another
  short fixed list, never by company, user or shipment.
- Traces live in `pkg/tracing`. A span is named after the kind of work (a
  route, a query's name, a queue, a provider), never after whose it was, and
  is ended with `tracing.End`, which keeps the error's words out: they can
  hold a phone number. Pass the request's `ctx` on, with
  `context.WithoutCancel` where the work must outlive the request;
  `context.Background()` loses the trace.
- The Dockerfile and `.github/workflows/ci.yml` name the same Go release,
  the newest. Change them together.
- `CHANGELOG.md` is the only file that may say what the product was called
  before. CI checks.
