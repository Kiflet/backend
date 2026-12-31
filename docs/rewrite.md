# Rewriting the backend in idiomatic Go

The plan for rewriting this repository's Go code so that it reads as
ordinary Go, without losing anything it does today. It was written on
2026-12-28 against `0eb050b`, and approved the same day.

It keeps the architecture and the folders of `docs/architecture.md`
(section 4). It replaces the order of the module moves in
`docs/migration.md` (section 5) and covers what its phase 6 says of the
backend.

1. [The short version](#1-the-short-version)
2. [What is wrong today](#2-what-is-wrong-today)
3. [What stays](#3-what-stays)
4. [The folders](#4-the-folders)
5. [How the new code is written](#5-how-the-new-code-is-written)
6. [The logger](#6-the-logger)
7. [The API](#7-the-api)
8. [How nothing gets lost](#8-how-nothing-gets-lost)
9. [The steps](#9-the-steps)
10. [What changes on purpose](#10-what-changes-on-purpose)
11. [Risks](#11-risks)
12. [Decided](#12-decided)

---

## 1. The short version

- **All the Go code is rewritten or brought up to the same rules**, one
  module at a time, in this repository. After each pull request the whole
  product still works and can be deployed.
- **The clients notice nothing.** `api/openapi/v1.yaml` does not change
  during the rewrite. Kiflet/web and Kiflet/mobile need no change.
- **sqlc stays**, with every query and migration. Its output gets plain Go
  types (`uuid.UUID`, `time.Time`) in place of `pgtype`.
- **zerolog goes.** A new `pkg/logger`, built on the standard library's
  `log/slog`, replaces it.
- **The old dashboard pages are not rewritten.** Kiflet/web replaces them,
  so they are deleted.
- **The tests move first.** 204 of the 225 integration tests reach the
  product through those old pages, so they have to move to the API before
  the pages, or anything beneath them, can change.

| | Lines today | What happens |
|---|---:|---|
| `internal/service`, the API handlers, the wiring, the commands, config | about 25,000 | rewritten |
| Modules already moved, `pkg`, `internal/platform`, the sandbox | about 17,000 | kept, brought up to the rules |
| The dashboard's and public pages' handlers | about 7,000 | deleted, with 4,300 lines of templates |
| Generated code | | generated again |

---

## 2. What is wrong today

The code works, and it is well tested. What is wrong is its shape: too much
of it can reach too much else, and too many functions do too many things.

| What | Today |
|---|---|
| `internal/service` | one package of 14,963 lines in 52 files; every service shares one struct, `core`, with 29 fields |
| `internal/web.Server` | one type with 474 methods |
| Functions over 100 lines | 16 (the longest is 387) |
| Functions with a complexity over 15 | 62 |
| Lines over 120 characters | 889 |
| `pgtype` in hand-written code | 613 uses in 97 files, with 119 calls that only convert to or from it |
| Errors thrown away with `_ =` | 72 in `internal/service` and `internal/web` |
| The generated API interface | generated for all 166 operations, implemented by none |

Some examples:

- **`ChoosePlan`** (`internal/service/billing_choose.go`) is 189 lines. It
  checks permission, loads the company, works out the prices, handles six
  different outcomes, writes invoices, sends an email and writes the audit
  log, all inside one closure.
- **`New`** in `internal/app/app.go` is 216 lines that build every
  provider, module, queue and worker in one go.
- **A transaction is three types**: `afterCommit`, `events.Tx` and
  `events.Scope`, with functions to turn one into another.
- **The comment above `core.tenant`** describes `emit`, a function that no
  longer exists.
- **The API borrows from the pages.** About 45 helpers the API uses, such
  as the CSV export, live in the page handlers' files.

The linters of section 5, all but the two for the logger and the imports,
report 1,683 findings in today's code. That number is the measure of
progress: it ends at zero.

---

## 3. What stays

| Kept as it is | Why |
|---|---|
| `api/openapi/v1.yaml`, `api/asyncapi/`, `@kiflet/api` | the clients depend on them |
| The 29 migrations and the schema | nothing here needs a schema change; step 3 adds one, which says that nine times are never missing |
| The 378 SQL queries | tested, scoped by company; they move folder, their SQL does not change |
| The status rules, plans and prices | right, and tested; they get typed names |
| The words in English and Amharic (`internal/platform/text`) | complete, and checked by tests |
| Row-level security, the outbox, the queues, idempotency keys, versions | measured and drilled in December |
| The provider adapters (`pkg/sms`, `payments`, `push`, `mail`) | proven against the sandbox |
| The libraries: chi, pgx, sqlc, goose, amqp091, go-redis, OpenTelemetry | nothing is gained by changing them |
| Deployment, scripts, dashboards, the settings' names | a deploy must not notice |
| The driver PWA's files (`static/driver`) | drivers use it until the new app ships; served as they are |

**Removed:** zerolog, `internal/service`, `internal/model`, `internal/db`,
the dashboard's Go pages and templates.

---

## 4. The folders

The same folders, with the same meaning. Three old ones empty out into the
modules, as `ROADMAP.md` (phase 6) already says, and `internal/web` becomes
`internal/http`.

```
api/                    the contract                              unchanged
cmd/server/             main.go, and one file for each command
cmd/sandbox/            the provider sandbox
internal/
  app/                  builds the process from its settings
  http/                 the router, middleware and conventions    was internal/web
  modules/<name>/       one folder for each module
  platform/             api, apperror, config, database, events, geo, phone, text…
  sandbox/  tools/
migrations/             unchanged, and one more
pkg/                    logger (new), broker, mail, payments, sms, storage…
sqlc/                   sqlc.yaml
tests/                  integration, e2e, load, parity (new)

internal/service, internal/model, internal/db                     gone at the end
```

Every module has the layout `docs/architecture.md` gives it:

```
internal/modules/fleet/
  fleet.go              the types, errors and interfaces other modules use
  domain/               the rules: no database, no HTTP, no clock
  app/                  one file for each use case
  store/                sqlc's output, and queries/*.sql
  http/                 its operations of the API
  events/               the events it publishes, when it has any
```

A layer with nothing in it is left out. `internal/modules/boundaries_test.go`
goes on checking who may import whom.

---

## 5. How the new code is written

These rules are in `CONTRIBUTING.md` since step 1. The linters enforce the
ones marked ●.

**Functions and files**

- A function does one thing: at most 80 lines and a complexity of 15 ●.
- At most 6 parameters ●, then a struct. `context.Context` is always
  first ●.
- One file for each use case (`app/assign.go`, `app/cancel.go`), not one
  file for each topic.
- Lines of at most 120 characters ●.

**Types**

- No type that holds everything. Each use case's struct has the few things
  it needs.
- **Small interfaces, declared by whoever uses them.** Proof needs a few of
  the shipments module's many methods, so proof's `app` declares an
  interface with those few. Constructors return concrete types.
- IDs are `uuid.UUID` and times `time.Time`; what may be missing is a
  pointer. `pgtype` stays inside `store/`, for decimals.
- Statuses, roles and kinds are types (`type Status string`), and a
  `switch` over one covers every value ●.
- A struct, not `map[string]any`, wherever the shape is known.

**Errors**

- Every error is handled, returned or logged. Dropping one needs a comment
  that says why ●.
- An error that crosses a package gains context:
  `fmt.Errorf("assign shipment: %w", err)`.
- What a person can act on stays an `apperror`. The HTTP layer turns it
  into an answer in one place.
- An error is logged once, where it is dealt with, never logged and
  returned too.

**The rest**

- No package-level state that changes, no `init` ●, no `panic` outside
  start-up.
- The clock is passed in; `time.Now` and `context.Background` only where
  the program is put together ●.
- Every package and exported name has a comment that starts with its
  name ●.
- Imports in three groups: the standard library, others, ours ●.
- Tests use the standard `testing` package, with table tests for rules.

**Transactions** become one type, in `internal/platform/database`:

```go
err := s.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
	load, err := s.loads.GetForUpdate(ctx, tx, actor.TenantID, id)
	if err != nil {
		return err
	}
	if err := load.CanAssign(driver); err != nil {
		return err
	}
	return s.assign(ctx, tx, actor, load, driver)
})
```

`tx.BeforeCommit` and `tx.AfterCommit` replace `afterCommit`, `events.Tx`
and `events.Scope`.

**What it does to a long function.** `ChoosePlan` becomes a pure decision
and small steps that carry it out:

| Piece | Where | Does |
|---|---|---|
| `Decide(subscription, choice, now) (Change, error)` | `billing/domain` | says which of the six outcomes it is, and the amount; no database, so every case is a line in a table test |
| `ChoosePlan` | `billing/app` | permission, the transaction, load, `Decide`, apply |
| `subscribe`, `upgrade`, `downgrade`, `keep`… | `billing/app` | one outcome each |

---

## 6. The logger

`pkg/logger` is a small package on the standard library's `log/slog`. A
trial version of it was run for this plan.

```go
log := logger.New(logger.Options{Level: slog.LevelInfo, Output: os.Stdout})

// Middleware adds what every line of the request should carry.
ctx = logger.With(ctx, slog.String("request_id", id))

// The rest of the code only logs.
s.log.WarnContext(ctx, "event not published", logger.Err(err))
```

```json
{"time":"2026-12-28T11:28:54.348+03:00","level":"warn","message":"event not published","component":"relay","error":"unexpected EOF","request_id":"a1b2c3","trace_id":"4bf92f"}
```

- **JSON in production, plain text on a terminal**, as today. `LOG_LEVEL`
  keeps its name and values.
- **The field names stay** (`level`, `message`, `request_id`, `trace_id`),
  so anything that reads the logs goes on working.
- **The request's and the trace's IDs come from the context**, on every
  line. Today only the request line has them.
- **Secrets are hidden in one place:** the values of `password`, `pin`,
  `code`, `token`, `secret` and `authorization` never reach a log.
- A `*slog.Logger` is passed in. Nothing uses the global one ●, and
  messages are constant, with what varies as attributes ●.

It replaces zerolog at about 190 calls in 31 files.

---

## 7. The API

`make api` already generates a Go interface with a method for each of the
166 operations, with its request and answers as types. Nothing implements
it: today's handlers read the request and write JSON by hand, and tests
catch what differs. In the rewrite each module implements its own
operations, and the compiler checks them:

```go
// GetVehicle is a vehicle's page.
func (h *Handler) GetVehicle(
	ctx context.Context, r api.GetVehicleRequestObject,
) (api.GetVehicleResponseObject, error) {
	detail, tag, err := h.vehicle(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetVehicle200JSONResponse{
		Body: detail, Headers: api.GetVehicle200ResponseHeaders{ETag: &tag},
	}, nil
}
```

`internal/http` puts the modules' handlers together and does what every
operation shares, once each: who is calling, from the operation's
`security` in the specification; errors in the API's shape; request IDs;
limits; idempotency keys; `ETag`, `If-Match` and `412`.

**Old and new run side by side.** A trial for this plan served moved and
unmoved operations from one router; a refusal, a malformed ID and an
internal fault each came back in the API's error shape. So operations can
move a few at a time.

**The rule for the whole rewrite: no pull request of it changes
`api/openapi/v1.yaml` or `api/asyncapi/`.** If one is found to be wrong,
that is a pull request of its own, before or after.

---

## 8. How nothing gets lost

1. **The tests move to the API first** (step 2). Fourteen helpers, such as
   `addDriver` and `bookFor`, carry 75 of the tests; 129 more name a page
   themselves. Until this is done nothing is rewritten.
2. **The old and new versions are compared.** `make parity` builds the app
   from the last commit before the rewrite and from the new code, seeds a
   database, copies it, and runs each on its own copy. It sends both the
   same requests: a working day that uses every operation that changes
   something, then all 73 `GET` operations as each kind of caller with
   every value of their parameters, then some 2,000 that must be refused.
   It fails on any difference in the status, the headers or the body, and
   then on any difference in the rows the two stored. The faults put right on
   purpose (section 10) are listed in it, each as the one difference it makes,
   and it fails when one of those is no longer there. CI runs it.

   One difference it doesn't look for: the generated server reads the body
   before anyone looks for the record, so a body that isn't JSON, sent about a
   record that isn't there, is refused for the body (400) and no longer for the
   record (404).
3. **Every answer is checked against the specification**, as today.
4. **Stored and queued JSON stays the same.** During a deploy old and new
   processes read each other's messages, and history, webhooks and
   idempotency keys keep JSON in the database. Parity compares what is
   stored; each kind of message in RabbitMQ gets a test with an example
   written by today's code.
5. **The clients' own tests run against each step that touches them:**
   Kiflet/mobile's 15 conformance tests for sign-in, proof, tracking and
   the sync, Kiflet/web's browser tests for the rest.
6. **The coverage floor does not go down**, and `docs/requirements.md`
   goes on showing a test for each requirement.
7. **Moving and changing are kept apart.** A pull request either rewrites
   code that behaves the same, or changes behaviour (section 10), never
   both.

A module is done when:

- its old code is deleted in the same pull request;
- the specification has no difference, and `make parity` finds none;
- the strict linters pass on its folder, with no exception left for it;
- its `domain` and `app` are at least 85% covered, and every query is tested
  with another company's IDs;
- `make test`, `make test-integration` and the end-to-end tests pass.

To undo a step, revert its pull request: no step changes the schema.

---

## 9. The steps

About 37 pull requests. The lines are today's.

### Step 1: the rules (1 pull request, done)

Section 5 is in `CONTRIBUTING.md`, and its linters in `.golangci.yml`.
Folders not rewritten yet are excused there by name; the list only gets
shorter, and it is empty at the end.

### Step 2: the safety net (5)

- The 14 helpers, then the tests, from the pages to the API, a group at a
  time; then the end-to-end tests.
- `make parity`.
- Examples of the queued JSON.

### Step 3: the foundations (6)

- `pkg/logger`, and zerolog out (done).
- Plain types from sqlc, set once for every module (done). sqlc can't tell
  that an expression may be NULL, so a query says "none" there with the zero
  value (`COALESCE(…, '0001-01-01 00:00:00+00')`).
- `database.InTx` and one transaction type (done).
- Config in groups (`cfg.Database`, `cfg.SMS`, `cfg.Storage`…), each
  checking itself, with the same environment variables (done).
- `cmd/server`, a file for each command; `internal/app`, a function for
  each thing it builds (done). The demo data (`cmd/server/seed*.go`) calls
  the services throughout, so it follows them, module by module.
- `internal/http`: the generated server beside today's router (done). Each
  operation keeps its place in `internal/web`'s router, with its limits and
  who may call it, until all of them have moved. What the Go types need to
  know that the specification doesn't say, such as which fields tell `null`
  from left out, is in `internal/platform/api/overlay.yaml`.

### Step 4: the pages go (2, done before step 3)

- What the API borrows from the page files moves out of them.
- The dashboard's and public pages, their templates and assets are deleted.
- The PWA and the stand-in payment pages used in development stay.

It came first because the tests had moved to the API: what they covered of
the pages fell below the coverage floor, and the floor isn't lowered.

### Step 5: the modules (20)

A module comes after the ones it calls.

| | Module | Lines in `internal/service` | Pull requests | Takes in |
|---:|---|---:|---:|---|
| 1 | **fleet** (done) | 318 | 1 | vehicles, papers, the drivers' profile |
| 2 | **notify** (done) | 1,430 | 3 | what gets queued work to its senders (`internal/platform/work`); texts, inbound ones too, and email; pushes, and what the texts about a load say |
| 3 | **tenancy, audit, identity, the drivers in fleet** (done) | 2,126 | 4 | the settings, suspending a company, the log; then sign-in and resets; then sign-up, the team and one's own details; then the drivers' pages and accounts |
| 4 | **shipments** (done) | 2,388 | 5 | booking, editing, importing, assigning and reopening; then status changes, cancelling and notes; then the list of loads, its file and its saved views; then a load's documents and charges; then its page |
| 5 | **proof, customer** (done) | 670 | 2 | recording and reviewing a delivery, its pictures and the apps' uploads; then the data of the tracking and confirmation pages |
| 6 | **tracking** (done) | 624 | 1 | positions, trails, the map |
| 7 | **messaging, driversync** (done) | 1,124 | 2 | messages to every driver on the road; then the driver app's sync |
| 8 | **alerts** (done) | 719 | 1 | what the office is told of, the checks that look for it, the rules, and who gets a copy |
| 9 | **integrations** (done) | 990 | 1 | API keys, webhooks |
| 10 | **billing** (done) | 2,270 | 1 | plans, invoices, payments, the operator's side, and the pages that play a payment provider |
| 11 | **support, reports, data** (done) | 885 | 1 | tickets, figures, exports, retention; the system's health; the timed jobs |

The API handlers (6,014 lines in `internal/web/api_*.go`) move with the
module they serve. The other 1,419 lines of `internal/service` were the timed
jobs, the idempotency keys and shared helpers. How jobs run and what is said of
them is `internal/platform/jobs`, which ones there are is `internal/app/jobs.go`,
and the keys are `internal/platform/idempotency`. With the last module,
`internal/service`, `internal/model` and `internal/db` went too.

**Fleet goes first because it is the smallest, and it sets the pattern.
The work stops there for you to read it,** before the rest is written the
same way. What it settled:

- **What a rewritten module needs of code that isn't yet** (fleet: alerts,
  billing, texts, a vehicle's loads) it declares as small interfaces, which
  `internal/service` implements in one type (`ForFleet`). Each part goes when
  the module it belongs to is written.
- **The drivers' pages and accounts are fleet's,** written once identity was:
  fleet calls identity and never the other way round. Identity opens,
  changes and closes any account (`identity/app.Accounts`), the office's and a
  driver's, in the transaction of whoever asks. Fleet has what is a driver's
  own: the usual vehicle, the licence and its reminders, the settings of the
  app, and how many the plan allows.
- **A page of a module's own records is its query,** though it reads other
  modules' tables (the vehicles page counts loads, the drivers page says where
  each was last seen). Reports keeps the pages
  that belong to no one module.
- **A change is a function given the record as it is** (`VehicleChange.Apply`),
  so that a field left out stays as it is without the use case knowing what
  the request looked like.

Notify settled one more. **Two modules that need each other are joined by the
one that is made first** (`notify/app.Texts.WhenPaused`): texts tell the
office when a company has used them up, by an alert, and alerts are texted.

The last three settled how a page or a deed of several modules is put together:

- **A page of several modules' parts is reports',** and each module's `http`
  writes its own part (`FillOverview`): reports asks, and knows nothing of what
  the parts hold.
- **What is done with all that a company holds is data's, which owns no table.**
  It opens the one kind of transaction that may change what is append-only, and
  each module removes its own part in it (`app/forget.go`).
- **The operator's pages of companies are billing's:** what they show and change
  is the plan, the trial, the offer and what is owed.

### Step 6: the rest up to the rules (3, done)

`pkg`, `internal/platform`, the sandbox and the demo data: names, comments,
long lines and dropped errors. Their design stays. Only `internal/web` is still
excused from the linters.

### Step 7: the end (1)

`internal/web` becomes `internal/http`, and the last linter exceptions go.
`AGENTS.md`, `CONTRIBUTING.md`, `docs/architecture.md`, `docs/migration.md`,
`ROADMAP.md` and the diagrams in `architecture/` say how things are. This
document is deleted.

---

## 10. What changes on purpose

Reading the code for this plan turned up faults that a faithful rewrite
would carry over. Each is fixed in a pull request of its own, with a test:

1. **Old sessions can outlive a new password** (fixed). Changing a password,
   resetting a PIN, and a driver's sign-in each end the person's other
   sessions in a separate step whose error is thrown away
   (`internal/service/auth.go`, since rewritten). If it fails, the old
   sessions stay signed in and nobody is told. The new password or PIN and
   the end of the old sessions belong in one transaction.
2. **The shipments CSV stops at 10,000 rows without saying so** (fixed)
   (`internal/web/app_shipments.go`, `shipmentCSV`). It should export every
   row.
3. **A failure to close a load's alerts hides its cause** (fixed)
   (`internal/service/alerts.go`, `alertsFor`). The error is dropped, and the
   change then fails at its commit with an error about something else. It should
   be returned.
4. **A NUL character in a text is an internal error** (fixed). `"\u0000"` is
   valid JSON, and Postgres keeps no such text: sent in almost any field, it is
   answered 500. It should be refused like any other bad value.
5. **A dashboard can miss an update in its first instant** (fixed). An instance asks
   RabbitMQ for a company's live updates once its first dashboard has
   connected (`pkg/broker/live.go`), so one sent in between goes nowhere.
   The connection should open once updates reach it.
6. **Lists change their order from one look to the next** (fixed). The
   reports' customers and routes are sorted by a count only, and so are cut off
   after twenty at a different one each time; texts of the same instant have no
   order either, nor had loads. Each needs a last column that settles it, which
   `TestEveryListHasAnOrder` (`sqlc/`) now asks of every query that sorts.
7. **A setting that is neither true nor false counts as its default** (fixed).
   `TRUST_PROXY=yes` leaves the proxy untrusted, so every request seems to
   come from it, and nothing says so (`internal/platform/config/env.go`,
   `yes`). The app should refuse to start, as it does for a bad number.
8. **A text sent again under `messageId` or `MessageSid` is handled again**
   (fixed). The inbound callback looks for those names among names it has put in
   lower case, so it never finds them (`internal/modules/notify/http/callbacks.go`,
   `Received`), and a report counts twice. The delivery reports' callback
   reads both.
9. **Five audited actions have no words** (fixed). Adding and removing a load's
   document or charge, and reminding a driver of their licence, are in the log
   as "document added" and so on, which is their code, and the operator can't
   filter by them (`internal/modules/audit/domain/actions.go`).
10. **Adding someone to the team without saying their role is an internal
    error** (fixed). No role passes the check, since it is the same as the one
    a new person has, which is none; the database then refuses it. It should be
    refused with "Choose a role."
    (`internal/modules/identity/domain/details.go`, `CheckStaff`).
11. **A load that leaves is answered with a version that is already old**
    (fixed). When it arrives is worked out after its status is stored, which
    raises its version again, so the next change from that copy was refused as
    if someone else had changed the load
    (`internal/modules/shipments/app/moves.go`, `expect`).
12. **A company's own system isn't told that its filter is wrong** (fixed).
    `GET /shipments` passed over a `driver_id`, a `priority` or a `sort` that it
    couldn't read, so every load passed for those that were asked for
    (`internal/modules/shipments/http/loads.go`, `plainFilterOf`). It is refused,
    as the dashboard's list does.
13. **A message goes again for ever when the answer to it can't be kept** (fixed).
    What a webhook's receiver or the SMS gateway answers is stored as text, and
    Postgres refuses a NUL, as any answer in UTF-16 has, and half a letter, as an
    answer cut short may end in. The message then stayed as if it were still being
    sent, so it went again every five minutes, one that had arrived too
    (`internal/service/webhooks.go`, `post`, since rewritten;
    `internal/modules/notify`, `Reason`).

14. **A driver's day begins at three in the morning** (fixed). Their page counted
    what they delivered today and this month from midnight in UTC, which is the
    database's, so a load delivered at one in the morning in Addis Ababa was
    yesterday's (`internal/modules/shipments/store/queries/carried.sql`).

The other errors dropped today are each looked at as their module moves.

---

## 11. Risks

| Risk | What reduces it |
|---|---|
| Something small behaves differently and no test notices | the comparison with the old version; one module at a time; moving kept apart from changing |
| Old and new processes run together during a deploy | the same schema and the same stored and queued JSON, with tests on examples |
| The rewrite stops halfway | every pull request leaves a working product, and old code goes with the module that replaces it |
| Work on the product waits | fixes for the pilot go in at any time; a module being moved is frozen only while its pull request is open |
| The generated server is stricter than today's handlers about bad requests | its errors go through the API's error shape; invalid requests are compared too |
| Plain types hide a missing value | what may be missing is a pointer, and each query's test reads it both set and missing |

**Why not start again in an empty repository?** It would look cleaner on
the first day. But the two versions would have to be kept in step for as
long as it took, nothing could be compared or released until the end, and
the 225 integration tests could not run until most of it was written.
Module by module ends at the same code, and it can be checked all the way.

---

## 12. Decided

1. **The old pages go as step 4,** before the modules (2026-12-28). The plan
   until then was to wait a week after Kiflet/web served them; no company
   uses the product yet, so the week protected no one. From step 4 on,
   Kiflet/web serves every page.
2. **The folders** are those of `docs/architecture.md`: the same top-level
   folders and modules, with `internal/service`, `internal/model` and
   `internal/db` emptied into the modules, and `internal/web` renamed
   `internal/http`.
