-- name: QueueEmail :one
INSERT INTO emails (tenant_id, to_address, subject, body, purpose, sensitive)
VALUES (sqlc.narg(tenant_id), sqlc.arg(to_address), sqlc.arg(subject), sqlc.arg(body), sqlc.arg(purpose), sqlc.arg(sensitive))
RETURNING id;

-- name: ClaimEmails :many
-- tenant: none, the outbound queue, which sends every company's mail.
-- The same five-minute lease as ClaimTexts.
UPDATE emails
SET status = 'sending', attempts = attempts + 1, next_attempt_at = NOW() + INTERVAL '5 minutes'
WHERE id IN (
    SELECT id FROM emails
    WHERE status = 'queued' AND next_attempt_at <= NOW()
    ORDER BY next_attempt_at
    LIMIT sqlc.arg(most)
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: ClaimEmailsByID :many
-- tenant: none, the outbound queue, which sends every company's mail.
-- As ClaimTextsByID (notify.email).
UPDATE emails
SET status = 'sending', attempts = attempts + 1, next_attempt_at = NOW() + INTERVAL '5 minutes'
WHERE id IN (
    SELECT id FROM emails
    WHERE id = ANY(sqlc.arg(ids)::uuid[]) AND status = 'queued' AND next_attempt_at <= NOW()
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: DueEmails :many
-- tenant: none, the outbound queue, which sends every company's mail.
-- order: any, among those due at one moment: each is sent on its own.
SELECT id FROM emails
WHERE status = 'queued' AND next_attempt_at <= NOW()
ORDER BY next_attempt_at
LIMIT sqlc.arg(most);

-- name: MarkEmailSent :exec
-- tenant: none, the outbound queue, which sends every company's mail.
UPDATE emails
SET status = 'sent',
    sent_at = NOW(),
    provider = sqlc.arg(provider),
    last_error = NULL,
    body = CASE WHEN sensitive THEN '[redacted]' ELSE body END
WHERE id = sqlc.arg(id);

-- name: RetryEmail :exec
-- tenant: none, the outbound queue, which sends every company's mail.
UPDATE emails
SET status = 'queued', last_error = sqlc.arg(last_error), next_attempt_at = sqlc.arg(next_attempt_at)
WHERE id = sqlc.arg(id);

-- name: MarkEmailFailed :exec
-- tenant: none, the outbound queue, which sends every company's mail.
UPDATE emails
SET status = 'failed',
    last_error = sqlc.arg(last_error),
    body = CASE WHEN sensitive THEN '[redacted]' ELSE body END
WHERE id = sqlc.arg(id);

-- name: ReleaseEmails :exec
-- tenant: none, the outbound queue, which sends every company's mail.
-- As ReleaseTexts.
UPDATE emails
SET status = 'queued', attempts = attempts - 1, next_attempt_at = NOW()
WHERE id = ANY(sqlc.arg(ids)::uuid[]) AND status = 'sending';

-- name: RequeueStuckEmails :exec
-- tenant: none, the outbound queue, which sends every company's mail.
UPDATE emails
SET status = 'queued'
WHERE status = 'sending' AND next_attempt_at < NOW();

-- name: DeleteOldEmails :exec
-- tenant: none, retention, across every company.
DELETE FROM emails WHERE created_at < sqlc.arg(before);

-- name: CountWaitingEmails :one
-- tenant: none, the figures of the whole platform.
-- Read off the partial index of the queue, so it is cheap to run every minute.
SELECT COUNT(*)::bigint AS waiting, COALESCE(EXTRACT(EPOCH FROM now() - MIN(created_at)), 0)::float8 AS oldest_seconds
FROM emails WHERE status = 'queued';
