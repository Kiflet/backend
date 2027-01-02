-- The addresses of a company's own that are told what happens to its loads (FR-047).

-- name: CreateWebhook :one
INSERT INTO webhook_endpoints (tenant_id, url, events, secret, created_by)
VALUES (sqlc.arg(tenant_id), sqlc.arg(url), sqlc.arg(events), sqlc.arg(secret), sqlc.arg(created_by))
RETURNING *;

-- name: ListWebhooks :many
-- One that has delivered nothing did so last at Go's zero time.
SELECT e.*,
       (SELECT COUNT(*) FROM webhook_deliveries d
        WHERE d.endpoint_id = e.id AND d.tenant_id = e.tenant_id AND d.status = 'failed'
          AND d.created_at > NOW() - INTERVAL '7 days')::bigint AS failed_week,
       COALESCE((SELECT MAX(d.delivered_at) FROM webhook_deliveries d
                 WHERE d.endpoint_id = e.id AND d.tenant_id = e.tenant_id),
                '0001-01-01 00:00:00+00')::timestamptz AS last_delivered_at
FROM webhook_endpoints e
WHERE e.tenant_id = sqlc.arg(tenant_id)
ORDER BY e.created_at, e.id;

-- name: CountWebhooks :one
SELECT COUNT(*) FROM webhook_endpoints WHERE tenant_id = sqlc.arg(tenant_id);

-- name: GetWebhook :one
SELECT * FROM webhook_endpoints WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: HoldWebhook :one
SELECT * FROM webhook_endpoints WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) FOR UPDATE;

-- name: ChangeWebhook :exec
UPDATE webhook_endpoints SET url = sqlc.arg(url), events = sqlc.arg(events)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: SetWebhookActive :one
UPDATE webhook_endpoints SET active = sqlc.arg(active)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id)
RETURNING *;

-- name: SetWebhookSecret :one
UPDATE webhook_endpoints SET secret = sqlc.arg(secret)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id)
RETURNING *;

-- name: DeleteWebhook :one
DELETE FROM webhook_endpoints WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id)
RETURNING *;
