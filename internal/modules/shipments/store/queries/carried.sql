-- What a company's drivers and vehicles have carried, for the fleet's pages.

-- name: CountCarriedByDriver :one
-- What a driver has now, and what they have delivered. Today and this month began when the
-- caller says: the database's own day is UTC's, which begins at three in the morning in
-- Addis Ababa.
SELECT
    COUNT(*) FILTER (WHERE status = 'delivered' AND actual_delivery >= sqlc.arg(day_began)::timestamptz)::bigint AS today,
    COUNT(*) FILTER (WHERE status = 'delivered' AND actual_delivery >= sqlc.arg(month_began)::timestamptz)::bigint AS month,
    COUNT(*) FILTER (WHERE status = 'delivered')::bigint AS total,
    COUNT(*) FILTER (WHERE status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue'))::bigint AS active
FROM shipments
WHERE driver_id = sqlc.arg(driver_id) AND tenant_id = sqlc.arg(tenant_id);

-- name: SummariseDriver :one
-- How the loads that a driver was given since a time went.
SELECT
    COUNT(*) FILTER (WHERE shipments.status = 'delivered')::bigint AS delivered,
    COUNT(*) FILTER (WHERE shipments.status = 'delivered' AND shipments.estimated_delivery IS NOT NULL
                       AND shipments.actual_delivery <= shipments.estimated_delivery)::bigint AS on_time,
    COUNT(*) FILTER (WHERE shipments.status = 'delivered' AND shipments.estimated_delivery IS NOT NULL)::bigint AS with_eta,
    COALESCE(AVG(EXTRACT(EPOCH FROM (shipments.actual_delivery - COALESCE(shipments.picked_up_at, shipments.created_at))) / 3600.0)
        FILTER (WHERE shipments.status = 'delivered'), 0)::float8 AS avg_hours,
    COUNT(*) FILTER (WHERE EXISTS (
        SELECT 1 FROM shipment_events e
        WHERE e.shipment_id = shipments.id AND e.event_type = 'status_changed' AND e.to_status = 'issue'
    ))::bigint AS with_issues
FROM shipments
WHERE shipments.driver_id = sqlc.arg(driver_id) AND shipments.tenant_id = sqlc.arg(tenant_id)
  AND shipments.created_at >= sqlc.arg(since);

-- name: ListRecentShipmentsByVehicle :many
-- The latest loads that a vehicle carried, with their drivers.
SELECT sqlc.embed(s), d.full_name AS driver_name
FROM shipments s
LEFT JOIN users d ON d.id = s.driver_id AND d.tenant_id = s.tenant_id
WHERE s.vehicle_id = $1 AND s.tenant_id = $2
ORDER BY s.created_at DESC, s.id
LIMIT $3;
