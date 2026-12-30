-- The outbox of messages to webhooks: each is written with the change that it tells of,
-- and claimed from here by whoever sends it. A claim is a lease of five minutes. A paused
-- webhook's messages wait for it.

-- name: QueueMessages :many
-- One to each of the company's webhooks that asked for this event.
INSERT INTO webhook_deliveries (tenant_id, endpoint_id, event_id, event_type, shipment_id, payload)
SELECT e.tenant_id, e.id, sqlc.arg(event_id), sqlc.arg(event_type)::text, sqlc.arg(shipment_id)::uuid, sqlc.arg(payload)
FROM webhook_endpoints e
WHERE e.tenant_id = sqlc.arg(tenant_id) AND sqlc.arg(event_type)::text = ANY(e.events)
RETURNING id;

-- name: QueueMessageTo :one
-- One to a webhook, whatever it asked for: a test.
INSERT INTO webhook_deliveries (tenant_id, endpoint_id, event_id, event_type, payload)
VALUES (sqlc.arg(tenant_id), sqlc.arg(endpoint_id), sqlc.arg(event_id), sqlc.arg(event_type), sqlc.arg(payload))
RETURNING id;

-- name: ListMessages :many
SELECT d.*, s.tracking_number
FROM webhook_deliveries d
LEFT JOIN shipments s ON s.id = d.shipment_id AND s.tenant_id = d.tenant_id
WHERE d.endpoint_id = sqlc.arg(endpoint_id) AND d.tenant_id = sqlc.arg(tenant_id)
ORDER BY d.created_at DESC, d.id
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- name: SendMessageAgain :one
-- From the start of its retries.
UPDATE webhook_deliveries
SET status = 'queued', attempts = 0, next_attempt_at = NOW()
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND endpoint_id = sqlc.arg(endpoint_id)
  AND status IN ('delivered', 'failed')
RETURNING id;

-- name: ClaimMessages :many
-- tenant: none, the webhook queue, which delivers every company's events.
UPDATE webhook_deliveries
SET status = 'sending', attempts = attempts + 1, next_attempt_at = NOW() + INTERVAL '5 minutes'
WHERE id IN (
    SELECT d.id FROM webhook_deliveries d
    JOIN webhook_endpoints e ON e.id = d.endpoint_id
    WHERE d.status = 'queued' AND d.next_attempt_at <= NOW() AND e.active
    ORDER BY d.next_attempt_at
    LIMIT sqlc.arg(most)
    FOR UPDATE OF d SKIP LOCKED
)
RETURNING *;

-- name: ClaimMessagesByID :many
-- tenant: none, the webhook queue, which delivers every company's events.
-- Those that a message on webhook.deliver names.
UPDATE webhook_deliveries
SET status = 'sending', attempts = attempts + 1, next_attempt_at = NOW() + INTERVAL '5 minutes'
WHERE id IN (
    SELECT d.id FROM webhook_deliveries d
    JOIN webhook_endpoints e ON e.id = d.endpoint_id
    WHERE d.id = ANY(sqlc.arg(ids)::uuid[]) AND d.status = 'queued' AND d.next_attempt_at <= NOW() AND e.active
    FOR UPDATE OF d SKIP LOCKED
)
RETURNING *;

-- name: DueMessages :many
-- tenant: none, the webhook queue, which delivers every company's events.
-- Not a paused webhook's: they would go round until it is resumed.
-- order: any, among those due at one moment: each is sent on its own.
SELECT d.id FROM webhook_deliveries d
JOIN webhook_endpoints e ON e.id = d.endpoint_id
WHERE d.status = 'queued' AND d.next_attempt_at <= NOW() AND e.active
ORDER BY d.next_attempt_at
LIMIT sqlc.arg(most);

-- name: GetTarget :one
-- Where a claimed message goes, read as it is sent: a changed address or secret is for
-- the messages still waiting too.
SELECT url, secret, active FROM webhook_endpoints WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: MarkMessageDelivered :exec
UPDATE webhook_deliveries
SET status = 'delivered', delivered_at = NOW(), response_status = sqlc.arg(response_status),
    response_body = sqlc.arg(response_body), duration_ms = sqlc.arg(duration_ms), last_error = NULL
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: RetryMessage :exec
UPDATE webhook_deliveries
SET status = 'queued', response_status = sqlc.arg(response_status), response_body = sqlc.arg(response_body),
    duration_ms = sqlc.arg(duration_ms), last_error = sqlc.arg(last_error), next_attempt_at = sqlc.arg(next_attempt_at)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: MarkMessageFailed :exec
UPDATE webhook_deliveries
SET status = 'failed', response_status = sqlc.arg(response_status), response_body = sqlc.arg(response_body),
    duration_ms = sqlc.arg(duration_ms), last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: ReleaseMessages :exec
-- tenant: none, the webhook queue, which delivers every company's events.
-- Claimed and not begun: another worker may send them at once.
UPDATE webhook_deliveries
SET status = 'queued', attempts = attempts - 1, next_attempt_at = NOW()
WHERE id = ANY(sqlc.arg(ids)::uuid[]) AND status = 'sending';

-- name: RequeueStuckMessages :exec
-- tenant: none, the webhook queue, which delivers every company's events.
-- Those whose worker died as it sent them.
UPDATE webhook_deliveries
SET status = 'queued'
WHERE status = 'sending' AND next_attempt_at < NOW();

-- name: DeleteOldMessages :exec
-- tenant: none, retention, across every company.
DELETE FROM webhook_deliveries WHERE created_at < sqlc.arg(before);
