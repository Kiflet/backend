-- name: QueueText :one
INSERT INTO sms_messages (tenant_id, shipment_id, direction, phone, body, purpose, sensitive, status, segments)
VALUES (sqlc.narg(tenant_id), sqlc.narg(shipment_id), 'outbound', sqlc.arg(phone), sqlc.arg(body), sqlc.arg(purpose),
        sqlc.arg(sensitive), 'queued', sqlc.arg(segments))
RETURNING id;

-- name: RecordUnsentText :exec
-- A text refused before it was queued, kept for the company's log with why.
INSERT INTO sms_messages (tenant_id, shipment_id, direction, phone, body, purpose, status, last_error)
VALUES (sqlc.narg(tenant_id), sqlc.narg(shipment_id), 'outbound', sqlc.arg(phone), sqlc.arg(body), sqlc.arg(purpose),
        'skipped', sqlc.arg(last_error));

-- name: CountPartsSince :one
-- A company's texts queued or sent since a time, in SMS parts, for its
-- limits.
SELECT COALESCE(SUM(segments), 0)::bigint FROM sms_messages
WHERE tenant_id = sqlc.arg(tenant_id) AND direction = 'outbound' AND status IN ('queued', 'sending', 'sent')
  AND created_at >= sqlc.arg(since);

-- name: CountPartsSentSince :one
-- What a company has sent since a time, in SMS parts, for its usage.
SELECT COALESCE(SUM(segments), 0)::bigint FROM sms_messages
WHERE tenant_id = sqlc.arg(tenant_id) AND direction = 'outbound' AND status = 'sent' AND sent_at >= sqlc.arg(since);

-- name: CountCodesSince :one
-- tenant: none, a limit across the platform, on texted codes.
-- Verification codes queued or sent across the platform, for the daily
-- budget.
SELECT COUNT(*) FROM sms_messages
WHERE purpose = 'otp' AND direction = 'outbound' AND status IN ('queued', 'sending', 'sent')
  AND created_at >= sqlc.arg(since);

-- name: ClaimTexts :many
-- tenant: none, the outbound queue, which sends every company's texts.
-- SKIP LOCKED lets several workers drain the queue without sending the same
-- text twice.
-- The claim is a five-minute lease: next_attempt_at moves to when the row may
-- be reclaimed if this process dies before recording the outcome. Codes
-- and passwords, which someone is waiting for, are claimed apart from the
-- other texts (codes), by a sender of their own.
UPDATE sms_messages
SET status = 'sending', attempts = attempts + 1, next_attempt_at = NOW() + INTERVAL '5 minutes'
WHERE id IN (
    SELECT id FROM sms_messages
    WHERE status = 'queued' AND next_attempt_at <= NOW()
      AND (purpose IN ('otp', 'credential')) = sqlc.arg(codes)::bool
    ORDER BY next_attempt_at
    LIMIT sqlc.arg(most)
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: ClaimTextsByID :many
-- tenant: none, the outbound queue, which sends every company's texts.
-- ClaimTexts for the texts RabbitMQ named (notify.sms): those still queued
-- and due. One sent already, held by another worker or waiting for a retry
-- is left alone.
UPDATE sms_messages
SET status = 'sending', attempts = attempts + 1, next_attempt_at = NOW() + INTERVAL '5 minutes'
WHERE id IN (
    SELECT id FROM sms_messages
    WHERE id = ANY(sqlc.arg(ids)::uuid[]) AND status = 'queued' AND next_attempt_at <= NOW()
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: DueTexts :many
-- tenant: none, the outbound queue, which sends every company's texts.
-- Texts due to be sent, for the sweeper to hand to RabbitMQ: retries whose
-- time has come, and any whose message was lost. codes as in ClaimTexts.
-- order: any, among those due at one moment: each is sent on its own.
SELECT id FROM sms_messages
WHERE status = 'queued' AND next_attempt_at <= NOW()
  AND (purpose IN ('otp', 'credential')) = sqlc.arg(codes)::bool
ORDER BY next_attempt_at
LIMIT sqlc.arg(most);

-- name: MarkTextSent :exec
-- tenant: none, the outbound queue, which sends every company's texts.
UPDATE sms_messages
SET status = 'sent',
    sent_at = NOW(),
    provider = sqlc.arg(provider),
    provider_message_id = sqlc.narg(provider_message_id),
    last_error = NULL,
    body = CASE WHEN sensitive THEN '[redacted]' ELSE body END
WHERE id = sqlc.arg(id);

-- name: RetryText :exec
-- tenant: none, the outbound queue, which sends every company's texts.
UPDATE sms_messages
SET status = 'queued', last_error = sqlc.arg(last_error), next_attempt_at = sqlc.arg(next_attempt_at)
WHERE id = sqlc.arg(id);

-- name: EndText :exec
-- tenant: none, the outbound queue, which sends every company's texts.
-- A text that won't be sent: failed or skipped, and why.
UPDATE sms_messages
SET status = sqlc.arg(status),
    last_error = sqlc.arg(last_error),
    body = CASE WHEN sensitive THEN '[redacted]' ELSE body END
WHERE id = sqlc.arg(id);

-- name: ReleaseTexts :exec
-- tenant: none, the outbound queue, which sends every company's texts.
-- Hands back texts claimed but not yet tried when the process stops, so the
-- next one sends them at once instead of after the lease.
UPDATE sms_messages
SET status = 'queued', attempts = attempts - 1, next_attempt_at = NOW()
WHERE id = ANY(sqlc.arg(ids)::uuid[]) AND status = 'sending';

-- name: RequeueStuckTexts :exec
-- tenant: none, the outbound queue, which sends every company's texts.
-- A process that died mid-send leaves rows in 'sending' past their lease.
UPDATE sms_messages
SET status = 'queued'
WHERE status = 'sending' AND next_attempt_at < NOW();

-- name: ListTexts :many
SELECT m.*, s.tracking_number
FROM sms_messages m
LEFT JOIN shipments s ON s.id = m.shipment_id AND s.tenant_id = m.tenant_id
WHERE m.tenant_id = sqlc.arg(tenant_id)
ORDER BY m.created_at DESC, m.id
LIMIT sqlc.arg(most) OFFSET sqlc.arg(skip);

-- name: CountTexts :one
SELECT COUNT(*) FROM sms_messages WHERE tenant_id = sqlc.arg(tenant_id);

-- name: DeleteOldTexts :exec
-- tenant: none, retention, across every company.
DELETE FROM sms_messages WHERE created_at < sqlc.arg(before);

-- name: CountWaitingTexts :one
-- tenant: none, the figures of the whole platform.
-- Read off the partial index of the queue, so it is cheap to run every minute.
SELECT COUNT(*)::bigint AS waiting, COALESCE(EXTRACT(EPOCH FROM now() - MIN(created_at)), 0)::float8 AS oldest_seconds
FROM sms_messages WHERE status = 'queued';
