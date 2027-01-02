-- What the office is told of. An alert is open until it is resolved: by someone, or by
-- what happens to its load.

-- name: CreateAlert :one
-- An open alert for the same subject and type already covers this one, and
-- an alert of the same episode was raised before, even if dismissed since:
-- the unique indexes turn either duplicate into a no-op and no row returns.
INSERT INTO alerts (tenant_id, shipment_id, driver_id, vehicle_id, alert_type, severity, message, episode)
VALUES ($1, $2, $3, sqlc.narg(vehicle_id), $4, $5, $6, sqlc.narg(episode))
ON CONFLICT DO NOTHING
RETURNING id;

-- name: ListAlerts :many
SELECT a.id, a.alert_type, a.severity, a.message, a.created_at, a.acknowledged_at, a.resolution_note,
       a.shipment_id, a.driver_id, a.vehicle_id, s.tracking_number, s.destination_city, s.customer_name, s.customer_phone,
       d.full_name AS driver_name, d.phone AS driver_phone, vh.plate_number AS vehicle_plate, rb.full_name AS resolved_by_name
FROM alerts a
LEFT JOIN shipments s ON s.id = a.shipment_id AND s.tenant_id = a.tenant_id
LEFT JOIN users d ON d.id = a.driver_id AND d.tenant_id = a.tenant_id
LEFT JOIN vehicles vh ON vh.id = a.vehicle_id AND vh.tenant_id = a.tenant_id
LEFT JOIN users rb ON rb.id = a.acknowledged_by AND rb.tenant_id = a.tenant_id
WHERE a.tenant_id = sqlc.arg(tenant_id)
  AND (NOT sqlc.arg(open_only)::bool OR a.acknowledged_at IS NULL)
  AND (cardinality(sqlc.arg(severities)::text[]) = 0 OR a.severity = ANY(sqlc.arg(severities)::text[]))
  AND (sqlc.narg(alert_type)::text IS NULL OR a.alert_type = sqlc.narg(alert_type)::text)
  AND (sqlc.narg(resolved_since)::timestamptz IS NULL OR a.acknowledged_at >= sqlc.narg(resolved_since)::timestamptz)
ORDER BY a.created_at DESC, a.id
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- name: CountAlerts :one
SELECT COUNT(*) FROM alerts
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (NOT sqlc.arg(open_only)::bool OR acknowledged_at IS NULL)
  AND (cardinality(sqlc.arg(severities)::text[]) = 0 OR severity = ANY(sqlc.arg(severities)::text[]))
  AND (sqlc.narg(alert_type)::text IS NULL OR alert_type = sqlc.narg(alert_type)::text)
  AND (sqlc.narg(resolved_since)::timestamptz IS NULL OR acknowledged_at >= sqlc.narg(resolved_since)::timestamptz);

-- name: CountUnreadAlerts :one
-- One person's badge: open alerts raised since they last opened the list.
SELECT COUNT(*) FROM alerts a
WHERE a.tenant_id = sqlc.arg(tenant_id) AND a.read_at IS NULL
  AND a.created_at > COALESCE(
      (SELECT u.alerts_seen_at FROM users u WHERE u.id = sqlc.arg(user_id) AND u.tenant_id = sqlc.arg(tenant_id)),
      '-infinity'::timestamptz);

-- name: MarkAlertsSeen :exec
UPDATE users SET alerts_seen_at = NOW()
WHERE id = sqlc.arg(user_id) AND tenant_id = sqlc.arg(tenant_id);

-- name: AcknowledgeAlert :execrows
UPDATE alerts
SET acknowledged_at = COALESCE(acknowledged_at, NOW()),
    acknowledged_by = COALESCE(acknowledged_by, $3),
    resolution_note = COALESCE(resolution_note, sqlc.narg(resolution_note)),
    read_at = COALESCE(read_at, NOW())
WHERE id = $1 AND tenant_id = $2;

-- name: AcknowledgeShipmentAlerts :exec
-- A shipment that reaches a final state resolves whatever was open on it.
UPDATE alerts
SET acknowledged_at = NOW(), read_at = COALESCE(read_at, NOW())
WHERE tenant_id = sqlc.arg(tenant_id) AND shipment_id = sqlc.arg(shipment_id) AND acknowledged_at IS NULL
  AND alert_type = ANY(sqlc.arg(alert_types)::text[]);

-- name: AcknowledgeDriverAlerts :exec
-- tenant: none, the driver's own alerts, by the driver's ID, which belongs to one company.
-- A driver who syncs again is no longer offline.
UPDATE alerts
SET acknowledged_at = NOW(), read_at = COALESCE(read_at, NOW())
WHERE driver_id = $1 AND alert_type = $2 AND acknowledged_at IS NULL;

-- name: AcknowledgePapersAlerts :exec
-- Papers renewed: what was open about the old date is resolved.
UPDATE alerts
SET acknowledged_at = NOW(), read_at = COALESCE(read_at, NOW())
WHERE tenant_id = sqlc.arg(tenant_id) AND alert_type = sqlc.arg(alert_type) AND acknowledged_at IS NULL
  AND (driver_id = sqlc.narg(driver_id) OR vehicle_id = sqlc.narg(vehicle_id))
  AND episode IS DISTINCT FROM sqlc.narg(keep_episode);

-- name: DeleteOldAlerts :exec
-- tenant: none, retention, across every company.
DELETE FROM alerts WHERE created_at < $1;
