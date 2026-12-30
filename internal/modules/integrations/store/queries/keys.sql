-- The public API's keys (FR-046).

-- name: CreateKey :one
INSERT INTO api_keys (tenant_id, name, prefix, key_hash, created_by)
VALUES (sqlc.arg(tenant_id), sqlc.arg(name), sqlc.arg(prefix), sqlc.arg(key_hash), sqlc.arg(created_by))
RETURNING *;

-- name: ListKeys :many
-- Those that work first.
SELECT * FROM api_keys WHERE tenant_id = sqlc.arg(tenant_id) ORDER BY revoked_at IS NOT NULL, created_at DESC, id;

-- name: CountWorkingKeys :one
SELECT COUNT(*) FROM api_keys WHERE tenant_id = sqlc.arg(tenant_id) AND revoked_at IS NULL;

-- name: FindKey :one
-- The one query not scoped by company: the key is what says which company.
SELECT k.id, k.tenant_id, k.name, t.is_active AS tenant_active
FROM api_keys k
JOIN tenants t ON t.id = k.tenant_id
WHERE k.key_hash = sqlc.arg(key_hash) AND k.revoked_at IS NULL;

-- name: TouchKey :exec
-- tenant: none, the key that was just authenticated, by its ID.
-- At most one write a minute, however busy the key.
UPDATE api_keys SET last_used_at = NOW()
WHERE id = sqlc.arg(id) AND (last_used_at IS NULL OR last_used_at < NOW() - INTERVAL '1 minute');

-- name: RevokeKey :one
UPDATE api_keys SET revoked_at = NOW()
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND revoked_at IS NULL
RETURNING *;
