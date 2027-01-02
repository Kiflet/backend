-- name: ListDriversOnTheRoad :many
-- Active drivers with a shipment assigned or under way: who a message to
-- "every driver on the road" reaches.
SELECT u.id, u.full_name, u.phone, sm.last_sync_at,
       COUNT(s.id)::bigint AS shipments
FROM users u
JOIN shipments s ON s.driver_id = u.id
     AND s.status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue')
LEFT JOIN sync_metadata sm ON sm.driver_id = u.id
WHERE u.tenant_id = $1 AND u.role = 'driver' AND u.is_active
GROUP BY u.id, u.full_name, u.phone, sm.last_sync_at
ORDER BY u.full_name, u.id;

-- name: CreateBroadcast :one
INSERT INTO broadcasts (tenant_id, body, sent_by, sender_name)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: AddBroadcastRecipient :exec
INSERT INTO broadcast_recipients (tenant_id, broadcast_id, driver_id, by_sms)
VALUES (sqlc.arg(tenant_id), sqlc.arg(broadcast_id), sqlc.arg(driver_id), sqlc.arg(by_sms))
ON CONFLICT DO NOTHING;

-- name: ListBroadcasts :many
SELECT b.id, b.body, b.sender_name, b.created_at,
       COUNT(r.driver_id)::bigint AS recipients,
       COUNT(r.driver_id) FILTER (WHERE r.by_sms)::bigint AS by_sms
FROM broadcasts b
LEFT JOIN broadcast_recipients r ON r.broadcast_id = b.id
WHERE b.tenant_id = $1
GROUP BY b.id
ORDER BY b.created_at DESC, b.id
LIMIT $2;

-- name: ListDriverBroadcasts :many
-- Messages to every driver on the road that reached this driver: those
-- the driver's feed names (ids), or with none named the newest since a
-- time, for a full download.
SELECT b.id, b.body, b.sender_name, b.created_at
FROM broadcasts b
JOIN broadcast_recipients r ON r.broadcast_id = b.id
WHERE b.tenant_id = sqlc.arg(tenant_id)
  AND r.driver_id = sqlc.arg(driver_id)
  AND (sqlc.narg(ids)::uuid[] IS NULL OR b.id = ANY(sqlc.narg(ids)::uuid[]))
  AND b.created_at > sqlc.arg(since)
ORDER BY b.created_at DESC, b.id
LIMIT sqlc.arg(max_messages);

-- name: DeleteOldBroadcasts :exec
-- tenant: none, retention, across every company.
DELETE FROM broadcasts WHERE created_at < $1;
