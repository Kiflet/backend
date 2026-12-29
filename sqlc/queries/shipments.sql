-- Shipments with what other modules know of them (who drives, which
-- vehicle, positions, alert rules, proofs): read models for
-- the map and the timed checks, which move to reports. The shipments
-- table is the shipments module's (internal/modules/shipments).

-- name: ListActiveShipmentsForMap :many
SELECT s.id, s.tracking_number, s.status, s.priority,
       s.destination_city, s.destination_lat, s.destination_lng,
       s.origin_city, s.origin_lat, s.origin_lng, s.driver_id,
       d.full_name AS driver_name, s.customer_name, s.estimated_delivery
FROM shipments s
LEFT JOIN users d ON d.id = s.driver_id
WHERE s.tenant_id = $1
  AND s.status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue')
ORDER BY s.created_at DESC
LIMIT 500;

-- name: ListOverdueShipments :many
-- Across tenants: the job that raises ETA alerts runs once for the platform.
-- Only loads on the road can be late; one not yet collected is caught by
-- ListPickupOverdue. The episode identifies the ETA the alert is about.
-- Loads already alerted for that ETA are left out, so a backlog of more
-- than a run's worth is worked through, oldest first, over the next runs.
-- How late counts is the company's rule (alert_rules.late_minutes).
SELECT s.id, s.tenant_id, s.tracking_number, s.driver_id, s.estimated_delivery,
       floor(extract(epoch FROM s.estimated_delivery))::bigint::text AS episode
FROM shipments s
LEFT JOIN alert_rules r ON r.tenant_id = s.tenant_id
WHERE s.status IN ('in_transit', 'delayed', 'arrived', 'issue')
  AND COALESCE(r.late_on, true)
  AND s.estimated_delivery IS NOT NULL
  AND s.estimated_delivery < NOW() - make_interval(mins => COALESCE(r.late_minutes, 0))
  AND NOT EXISTS (
      SELECT 1 FROM alerts a
      WHERE a.tenant_id = s.tenant_id AND a.alert_type = 'eta_exceeded' AND a.shipment_id = s.id
        AND a.episode = floor(extract(epoch FROM s.estimated_delivery))::bigint::text)
ORDER BY s.estimated_delivery
LIMIT 1000;

-- name: ListPickupOverdue :many
-- Loads still waiting to be collected well after their planned pickup, not
-- yet alerted for that pickup time, oldest first.
SELECT s.id, s.tenant_id, s.tracking_number, s.driver_id, s.status, s.planned_pickup_at,
       floor(extract(epoch FROM s.planned_pickup_at))::bigint::text AS episode
FROM shipments s
WHERE s.status IN ('pending', 'assigned')
  AND s.planned_pickup_at IS NOT NULL
  AND s.planned_pickup_at < sqlc.arg(due_before)
  AND NOT EXISTS (
      SELECT 1 FROM alerts a
      WHERE a.tenant_id = s.tenant_id AND a.alert_type = 'pickup_overdue' AND a.shipment_id = s.id
        AND a.episode = floor(extract(epoch FROM s.planned_pickup_at))::bigint::text)
ORDER BY s.planned_pickup_at
LIMIT 1000;

-- name: ListRecentShipmentsByVehicle :many
SELECT s.*, d.full_name AS driver_name
FROM shipments s
LEFT JOIN users d ON d.id = s.driver_id
WHERE s.vehicle_id = $1 AND s.tenant_id = $2
ORDER BY s.created_at DESC
LIMIT $3;
