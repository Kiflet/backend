# Architecture audit, 25 December 2026

Can this backend carry 20,000 drivers, and how should building it continue?

This report reads the code at `04fe990`, measures it with 12,000 trucks on
the road, and proposes an order of work. The diagrams beside it show how
every part of the system communicates. The target design is
[`docs/architecture.md`](../docs/architecture.md) and its plan is
[`docs/migration.md`](../docs/migration.md); where this report disagrees
with either, it says so.

1. [The answer](#1-the-answer)
2. [How the system communicates](#2-how-the-system-communicates)
3. [What was measured](#3-what-was-measured)
4. [What will not hold](#4-what-will-not-hold)
5. [What is sound](#5-what-is-sound)
6. [How to continue](#6-how-to-continue)
7. [What not to do](#7-what-not-to-do)
8. [Decisions to make](#8-decisions-to-make)
9. [How it was measured, and what was not](#9-how-it-was-measured-and-what-was-not)

The findings stay as they were written, as a record. What was done about
each is in the [fix record](#fix-record). The diagrams of section 2 show
the system as it is now; those of sections 3 and 6 are the audit's.

## 1. The answer

**The design scales. Today's build does not yet, and nothing in it needs
to be redesigned to get there.** One Go application run as several
processes, with Postgres, RabbitMQ, Redis and object storage, is the right
shape for 20,000 drivers and for a small team.

Three things stand between today's build and that size:

- **Storing positions.** The tracking worker commits twice for every phone's
  sync, one phone after another. It stored between 17 and 209 syncs a second
  in the tests; 200 are needed all day, and more after an outage. Storing
  them in batches gave 3,100 to 6,500 a second on the same machine.
- **Everything exists once.** One server holds the only database, the only
  copy of each file, and the backups.
- **Postgres is set up as for a laptop.** 100 connections and 128 MB of
  memory, with 20 connections fixed in the code for each process.

Two things must be fixed at any size, before the pilot:

- **Photos from the new driver app cannot be uploaded when Garage is on.**
  The phone is sent to `http://garage:3900`, an address that exists only
  inside the server.
- **Backups stay on the machine they protect.**

The main change to the plan: bring the work on positions, syncs and live
updates forward from phase 5, to before the web's nine waves. The rest of
the plan's order stands.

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

![Live updates today and at 20,000 drivers](06-live-updates.svg)

### Texts and payments

![Ethio telecom, telebirr and CBE Birr](07-providers.svg)

### The modules

![The modules and their tables](08-modules.svg)

## 3. What was measured

![Where the load lands, measured](09-limits.svg)

| Measured | Result | Planned (`docs/architecture.md`, section 15) |
|---|---|---|
| Syncs answered | 200 a second by one web process, using a third to two thirds of a core | 200 a second by three |
| Time to answer | half within 24 to 81 ms; 95% within 609 ms, and 1.25 s with 1,000 phones reconnecting | 95% within 300 ms |
| Syncs stored, one worker | 17 a second with the whole system busy; 106 alone; 209 with commits not waiting for the disk | |
| Syncs stored, four workers | 139 a second; at least 1,113 with commits not waiting for the disk | |
| Positions stored in batches of 500 | 3,100 to 4,100 a second; 5,600 to 6,500 with commits not waiting for the disk; 1,100 to 2,000 with Postgres's stock memory | 10,000 or more |
| Size of a position | 526 bytes: 264 of row, 262 of indexes | about 150 |
| Positions kept 90 days, at 6 million a day | about 284 GB | about 80 GB |
| The same row with fewer indexes and columns | 241 bytes, about 130 GB | |
| Checks for long stops and routes, each minute | 5 s when quiet, 11 to 14 s under load; 37 s for stops alone if every truck had been parked for 10 hours | |
| The dashboard's first page | 20 queries, 225 KB, 17 ms in Postgres | |
| A customer's tracking page, its position query | 7 ms across 99 daily partitions; 1.6 ms with a time bound | |

Two parts did better than reading the code suggested. The minute's checks
are not the first thing to fail, because the query for stops ends at the
first position outside 300 m. And the sync is cheap: the web process has
room.

## 4. What will not hold

In the order it will be met.

### Fix record

| Finding | Pull request | What was done, where it differs from the change proposed |
|---|---|---|
| 1. Uploads point inside the server | [#69](https://github.com/Kiflet/backend/pull/69) | as proposed; needs a DNS record for `files.<domain>` |
| 2. One copy of the backups | open | needs the off-site provider and its two key holders |
| 3. Nobody told when work stops | [#70](https://github.com/Kiflet/backend/pull/70) | eight alert rules, and `kiflet parked` |
| 4. Connections run out | [#70](https://github.com/Kiflet/backend/pull/70) | as proposed |
| 5. Positions one phone at a time | [#72](https://github.com/Kiflet/backend/pull/72) | 500 syncs in a transaction, tried for five minutes before parking |
| 6. A position's size | [#77](https://github.com/Kiflet/backend/pull/77) | 244 bytes, from 526; also stopped positions sent again being stored twice |
| 7. Heavy syncs | [#76](https://github.com/Kiflet/backend/pull/76) | sessions stay in Postgres: a copy in Redis could leave someone signed in, for one indexed read |
| 8. Live updates multiply | [#73](https://github.com/Kiflet/backend/pull/73) | roles stay in the message; pages fetch only a part once they are Kiflet/web's |
| 9. Stops worked out from history | [#74](https://github.com/Kiflet/backend/pull/74) | 9 ms for 4,000 trucks, from 770 ms |
| 10. Codes wait behind other texts | [#75](https://github.com/Kiflet/backend/pull/75) | as proposed |
| 12. Events have no readers | begun in [#78](https://github.com/Kiflet/backend/pull/78) | pushes to drivers' phones read them; alerts, webhooks and audit don't yet |
| 16. Smaller ones | [#74](https://github.com/Kiflet/backend/pull/74), [#79](https://github.com/Kiflet/backend/pull/79) | the customer's position query has a bound in time. Measured, the trigram index and deleting in batches weren't needed: search takes half the time without, and a retention run has an hour's rows |
| 11. PgBouncer breaks sessions | [#98](https://github.com/Kiflet/backend/pull/98) | as proposed, with PgBouncer itself; an address that leads to a pooler is refused |
| 14. One of everything | begun in [#99](https://github.com/Kiflet/backend/pull/99), [#100](https://github.com/Kiflet/backend/pull/100) | production runs the images CI builds (`KIFLET_TAG`); `scripts/deploy.sh` migrates once and replaces one instance at a time, with no request lost; the app, its workers and Caddy on two machines; a copy of Postgres takes over with one command ([#101](https://github.com/Kiflet/backend/pull/101)); Garage and RabbitMQ on three machines, any of which can be lost ([#102](https://github.com/Kiflet/backend/pull/102)). Redis is still one: without it each instance counts the limits by itself |
| 13. Spread by address | [#100](https://github.com/Kiflet/backend/pull/100) | the least busy instance on two machines, where Redis is required; by address on one, where it may be missing |
| 15. Every file, every night | [#103](https://github.com/Kiflet/backend/pull/103) | each file is stored once, encrypted, and a backup is a list of them: a year in, about 6.7 GB a night, not 2.2 TB |
| Step 4's row-level security | [#104](https://github.com/Kiflet/backend/pull/104), [#106](https://github.com/Kiflet/backend/pull/106) | a company's work runs as a role that sees that company's rows only, with no round trip more; a query for no one is refused. Then the work done in the background too |
| Step 4's failure drills | [#105](https://github.com/Kiflet/backend/pull/105) | Redis stopped, RabbitMQ stopped, a worker killed: nothing lost. A sync waited up to 16 seconds for a broker that was gone, and now half a second at most |
| Step 4's one Prometheus | [#107](https://github.com/Kiflet/backend/pull/107) | each machine's reads what runs beside it, and one reads the others'; it says which machine is gone |
| Step 4's reads from the copy | [#110](https://github.com/Kiflet/backend/pull/110) | reports and exports, about ten seconds old at most; the main database answers while the copy is away or behind |
| Step 4's Redis caches | [#111](https://github.com/Kiflet/backend/pull/111) | left out: with 12,000 trucks, all they would answer costs Postgres 8% of a core ([section 7](../docs/architecture.md#7-redis)) |
| Step 4's map | [#112](https://github.com/Kiflet/backend/pull/112) | the platform's own, at `/tiles/`, in place of OpenStreetMap's servers, which are not for production |
| Step 4's traces | [#113](https://github.com/Kiflet/backend/pull/113) | from a request through the queues to the worker, without saying whose |

The load test of step 2 has not been run again on a server of the planned
size: the figures in this table are from a laptop.

### Before the pilot, at any size

**1. Photo uploads with Garage point inside the server.** With the settings
in `.env.example`, an upload ticket's address starts with
`http://garage:3900/`. `S3_PUBLIC_ENDPOINT` exists for this
(`pkg/storage/s3.go:90`), but it is only a comment in `.env.example`, no
address in `deployments/Caddyfile` leads to Garage, and staging doesn't set
it either, so no test would notice. The PWA is not affected: it sends
photos inside the sync.
*Change:* `files.<domain>` through Caddy, the setting in production and
staging, a refusal to start with Garage on and no public address, and an
end-to-end test that uploads from outside the containers.

**2. Losing the server loses everything.** The nightly backup is kept on the
server, and the off-site script has no provider yet: losing the disk loses
the companies' data. `WAL_ARCHIVE` is off by default, so even with a backup
up to a day is lost.
*Change:* already in `ROADMAP.md`. It is the pilot's real gate.

**3. Nobody is told when work stops.** There are six alert rules. None
watches a queue's length, messages parked in `.dead`, the event outbox,
the age of the last backup, or Postgres. `stop_check` is missing from the
rule for jobs that stopped (`alerting/rules.yml:63`). In the test 12,800
syncs waited in a queue that no rule watches.
*Change:* those alerts, a Postgres exporter, and a command that puts parked
messages back.

**4. Connections run out at about four busy processes.** `MaxConns = 20` is
in the code (`cmd/server/main.go:124`), each process holds a few more for
locks and `LISTEN`, and Postgres allows 100.
*Change:* a setting for the pool's size, and Postgres's memory and
connections set in the compose file. Batches ran three times faster once
the day's indexes fitted in memory.

### Before a few thousand trucks

**5. Positions are stored one phone at a time.** `store` in
`internal/service/tracking.go:232` makes one insert and one update for each
sync, and each waits for the disk. The worker takes 50 syncs from the
queue but doesn't join them. At 17 a second it keeps up with about 1,000
trucks; at 209, with about 12,000 and nothing to spare. Adding workers
helps today, and costs up to 20 connections each.
*Change:* one transaction for up to 500 syncs. A sync that can't be stored
must then fail alone: today one failure sends its whole group round again,
and after five tries parks all of it.

**6. A position is three and a half times the planned size.** Its primary
key is a random ID nothing looks up, client IDs are text, and the index on
the driver alone adds little to the one on company and driver. Checking
three foreign keys took a fifth of the time to store it.
*Change:* a new table layout, made partition by partition: the client's ID
as a UUID, two indexes instead of six, and tenant checks in the module that
owns the table. Do it before there is history to convert.

**7. Each sync does more than it needs.** Every one reads the session,
company, user and loads from Postgres, writes the device's row, and updates
alerts by driver without an index for it. That last one was second in total
time in the full test, and grows with the number of open alerts.
*Change:* an index on open alerts by driver (one line, 3 to 15 times
faster), sessions in Redis, and one write for the device.

**8. Live updates multiply.** Every stored sync sends one message, and every
web process receives every company's. A load's change makes each open Go
page fetch itself whole: 20 queries and 225 KB.
*Change:* one message for a company every five seconds, and processes that
subscribe only to the companies connected to them. The Go pages are gone;
Kiflet/web must fetch only the part that changed.

**9. Stops and routes are worked out again from history every minute.** It
holds for now, but costs most at night, when trucks are parked.
*Change:* keep where and since when a truck has stood in its row of
`driver_positions`, updated as positions arrive. The check then reads one
row for each truck.

**10. One-time codes wait behind other texts.** Texts leave one at a time
for each worker, up to 30 seconds each, from one queue. If the gateway is
slow, sign-in codes wait behind delivery notices and expire.
*Change:* a queue of their own, and several senders within the gateway's
limit.

### Before the target size

**11. PgBouncer will break what depends on a session.** The plan puts it in
front in transaction mode. The scheduler and the relay choose their leader
with session locks, and workers wake by `LISTEN`; PgBouncer's
[own table](https://www.pgbouncer.org/features.html) lists both as never
working in that mode. A lock could be held by two processes with no error.
*Change:* a second, direct database address for those, before PgBouncer.

**12. Events have no readers.** Every change is written to `event_outbox`
and published to `kiflet.events`, where no queue is bound. Meanwhile the
alerts, texts and webhooks a change causes are written inside its own
transaction (`internal/service/service.go:176`). That is safe, and right
for now, but makes the busiest transactions longest.
*Change:* as the plan has it, consumers for alerts, webhooks and audit when
their modules move. Texts and the driver's feed should stay in the
transaction.

**13. Requests are spread by the client's address.** Caddy keeps one address
on one process (`deployments/Caddyfile:17`), and mobile networks put many
phones behind one address. The reason for it, rate limits in memory, went
when Redis came.
*Change:* the least busy process, once Redis is always on.

**14. There is one of everything, and no way to run two machines.** Postgres,
RabbitMQ, Redis, Garage and Caddy are single. No file describes the
machines of the target, nothing deploys the images CI builds, and
migrations run when the app starts.

**15. The nightly backup copies every file, every night.** At the planned
2.2 TB a year that stops fitting in a night.
*Change:* copy only new files.

**16. Smaller ones.** Shipment search uses `ILIKE '%…%'` without a trigram
index. The customer's position query has no time bound, so it looks in every
day's partition. Retention deletes in single large statements.
`internal/service` still held 14,009 lines in which any code could reach any
table. (Done on 2026-12-30: every rule and query is in the module it belongs to.)

## 5. What is sound

Keep these; they are what makes the rest cheap to fix.

- **Tenants are separated by design.** Every query and foreign key carries
  the company, and tests fail on one that doesn't.
- **Nothing is lost or doubled.** Phones keep what they recorded until it is
  confirmed, every item has a client ID, and a sync can be repeated safely.
  In the tests no request failed and no position was refused.
- **Slow work is already out of the request.** Positions, texts, email and
  webhooks go through queues with confirms, retries and leases.
- **The driver's change feed** sends only what changed, in order.
- **Positions are partitioned by day,** so dropping old ones is instant.
- **Roles are split.** Web and workers ran apart in the tests with settings
  alone, and more workers were added the same way.
- **One contract for every client,** with breaking changes caught in CI.
- **The tests use real services,** and staging runs production's files.

## 6. How to continue

![The order to continue in](11-roadmap.svg)

### Step 1: before the pilot

| Pull request | Settles |
|---|---|
| `files.<domain>` through Caddy, the public address required, tested from outside | 1 |
| Off-site backups and WAL archiving on, a restore rehearsed | 2 |
| Alerts on queues, parked messages, the outbox, backups and Postgres; a command to replay parked messages | 3 |
| Pool size as a setting; Postgres's memory and connections in the compose file | 4 |
| Phase 3's rest for the pilot: push tokens and pushes, the version check, each phone's health | the plan's M5 and M6 |

*Done when* one company has delivered a week of loads with photos, and a
restore from the off-site copy has worked.

### Step 2: make the core fit

These belong to the tracking and driversync modules, which phase 3 moves
anyway. Do both at once.

| Pull request | Settles |
|---|---|
| The tracking module, with positions stored in batches and failures kept apart | 5 |
| The smaller position table | 6 |
| Lighter syncs: the index, sessions in Redis, one device write | 7 |
| Live updates joined by company, sent only where needed | 8 |
| Stops and routes from each truck's own row | 9 |
| One-time codes on their own queue | 10 |
| The load test (`tests/load`) run on a server of the planned size, and before each release | |

*Done when* the load test passes with 2,000 phones and then 12,000: no
position waits more than two minutes, and 95% of syncs are answered within
300 ms.

### Step 3: the web's API

Phase 4 as planned, wave by wave, each moving its module out of
`internal/service`. Alerts, webhooks and audit become readers of the events
(12) as their modules move. Delete each Go page when its wave lands, so that
nothing is kept up twice.

### Step 4: nothing only once

The rest of phase 5, when an outage would cost customers more than the
machines do.

![Where it is going](10-target.svg)

In this order: a direct database address, then PgBouncer (11); a deploy that
migrates once and replaces one machine at a time (14); a Postgres copy to
fail over to; Garage and RabbitMQ on three machines; copies of new files
only (15); balancing by load (13); row-level security; the failure drills.

### Step 5: remove the old

Phase 6 as planned.

`docs/migration.md` puts phases 3 to 6 at 13 to 16 weeks for one experienced
developer, and part of phase 3 is done since. Step 2 moves work forward from
phase 5 and adds the new position table, the queue for codes and the live
updates' changes to it.

## 7. What not to do

- **Don't split into microservices.** Roles already scale apart. Separate
  services would add network calls and deployments to a team that has
  neither problem.
- **Don't add Kafka, Kubernetes or a second database for positions.** The
  figures above fit one Postgres, once positions are batched.
- **Don't buy three of everything before the first paying customer.** Good
  backups cover a pilot; a day's outage there is survivable.
- **Don't raise worker counts instead of batching.** It works, and spends
  the connections that everything else needs.
- **Don't add to the old driver app.**

## 8. Decisions to make

1. **Step 2 before the web's waves?** This report says yes. It delays
   Kiflet/web's first pages by those pull requests.
2. **The provider for off-site backups,** and the two people who hold its
   keys. Step 1 can't finish without them.
3. **How long positions are kept.** 90 days is about 130 GB in the smaller
   table. Thinning trips older than 30 days would cut it further.
4. **How much loss is acceptable in the pilot:** a day, with nightly
   backups, or minutes, with WAL archiving sent off the server.

## 9. How it was measured, and what was not

- The app was built from `04fe990` and run as one web process and one
  worker, with production's versions of Postgres, RabbitMQ and Redis in
  containers, on a laptop with 8 cores and 15 GB of memory. Postgres had 4
  cores and 2 GB. The load came from the same laptop.
- `kiflet seed-load` made 60 companies with 200 drivers each, all on the
  road. SQL added 600 positions for each, and 90 empty daily partitions.
  `tests/load/sync.js` then sent a sync a minute from each of the 12,000
  phones, for 60 to 70 seconds.
- **The laptop's disk is slow:** a commit took 17 ms under load. "Commits
  not waiting for the disk" is Postgres with `synchronous_commit` off, which
  stands in for a perfect disk. It is not a setting to use in production. A
  good server's disk lies between the two.
- Some later runs, those with batches in particular, had 768 MB of shared
  memory instead of 128 MB. The table in section 3 says where stock memory
  was used for batches.
- So the figures compare parts and find faults. They don't size a server:
  that is what the load test in step 2 is for.
- **Not measured:** three processes or more under full load, thousands of
  open dashboards, Garage under load, a failover, and runs longer than a few
  minutes. The findings on live updates (8), PgBouncer (11) and texts (10)
  come from reading the code and documentation.
