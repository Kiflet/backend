-- The jobs that run on time: how each last went, and who runs them.

-- name: HoldTurn :one
-- tenant: none, a lock for as long as this transaction, not a table.
SELECT pg_try_advisory_xact_lock(sqlc.arg(key)::bigint)::boolean AS mine;

-- name: Lead :one
-- tenant: none, a lock for as long as this connection, not a table.
SELECT pg_try_advisory_lock(sqlc.arg(key)::bigint)::boolean AS leader;

-- name: LeaseJob :one
-- tenant: none, the platform's background jobs, which serve every company.
-- Takes a job's lease unless another worker holds it, which finds no row.
INSERT INTO job_leases (name, until) VALUES (sqlc.arg(name), NOW() + make_interval(secs => sqlc.arg(seconds)::float8))
ON CONFLICT (name) DO UPDATE SET until = EXCLUDED.until WHERE job_leases.until < NOW()
RETURNING true AS taken;

-- name: ReleaseJob :exec
-- tenant: none, the platform's background jobs, which serve every company.
UPDATE job_leases SET until = NOW() WHERE name = sqlc.arg(name);

-- name: RecordJobRun :exec
-- tenant: none, the platform's background jobs, which serve every company.
INSERT INTO job_runs (name, started_at, duration_ms, error, last_ok_at, runs, failures)
VALUES (sqlc.arg(name), sqlc.arg(started_at), sqlc.arg(duration_ms), sqlc.narg(error),
        CASE WHEN sqlc.narg(error)::text IS NULL THEN sqlc.arg(started_at)::timestamptz END, 1,
        CASE WHEN sqlc.narg(error)::text IS NULL THEN 0 ELSE 1 END)
ON CONFLICT (name) DO UPDATE
SET started_at = EXCLUDED.started_at, duration_ms = EXCLUDED.duration_ms, error = EXCLUDED.error,
    last_ok_at = COALESCE(EXCLUDED.last_ok_at, job_runs.last_ok_at),
    runs = job_runs.runs + 1, failures = job_runs.failures + EXCLUDED.failures;

-- name: ListJobRuns :many
-- tenant: none, the platform's background jobs, which serve every company.
-- order: a row for each job, by its name.
SELECT * FROM job_runs ORDER BY name;

-- name: LastBackup :one
-- tenant: none, the whole database's backups, which scripts/backup.sh records.
SELECT last_ok_at FROM job_runs WHERE name = 'backup';
