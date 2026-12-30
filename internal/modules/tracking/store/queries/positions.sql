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
