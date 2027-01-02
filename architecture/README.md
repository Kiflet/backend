# How the backend fits together, and how far it scales

Checked against the code and measured again on 2 January 2027, at `35df684`.

It began as the
[audit of 25 December 2026](https://github.com/Kiflet/backend/blob/8721f57/architecture/README.md):
can this backend carry 20,000 drivers, and how should building it continue?
That link has the findings as they were written. This is how things are
now: how every part communicates, what was measured, what became of each
finding, and what is still ahead. The target design is
[`docs/architecture.md`](../docs/architecture.md) and its plan is
[`docs/migration.md`](../docs/migration.md).

1. [The answer](#1-the-answer)
2. [How the system communicates](#2-how-the-system-communicates)
3. [What was measured](#3-what-was-measured)
4. [What the audit found, and what became of it](#4-what-the-audit-found-and-what-became-of-it)
5. [What is sound](#5-what-is-sound)
6. [What is still ahead](#6-what-is-still-ahead)
7. [What not to do](#7-what-not-to-do)
8. [Decisions to make](#8-decisions-to-make)
9. [How it was measured, and what was not](#9-how-it-was-measured-and-what-was-not)

A change to what talks to what, or to a number here, changes this
directory with it.

## 1. The answer

**The design scales, and the build now does what the design asks of it, as
far as one laptop can show.** One Go application run as several processes,
with Postgres, RabbitMQ, Redis and object storage, carries the positions of
12,000 trucks on the road, which is 20,000 drivers at their busiest, with
one web process and one worker.

What stood in the way in December is settled:

- **Storing positions.** One worker stored 17 to 106 syncs a second, and 200
  are needed all day. It now stores 1,300 to 1,800, or 7,300 to 9,900
  positions a second when phones bring ten each.
- **Everything existed once.** The app, Postgres, RabbitMQ and Garage can
  each run on more than one machine, and any one machine can stop.
- **Postgres was set up as for a laptop.** Its memory, its connections and
  each process's share of them are settings, and PgBouncer is there.

Two things are left that only a person can start:

- **Backups still stay on the machine they protect.** The scripts that send
  them elsewhere are written and tested, and need a provider. A pilot should
  wait for this, and for nothing else in this repository.
- **The load test on a server of the planned size.** On the laptop, 95% of
  syncs are answered within 99 ms, but within 1.07 seconds while 1,000
  phones reconnect at once. The target is 300 ms, and the phones, the app
  and the database shared eight threads.

## 2. How the system communicates

Solid lines are asked and answered at once; dashed blue lines go through a
queue; dotted grey ones are planned. Each file opens at full size.

### Who talks to Kiflet

![Who talks to Kiflet](01-context.svg)

### Every connection, as it runs today

![Every connection today](02-communication-today.svg)

### A driver's phone syncs

![A driver's phone syncs](03-driver-sync.svg)

### A load, from booking to delivery

![A load from booking to delivery](04-load-journey.svg)

### RabbitMQ: what is sent, and who takes it

![RabbitMQ's exchanges, queues and consumers](05-queues.svg)

### Live updates on the office's screens

![How a change reaches the office's screens, and what they ask for again](06-live-updates.svg)

### Texts and payments

![Ethio telecom, telebirr and CBE Birr](07-providers.svg)

### The modules

![The modules and their tables](08-modules.svg)

In numbers: 17 modules, 46 tables made by 30 migrations, 383 queries and
170 operations of the API, in 59,000 lines of Go written by hand and 61,000
of tests (1,019 unit tests, 249 integration tests, 15 end to end).

## 3. What was measured

![Where the load lands, measured](09-limits.svg)

| Measured | Needed | 25 December | 2 January |
|---|---|---|---|
| Syncs answered by one web process | 200 a second | 200 a second, on a third to two thirds of a core | 200 a second, on a quarter of a core |
| Time to answer | 95% within 300 ms | half within 24 to 81 ms, 95% within 609 ms | half within 57 ms, 95% within 99 ms |
| The same, with 1,000 phones reconnecting | 95% within 300 ms | 95% within 1.25 s | half within 61 ms, 95% within 1.07 s |
| Longest wait to be stored | 2 minutes | not reached: 12,800 syncs still waited | 0.6 s, and 28 s with 1,000 phones reconnecting with 240 positions each |
| Syncs stored by one worker, one position each | 200 a second | 17 with the system busy, 106 alone | 1,300 to 1,800 |
| Positions stored by one worker, ten to a sync | 1,200 a second after an outage | | 7,300 to 9,900 a second |
| The same, commits not waiting for the disk | | 209 syncs a second | 3,100 syncs; 6,000 to 8,200 positions: no faster with ten each |
| Size of a position | | 526 bytes | 241 bytes: 141 of row, 100 of indexes |
| Positions kept 90 days, at 6 million a day | | 284 GB | 130 GB |
| Checks for stops and routes, under load | within their minute | 11 to 14 s | 2 s each |
| The same, every truck parked for 10 hours | within their minute | 39 s | 0.8 s for routes; 3 to 9 s for stops, to raise 12,000 alerts at once |
| Routes, just after Postgres restarts | within their minute | | 18 s, once, while it reads positions from the disk |
| What an overview with its map asks for | | 20 queries, 225 KB, 17 ms in Postgres | 30 queries, 184 KB, 13 ms; then only the parts that change |
| A customer's position | | 7 ms | 0.1 ms |
| Database connections, both processes | 200 | 100 allowed, none to spare | 30 used |

No request failed, and no position was refused.

## 4. What the audit found, and what became of it

Sixteen findings, in the order they would have been met. Fourteen are
settled, one is half settled (12) and one is open (2).

| Found in December | Now | Pull request |
|---|---|---|
| **1. Photo uploads with Garage pointed inside the server,** at `http://garage:3900` | Phones send them to `files.<domain>`, through Caddy. The app refuses to start with Garage on and no public address, and an end-to-end test uploads from outside. Needs a DNS record | [#69](https://github.com/Kiflet/backend/pull/69) |
| **2. Losing the server loses everything:** backups stay on it | **Open.** `backup.sh` and `ship-wal.sh` encrypt and send backups, and each change, to a bucket. It needs a provider and two people to hold the keys | |
| **3. Nobody was told when work stops:** six alert rules, none on a queue | Eighteen, on queues, parked messages, the outbox, backups, connections, the database's copy and each machine. `kiflet parked` puts parked messages back | [#70](https://github.com/Kiflet/backend/pull/70) |
| **4. Connections ran out** at about four busy processes | The pool's size is a setting (`DB_MAX_CONNS`, 20), Postgres takes 200, and its memory is set in the compose file | [#70](https://github.com/Kiflet/backend/pull/70) |
| **5. Positions were stored one phone at a time** | Up to 500 syncs in a transaction. One that can't be stored fails alone, and is tried for five minutes before it is parked | [#72](https://github.com/Kiflet/backend/pull/72) |
| **6. A position was 526 bytes,** three and a half times the plan | 241 bytes: a new table, with two indexes instead of six. Positions sent again are no longer stored twice | [#77](https://github.com/Kiflet/backend/pull/77) |
| **7. Each sync did more than it needed** | Open alerts have an index by driver, and the phone is written once. Sessions stay in Postgres: a copy in Redis could leave someone signed in, for one indexed read | [#76](https://github.com/Kiflet/backend/pull/76) |
| **8. Live updates multiplied:** one for each sync, to every process, and the page fetched itself whole | One message for a company every five seconds, sent only where it is watched. Kiflet/web asks again for the parts that changed | [#73](https://github.com/Kiflet/backend/pull/73) |
| **9. Stops and routes were worked out from history** every minute | Where and since when a truck has stood is kept in its own row as positions arrive | [#74](https://github.com/Kiflet/backend/pull/74) |
| **10. One-time codes waited behind other texts** | A queue of their own, and four texts at a time for each worker | [#75](https://github.com/Kiflet/backend/pull/75) |
| **11. PgBouncer would break locks and `LISTEN`** | Those use a second, direct address, and one that leads to a pooler is refused. PgBouncer is a profile of the compose file | [#98](https://github.com/Kiflet/backend/pull/98) |
| **12. Events had no readers** | **Half.** The pushes to drivers' phones read them. Alerts, texts, webhooks, the driver's feed and the audit log are still written within the change's own transaction: safe, and nothing measured asks for more yet | [#78](https://github.com/Kiflet/backend/pull/78) |
| **13. Requests were spread by the client's address** | On two machines they go to the least busy process, and Redis, which counts the limits, is required. On one machine still by address, so that Redis may be missing | [#100](https://github.com/Kiflet/backend/pull/100) |
| **14. There was one of everything** | `deploy.sh` replaces one process at a time with no request lost ([#99](https://github.com/Kiflet/backend/pull/99)). The app, its workers and Caddy on two machines ([#100](https://github.com/Kiflet/backend/pull/100)). A copy of Postgres that takes over with one command ([#101](https://github.com/Kiflet/backend/pull/101)). Garage and RabbitMQ on three machines, any of which can be lost ([#102](https://github.com/Kiflet/backend/pull/102)). Redis is still one: without it each process counts the limits by itself | four |
| **15. The nightly backup copied every file** | Each file once, encrypted, and a backup is a list of them: a year in, about 6.7 GB a night, not 2.2 TB | [#103](https://github.com/Kiflet/backend/pull/103) |
| **16. Smaller ones** | The customer's position query has a bound in time. Measured, a trigram index and deleting in batches weren't needed: search takes half the time without, and a retention run has an hour's rows. `internal/service` is gone: every rule and query is in the module it belongs to | [#74](https://github.com/Kiflet/backend/pull/74), [#79](https://github.com/Kiflet/backend/pull/79), [#164](https://github.com/Kiflet/backend/pull/164) |

What the plan asked for besides:

| | | Pull request |
|---|---|---|
| Row-level security | A company's work runs as a role that sees that company's rows only, with no round trip more. A query for no one is refused. The background work too | [#104](https://github.com/Kiflet/backend/pull/104), [#106](https://github.com/Kiflet/backend/pull/106) |
| Failure drills | Redis stopped, RabbitMQ stopped, a worker killed: nothing lost. A sync waited up to 16 seconds for a broker that was gone, and now half a second at most | [#105](https://github.com/Kiflet/backend/pull/105) |
| One Prometheus | Each machine's reads what runs beside it, and one reads the others' and says which machine is gone | [#107](https://github.com/Kiflet/backend/pull/107) |
| Reads from the copy | Reports and exports, about ten seconds old at most. The main database answers while the copy is away or behind | [#110](https://github.com/Kiflet/backend/pull/110) |
| Redis caches | Left out: with 12,000 trucks, all they would answer costs Postgres 8% of a core ([section 7](../docs/architecture.md#7-redis)) | [#111](https://github.com/Kiflet/backend/pull/111) |
| The map | The platform's own, at `/tiles/`, in place of OpenStreetMap's servers, which are not for production | [#112](https://github.com/Kiflet/backend/pull/112) |
| Traces | From a request through the queues to the worker, without saying whose | [#113](https://github.com/Kiflet/backend/pull/113) |

## 5. What is sound

Keep these; they are what made the rest cheap to fix.

- **Tenants are separated by design, twice.** Every query and foreign key
  carries the company, and tests fail on one that doesn't. Behind that,
  Postgres shows a company's work that company's rows only.
- **Nothing is lost or doubled.** Phones keep what they recorded until it is
  confirmed, every item has a client ID, and a sync can be repeated safely.
  In the tests no request failed and no position was refused.
- **Slow work is out of the request.** Positions, texts, email, webhooks and
  pushes go through queues with confirms, retries and leases.
- **The driver's change feed** sends only what changed, in order.
- **Positions are partitioned by day,** so dropping old ones is instant.
- **Roles are split.** Web and workers run apart with settings alone, and
  more of either are added the same way.
- **Each module owns its tables,** and a test checks what it may import.
- **One contract for every client,** with breaking changes caught in CI.
- **The tests use real services,** and staging runs production's files.

## 6. What is still ahead

![The order to continue in](11-roadmap.svg)

| What is left | Why, and when | Waits on |
|---|---|---|
| Backups that leave the machine, and WAL archiving on | Before the pilot: it is the pilot's real gate | a provider, and two people to hold the keys |
| The load test (`tests/load`) on a server of the planned size | Before many companies, and before each release. It passes when, with 2,000 phones and then 12,000, no position waits more than two minutes and 95% of syncs are answered within 300 ms | a server |
| Two-step sign-in, positions for every load a driver carries, and made-up positions shown | Before every driver moves to Kiflet/mobile (its milestone M7) | |
| The PWA, its old cursors, and the columns nothing reads | 30 days after its last driver | Kiflet/mobile's pilot |
| A role for the sockets, and one for each kind of work | When one of them needs more processes than the others. Until then a second worker does everything the first does | a measurement that asks for it |
| Alerts and audit written from the events (12) | When a change's transaction takes too long | the same |

![Where it is going](10-target.svg)

Steps 3 and 4 of the audit's order are done: every page is Kiflet/web's,
the Go pages and `internal/service` are gone, and production can run with
no part that exists only once, but for Redis, which it can do without.

## 7. What not to do

- **Don't split into microservices.** Roles already scale apart. Separate
  services would add network calls and deployments to a team that has
  neither problem.
- **Don't add Kafka, Kubernetes or a second database for positions.** The
  figures above fit one Postgres.
- **Don't buy three of everything before the first paying customer.** Good
  backups cover a pilot; a day's outage there is survivable.
- **Don't add a cache.** It was measured, and what it would save is small.
- **Don't add to the old driver app.**

## 8. Decisions to make

1. **The provider for off-site backups,** and the two people who hold its
   keys. The pilot waits for them.
2. **How much loss is acceptable in the pilot:** a day, with nightly
   backups, or minutes, with WAL archiving sent off the server.
3. **How long positions are kept.** 90 days is about 130 GB. Thinning
   trips older than 30 days would cut it further.

Settled since December: the core was made to fit before the web's waves
(step 2 first), as the audit advised.

## 9. How it was measured, and what was not

- **The same test as in December,** on the same laptop: 4 cores (8 threads)
  and 15 GB of memory, with a slow disk. The app was built from `35df684`
  and run as one web process and one worker, with production's versions of
  Postgres, RabbitMQ and Redis in containers. Postgres had 4 threads, 2 GB,
  and the compose file's settings (512 MB of shared memory, where December
  had 128 MB for most runs). The phones ran on the laptop too.
- `kiflet seed-load` made 60 companies with 200 drivers each, all on the
  road. SQL added 600 positions for each, ten hours of them, and 90 days of
  partitions. `tests/load/sync.js` then sent a sync a minute from each of
  the 12,000 phones, for 50 to 70 seconds, and `tests/load/report.sql` says
  how long the positions waited.
- **What a worker stores** was timed by filling `tracking.ingest` with no
  worker on, then starting one: 12,000 syncs of one position, and 6,000 of
  ten, one to three times each way.
- **"Commits not waiting for the disk"** is Postgres with
  `synchronous_commit` off, which stands in for a perfect disk. It is not a
  setting to use in production.
- The figures compare parts and find faults. They don't size a server: that
  is what the load test is for.
- **Not measured:** three processes or more under full load, thousands of
  open dashboards, Garage under load, and runs longer than a few minutes.
  Losing a machine, and the database's copy taking over, are tried by
  `scripts/machines-check.sh`.
- The counts of modules, tables, queries, operations and tests were taken
  from the code and a freshly migrated database, and the diagrams were read
  against the code beside them.
