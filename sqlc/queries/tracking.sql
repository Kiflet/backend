-- name: CreateTrackingEvents :exec
-- tenant: none, a batch holds many companies' fixes, each with its own
-- tenant_id, checked when its phone synced.
-- Many syncs' GPS fixes in one statement: a phone back from a day without
-- signal sends thousands, and a tracking worker takes hundreds of phones'
-- syncs at a time. The arrays run in parallel, one element a fix, with -1
-- standing for a missing number, since an array here can't hold NULL.
--
-- client_id is the ID the phone gave the fix. A phone that never heard the
-- answer sends the fix again, and its time comes out a moment apart from the
-- first, the phone's clock being measured anew with each request: a fix of
-- the driver's with the same ID within two minutes is the same one. Two
-- workers given one sync at once have the same times, and the key stops the
-- second.
INSERT INTO tracking_events (
    recorded_at, synced_at, latitude, longitude, tenant_id, driver_id, shipment_id, client_id,
    accuracy_meters, speed_kph, heading, battery_level
)
SELECT p.recorded_at, NOW(), p.latitude, p.longitude, p.tenant_id, p.driver_id, p.shipment_id, p.client_id,
       NULLIF(p.accuracy_meters, -1), NULLIF(p.speed_kph, -1), NULLIF(p.heading, -1), NULLIF(p.battery_level, -1)
FROM (
    -- Set-returning functions side by side in one SELECT run in step.
    SELECT unnest(sqlc.arg(tenant_ids)::uuid[]) AS tenant_id,
           unnest(sqlc.arg(driver_ids)::uuid[]) AS driver_id,
           unnest(sqlc.arg(shipment_ids)::uuid[]) AS shipment_id,
           unnest(sqlc.arg(longitudes)::float8[]) AS longitude,
           unnest(sqlc.arg(latitudes)::float8[]) AS latitude,
           unnest(sqlc.arg(accuracies)::real[]) AS accuracy_meters,
           unnest(sqlc.arg(speeds)::real[]) AS speed_kph,
           unnest(sqlc.arg(headings)::real[]) AS heading,
           unnest(sqlc.arg(batteries)::smallint[]) AS battery_level,
           unnest(sqlc.arg(recorded)::timestamptz[]) AS recorded_at,
           unnest(sqlc.arg(client_ids)::uuid[]) AS client_id
) p
-- A look into the key for each fix (LIMIT keeps it one, whatever the
-- planner thinks of the batch).
LEFT JOIN LATERAL (
    SELECT true AS stored FROM tracking_events t
    WHERE t.driver_id = p.driver_id AND t.client_id = p.client_id
      AND t.recorded_at BETWEEN p.recorded_at - INTERVAL '2 minutes' AND p.recorded_at + INTERVAL '2 minutes'
    LIMIT 1
) had ON true
WHERE had.stored IS NULL
-- A driver's fixes side by side, as they are read; and two workers given
-- the same sync wait for each other instead of deadlocking.
ORDER BY p.driver_id, p.recorded_at, p.client_id
ON CONFLICT (driver_id, recorded_at, client_id) DO NOTHING;

-- name: LockDriverPositions :many
-- tenant: none, as CreateTrackingEvents.
-- What is known of where these drivers are, held until the transaction
-- ends, so that two workers with positions of one driver take turns.
SELECT driver_id, recorded_at,
       COALESCE(ST_Y(standing_at), ST_Y(coordinates))::float8 AS standing_lat,
       COALESCE(ST_X(standing_at), ST_X(coordinates))::float8 AS standing_lng,
       COALESCE(standing_since, recorded_at)::timestamptz AS standing_since
FROM driver_positions
WHERE driver_id = ANY(sqlc.arg(driver_ids)::uuid[])
ORDER BY driver_id
FOR UPDATE;

-- name: SetDriverPositions :many
-- tenant: none, as CreateTrackingEvents.
-- Keeps each driver's newest position for the fleet map, and since when
-- they have been standing there. An older fix, from a phone sending what it
-- saved while offline, changes nothing. A driver is in the arrays once; -1
-- stands for a missing number. Returns the drivers who moved.
INSERT INTO driver_positions (driver_id, tenant_id, coordinates, speed_kph, battery_level, recorded_at, standing_at, standing_since)
SELECT p.driver_id, p.tenant_id, ST_SetSRID(ST_MakePoint(p.longitude, p.latitude), 4326),
       NULLIF(p.speed_kph, -1), NULLIF(p.battery_level, -1), p.recorded_at,
       ST_SetSRID(ST_MakePoint(p.standing_lng, p.standing_lat), 4326), p.standing_since
FROM (
    SELECT unnest(sqlc.arg(driver_ids)::uuid[]) AS driver_id,
           unnest(sqlc.arg(tenant_ids)::uuid[]) AS tenant_id,
           unnest(sqlc.arg(longitudes)::float8[]) AS longitude,
           unnest(sqlc.arg(latitudes)::float8[]) AS latitude,
           unnest(sqlc.arg(speeds)::float8[]) AS speed_kph,
           unnest(sqlc.arg(batteries)::int[]) AS battery_level,
           unnest(sqlc.arg(recorded)::timestamptz[]) AS recorded_at,
           unnest(sqlc.arg(standing_lngs)::float8[]) AS standing_lng,
           unnest(sqlc.arg(standing_lats)::float8[]) AS standing_lat,
           unnest(sqlc.arg(standing_since)::timestamptz[]) AS standing_since
) p
-- In one order, so that two workers never wait for each other.
ORDER BY p.driver_id
ON CONFLICT (driver_id) DO UPDATE
SET tenant_id = EXCLUDED.tenant_id, coordinates = EXCLUDED.coordinates, speed_kph = EXCLUDED.speed_kph,
    battery_level = EXCLUDED.battery_level, recorded_at = EXCLUDED.recorded_at,
    standing_at = EXCLUDED.standing_at, standing_since = EXCLUDED.standing_since
WHERE EXCLUDED.recorded_at > driver_positions.recorded_at
RETURNING driver_id;

-- name: ListShipmentRoute :many
-- A truck carries several shipments at once and its pings are attributed to
-- only one of them, so a shipment's route is the driver's track over the time
-- the shipment was on board, plus anything explicitly tagged to it.
-- The newest max_points positions, oldest first, so a long trip still ends
-- where the truck is now. None is from before the shipment was booked or
-- on board (not_before), which spares looking in every day's partition.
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

-- name: GetLatestDriverLocations :many
-- The fleet map: where each active driver was last seen, within a week.
SELECT p.driver_id,
       u.full_name AS driver_name,
       u.phone AS driver_phone,
       ST_Y(p.coordinates)::float8 AS latitude,
       ST_X(p.coordinates)::float8 AS longitude,
       p.speed_kph, p.battery_level, p.recorded_at,
       sm.last_sync_at, sm.tracking_paused,
       COALESCE(sm.power_saving, false)::bool AS power_saving
FROM driver_positions p
JOIN users u ON u.id = p.driver_id
LEFT JOIN sync_metadata sm ON sm.driver_id = p.driver_id
WHERE p.tenant_id = $1
  AND u.is_active
  AND p.recorded_at > NOW() - INTERVAL '7 days'
ORDER BY p.driver_id;

-- name: GetLatestDriverLocation :one
SELECT latitude, longitude, accuracy_meters, speed_kph, battery_level, recorded_at, synced_at
FROM tracking_events
WHERE tenant_id = $1 AND driver_id = $2
ORDER BY recorded_at DESC
LIMIT 1;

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

-- name: MaintainTrackingPartitions :one
-- tenant: none, tracking partitions are shared by every company.
-- Makes the partitions of the days ahead, and those of recent days whose
-- positions wait in the default partition. Returns how many it made.
SELECT tracking_events_maintain(sqlc.arg(days_ahead)::int, make_interval(days => sqlc.arg(keep_days)::int))::int AS made;

-- name: DropOldTrackingPartitions :one
-- tenant: none, tracking partitions are shared by every company.
-- Retention: drops each day's partition that ends before the cut-off, and
-- deletes older rows from the default partition. Returns how many days.
SELECT tracking_events_drop_partitions(sqlc.arg(before)::timestamptz)::int AS dropped;
