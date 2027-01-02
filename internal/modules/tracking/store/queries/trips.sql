-- name: ListShipmentRoute :many
-- A truck carries several shipments at once and its pings are attributed to
-- only one of them, so a shipment's route is the driver's track over the time
-- the shipment was on board, plus anything explicitly tagged to it.
-- The newest max_points positions, oldest first, so a long trip still ends
-- where the truck is now. None is from before the shipment was booked or
-- on board (not_before), which spares looking in every day's partition.
-- order: where a truck was at one moment is told as well by either position.
SELECT latest.* FROM (
    SELECT latitude, longitude, accuracy_meters, speed_kph, battery_level, recorded_at
    FROM tracking_events
    WHERE tenant_id = sqlc.arg(tenant_id)
      AND recorded_at >= sqlc.arg(not_before)
      AND (
        shipment_id = sqlc.arg(shipment_id)
        OR (sqlc.narg(driver_id)::uuid IS NOT NULL
            AND driver_id = sqlc.narg(driver_id)::uuid
            AND recorded_at >= sqlc.arg(window_start)
            AND recorded_at <= sqlc.arg(window_end))
      )
    ORDER BY recorded_at DESC
    LIMIT sqlc.arg(max_points)
) latest
ORDER BY latest.recorded_at ASC;

-- name: GetLatestShipmentPosition :one
-- Where a shipment on the road was last seen, for the public tracking page:
-- its driver's newest position, or one sent for the shipment itself by a
-- driver who had it before.
SELECT p.latitude, p.longitude, p.recorded_at
FROM (
    SELECT ST_Y(dp.coordinates)::float8 AS latitude, ST_X(dp.coordinates)::float8 AS longitude, dp.recorded_at
    FROM driver_positions dp
    WHERE dp.tenant_id = sqlc.arg(tenant_id) AND dp.driver_id = sqlc.narg(driver_id)::uuid
      AND dp.recorded_at >= sqlc.arg(window_start)
    UNION ALL
    (SELECT t.latitude, t.longitude, t.recorded_at
     FROM tracking_events t
     WHERE t.tenant_id = sqlc.arg(tenant_id) AND t.shipment_id = sqlc.arg(shipment_id)
       AND t.recorded_at >= sqlc.arg(window_start)
     ORDER BY t.recorded_at DESC
     LIMIT 1)
) p
ORDER BY p.recorded_at DESC
LIMIT 1;
