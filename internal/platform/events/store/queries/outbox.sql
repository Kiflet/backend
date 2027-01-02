-- The events that wait for RabbitMQ, and what its consumers have handled.

-- name: WriteEvent :exec
-- An event, on kiflet.events and routed by its type. The company is none for the platform's.
INSERT INTO event_outbox (id, tenant_id, type, version, exchange, routing_key, payload, created_at, trace_id)
VALUES (sqlc.arg(id), sqlc.narg(tenant_id), sqlc.arg(type)::text, 1, 'kiflet.events', sqlc.arg(type)::text,
        sqlc.arg(payload), sqlc.arg(created_at), sqlc.narg(trace_id));

-- name: ClaimEvents :many
-- tenant: none, the event relay, which publishes every company's events.
-- order: any, among one change's events: who hears of them can't count on which is first.
-- The next events to publish, oldest first. Run in a transaction that marks them sent or
-- failed before it commits; SKIP LOCKED lets a second relay take others instead of waiting.
SELECT id, tenant_id, type, version, exchange, routing_key, payload, trace_id, created_at, attempts
FROM event_outbox
WHERE sent_at IS NULL AND available_at <= now()
ORDER BY created_at
LIMIT sqlc.arg(max_events)
FOR UPDATE SKIP LOCKED;

-- name: MarkEventsSent :exec
-- tenant: none, the event relay, which publishes every company's events.
UPDATE event_outbox SET sent_at = now(), attempts = attempts + 1, last_error = NULL
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: MarkEventsFailed :exec
-- tenant: none, the event relay, which publishes every company's events.
-- A publish that failed is tried again after delay.
UPDATE event_outbox
SET attempts = attempts + 1, last_error = sqlc.arg(last_error),
    available_at = now() + make_interval(secs => sqlc.arg(delay_seconds)::float8)
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: CountWaitingEvents :one
-- tenant: none, the event relay, which publishes every company's events.
SELECT count(*)::int AS waiting,
       COALESCE(EXTRACT(EPOCH FROM now() - min(created_at)), 0)::float8 AS oldest_seconds
FROM event_outbox
WHERE sent_at IS NULL;

-- name: DeleteSentEvents :exec
-- tenant: none, retention, across every company.
DELETE FROM event_outbox WHERE sent_at < sqlc.arg(before)::timestamptz;

-- name: DeleteHandledMessages :exec
-- tenant: none, retention, across every company.
DELETE FROM processed_messages WHERE processed_at < sqlc.arg(before);
