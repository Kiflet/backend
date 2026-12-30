-- The people running Kiflet: the background jobs and the system's health (FR-049).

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
-- tenant: none, the platform's own page, for operators.
-- order: a row for each job, by its name.
SELECT * FROM job_runs ORDER BY name;

-- name: LastBackup :one
-- tenant: none, the whole database's backups, which scripts/backup.sh records.
SELECT last_ok_at FROM job_runs WHERE name = 'backup';

-- name: OutboxHealth :many
-- tenant: none, the platform's own page, for operators.
-- Texts and emails waiting, and those sent or failed in the last day.
-- order: a row for each channel and status.
SELECT 'sms'::text AS channel, status, COUNT(*)::bigint AS messages, MIN(created_at)::timestamptz AS oldest
FROM sms_messages
WHERE direction = 'outbound' AND (status IN ('queued', 'sending') OR created_at > NOW() - INTERVAL '24 hours')
GROUP BY status
UNION ALL
SELECT 'email'::text, status, COUNT(*)::bigint, MIN(created_at)::timestamptz
FROM emails
WHERE status IN ('queued', 'sending') OR created_at > NOW() - INTERVAL '24 hours'
GROUP BY status
ORDER BY 1, 2;

-- name: OutboxWaiting :many
-- tenant: none, the platform's own page, for operators.
-- Texts and emails waiting to be sent, for /metrics. Read off the partial
-- queue indexes, so it is cheap to run every minute. With none waiting, the
-- oldest is Go's zero time.
SELECT 'sms'::text AS channel, COUNT(*)::bigint AS waiting, COALESCE(MIN(created_at), '0001-01-01 00:00:00+00')::timestamptz AS oldest
FROM sms_messages WHERE status = 'queued'
UNION ALL
SELECT 'email'::text, COUNT(*)::bigint, COALESCE(MIN(created_at), '0001-01-01 00:00:00+00')::timestamptz
FROM emails WHERE status = 'queued';

-- name: LeaseJob :one
-- tenant: none, the platform's background jobs, which serve every company.
-- Takes a timed job's lease unless another worker holds it. true when
-- taken.
INSERT INTO job_leases (name, until) VALUES (sqlc.arg(name), NOW() + sqlc.arg(lease)::interval)
ON CONFLICT (name) DO UPDATE SET until = EXCLUDED.until WHERE job_leases.until < NOW()
RETURNING true AS taken;

-- name: ReleaseJob :exec
-- tenant: none, the platform's background jobs, which serve every company.
UPDATE job_leases SET until = NOW() WHERE name = sqlc.arg(name);
