-- name: CreateShipmentEvent :one
INSERT INTO shipment_events (
    tenant_id, shipment_id, event_type, from_status, to_status,
    driver_id, previous_driver_id, actor_id, actor_name, source,
    note, reason, latitude, longitude, visible_to_driver, public, details, client_id, occurred_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, $14, $15, $16, $17, $18, $19
)
ON CONFLICT (shipment_id, client_id) WHERE client_id IS NOT NULL DO NOTHING
RETURNING *;

-- name: ListShipmentEvents :many
-- order: events are only added, so those of one moment stay as they were written.
SELECT * FROM shipment_events
WHERE shipment_id = $1 AND tenant_id = $2
ORDER BY occurred_at ASC, created_at ASC;

-- name: ListPublicShipmentEvents :many
-- tenant: none, the public tracking page: a load found by its tracking number.
-- A move told by SMS is shown once its time is known as the app dated it,
-- not as the text arrived.
-- order: events are only added, so those of one moment stay as they were written.
SELECT event_type, to_status, reason, occurred_at, latitude, longitude
FROM shipment_events e
WHERE e.shipment_id = $1 AND e.public
  AND NOT EXISTS (
      SELECT 1 FROM shipment_events d
      WHERE d.shipment_id = e.shipment_id AND d.event_type = 'status_updated'
        AND d.details->>'dates' = e.id::text)
ORDER BY e.occurred_at ASC, e.created_at ASC;

-- name: ListLatestEvents :many
-- What was saved last comes first; of one change's own events, saved at the
-- same moment, the one that happened last.
-- order: events are only added, so those of one moment stay as they were written.
SELECT sqlc.embed(e), s.tracking_number
FROM shipment_events e
JOIN shipments s ON s.id = e.shipment_id
WHERE e.tenant_id = $1
ORDER BY e.created_at DESC, e.occurred_at DESC
LIMIT $2;

-- name: ListDriverMessages :many
-- Notes and messages a dispatcher addressed to this driver, not the
-- driver's own: those the driver's feed names (ids), or with none named
-- the newest since a time, for a full download.
-- order: events are only added, so those of one moment stay as they were written.
SELECT e.id, e.shipment_id, e.event_type, e.to_status, e.note, e.actor_name, e.created_at, s.tracking_number
FROM shipment_events e
JOIN shipments s ON s.id = e.shipment_id AND s.tenant_id = e.tenant_id
WHERE e.tenant_id = sqlc.arg(tenant_id)
  AND e.driver_id = sqlc.arg(driver_id)
  AND e.visible_to_driver
  AND e.actor_id IS DISTINCT FROM sqlc.arg(driver_id)
  AND (sqlc.narg(ids)::uuid[] IS NULL OR e.id = ANY(sqlc.narg(ids)::uuid[]))
  AND e.created_at > sqlc.arg(since)
ORDER BY e.created_at DESC
LIMIT sqlc.arg(max_messages);

-- name: ListShipmentsUnassignedFromDriverSince :many
-- Shipments taken away from a driver since their last sync and not handed
-- back. Their device should stop showing them.
SELECT DISTINCT e.shipment_id
FROM shipment_events e
JOIN shipments s ON s.id = e.shipment_id
WHERE e.tenant_id = sqlc.arg(tenant_id)
  AND e.previous_driver_id = sqlc.arg(driver_id)
  AND e.created_at > sqlc.arg(since)
  AND (s.driver_id IS NULL OR s.driver_id <> sqlc.arg(driver_id));

-- name: WasAssignedTo :one
-- Whether a driver ever had the shipment, for a proof of delivery sent after
-- it was handed to someone else.
SELECT EXISTS (
    SELECT 1 FROM shipment_events
    WHERE tenant_id = $1 AND shipment_id = $2 AND event_type = 'assigned' AND driver_id = $3
);

-- name: HeldAmong :many
-- Which of these shipments a driver has or ever had, for the positions
-- their phone sends.
SELECT s.id FROM shipments s
WHERE s.tenant_id = sqlc.arg(tenant_id) AND s.id = ANY(sqlc.arg(ids)::uuid[])
  AND (s.driver_id = sqlc.arg(driver_id)::uuid OR EXISTS (
    SELECT 1 FROM shipment_events e
    WHERE e.tenant_id = s.tenant_id AND e.shipment_id = s.id AND e.event_type = 'assigned' AND e.driver_id = sqlc.arg(driver_id)::uuid
  ));

-- name: WasClientEventRefused :one
-- Whether an offline device's change was refused, if it was recorded: a
-- device sends a batch again when the answer to it was lost. One the
-- driver's own text had overtaken was not applied, but not refused either.
SELECT (event_type = 'conflict' AND NOT COALESCE((details->>'overtaken')::boolean, false))::boolean AS refused
FROM shipment_events
WHERE tenant_id = sqlc.arg(tenant_id) AND shipment_id = sqlc.arg(shipment_id) AND client_id = sqlc.arg(client_id)::text
LIMIT 1;

-- name: OnlyTextedSince :one
-- Whether a shipment's status has changed since a time, and only by the
-- driver's own texts.
SELECT COALESCE(bool_and(source = 'sms' AND actor_id IS NOT DISTINCT FROM sqlc.arg(driver_id)::uuid), false)::boolean AS only_texted
FROM shipment_events
WHERE tenant_id = sqlc.arg(tenant_id) AND shipment_id = sqlc.arg(shipment_id)
  AND event_type IN ('created', 'assigned', 'unassigned', 'status_changed')
  AND from_status IS DISTINCT FROM to_status
  AND occurred_at > sqlc.arg(since);

-- name: GetTextOfMove :one
-- The driver's text that told of a move their app made at a time: the first
-- to that status since, unless it told of another move.
SELECT t.* FROM shipment_events t
WHERE t.tenant_id = sqlc.arg(tenant_id) AND t.shipment_id = sqlc.arg(shipment_id)
  AND t.event_type = 'status_changed' AND t.source = 'sms' AND t.actor_id = sqlc.arg(driver_id)::uuid
  AND t.to_status = sqlc.arg(status)::text AND t.occurred_at > sqlc.arg(made_at)
  AND NOT EXISTS (
      SELECT 1 FROM shipment_events d
      WHERE d.tenant_id = t.tenant_id AND d.shipment_id = t.shipment_id
        AND d.event_type = 'status_updated' AND d.details->>'dates' = t.id::text)
ORDER BY t.occurred_at, t.created_at
LIMIT 1;
