-- name: ListDriversOnMap :many
-- The fleet map: where each active driver was last seen, within a week.
SELECT p.driver_id,
       u.full_name AS driver_name,
       u.phone AS driver_phone,
       ST_Y(p.coordinates)::float8 AS latitude,
       ST_X(p.coordinates)::float8 AS longitude,
       COALESCE(p.speed_kph, 0)::float8 AS speed_kph, p.battery_level, p.recorded_at,
       sm.last_sync_at,
       COALESCE(sm.tracking_paused, false)::bool AS tracking_paused,
       COALESCE(sm.power_saving, false)::bool AS power_saving
FROM driver_positions p
JOIN users u ON u.id = p.driver_id
LEFT JOIN sync_metadata sm ON sm.driver_id = p.driver_id
WHERE p.tenant_id = $1
  AND u.is_active
  AND p.recorded_at > NOW() - INTERVAL '7 days'
ORDER BY p.driver_id;

-- name: GetLatestDriverLocation :one
-- Where a driver's phone last was, however long ago.
SELECT latitude, longitude, speed_kph, recorded_at
FROM tracking_events
WHERE tenant_id = $1 AND driver_id = $2
ORDER BY recorded_at DESC
LIMIT 1;

-- name: ListLoadsOnMap :many
-- The loads that a driver has, newest first.
SELECT s.id, s.tracking_number, s.status, s.priority,
       s.destination_city, s.destination_lat, s.destination_lng,
       s.origin_city, s.origin_lat, s.origin_lng, s.driver_id,
       d.full_name AS driver_name, s.customer_name, s.estimated_delivery
FROM shipments s
LEFT JOIN users d ON d.id = s.driver_id
WHERE s.tenant_id = $1
  AND s.status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue')
ORDER BY s.created_at DESC, s.id
LIMIT 500;
