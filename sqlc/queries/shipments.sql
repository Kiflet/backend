-- Shipments with what other modules know of them (who drives, which
-- vehicle, positions, alert rules, proofs): read models for
-- the map and the timed checks, which move to reports. The shipments
-- table is the shipments module's (internal/modules/shipments).

-- name: ListRecentShipmentsByVehicle :many
SELECT s.*, d.full_name AS driver_name
FROM shipments s
LEFT JOIN users d ON d.id = s.driver_id
WHERE s.vehicle_id = $1 AND s.tenant_id = $2
ORDER BY s.created_at DESC, s.id
LIMIT $3;
