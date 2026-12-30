-- The drivers' profile: the fleet module's columns of users (vehicle_id,
-- licence_expires_on and the app settings). The rest of users is the
-- identity module's, and ListDrivers and ListPapersDue read it on purpose:
-- the two share the row.

-- name: ListDrivers :many
-- The drivers page, and the choice of one for a load: each driver with what
-- they carry, whether they are on duty, and where and when their phone was
-- last heard from, read from shipments', driversync's and tracking's tables,
-- since the page is of the fleet.
SELECT u.id, u.full_name, u.phone, u.is_active, u.language, u.licence_expires_on,
       u.vehicle_id, v.plate_number AS vehicle_plate,
       -- What the app last said of the phone. A driver who never signed in has
       -- no such row, hence the COALESCEs.
       sm.last_sync_at, sm.battery_level, sm.storage_used_kb,
       COALESCE(sm.tracking_paused, false)::bool AS location_off,
       COALESCE(sm.power_saving, false)::bool AS power_saving,
       COALESCE(sm.pending_sync_count, 0)::int AS waiting,
       COALESCE(sm.clock_offset_seconds, 0)::int AS clock_off_seconds,
       -- On duty (FR-031): carrying a load that has left, or with the app
       -- open and sharing location in the last half hour.
       COALESCE(u.is_active AND (
           EXISTS (SELECT 1 FROM shipments s
                   WHERE s.driver_id = u.id AND s.tenant_id = u.tenant_id
                     AND s.status IN ('in_transit', 'delayed', 'arrived', 'issue'))
           OR (COALESCE(sm.last_sync_at > NOW() - INTERVAL '30 minutes', false) AND NOT COALESCE(sm.tracking_paused, false))
       ), false)::bool AS on_duty,
       (SELECT COUNT(*) FROM shipments s
        WHERE s.driver_id = u.id AND s.tenant_id = u.tenant_id
          AND s.status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue'))::bigint AS loads,
       -- The load they carry now: one on the road before one waiting. Without
       -- one, the ID of nothing (uuid.Nil).
       COALESCE(cur.id, '00000000-0000-0000-0000-000000000000')::uuid AS load_id,
       COALESCE(cur.tracking_number, '')::text AS load_tracking,
       COALESCE(cur.status, '')::text AS load_status,
       COALESCE(ST_Y(dp.coordinates), 0)::float8 AS position_lat,
       COALESCE(ST_X(dp.coordinates), 0)::float8 AS position_lng,
       dp.recorded_at AS position_at
FROM users u
LEFT JOIN vehicles v ON v.id = u.vehicle_id AND v.tenant_id = u.tenant_id
LEFT JOIN sync_metadata sm ON sm.driver_id = u.id
LEFT JOIN driver_positions dp ON dp.driver_id = u.id AND dp.tenant_id = u.tenant_id
LEFT JOIN LATERAL (
    SELECT s.id, s.tracking_number, s.status FROM shipments s
    WHERE s.driver_id = u.id AND s.tenant_id = u.tenant_id
      AND s.status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue')
    ORDER BY s.status = 'assigned', s.updated_at DESC
    LIMIT 1
) cur ON true
WHERE u.tenant_id = sqlc.arg(tenant_id)
  AND u.role = 'driver'
  AND (NOT sqlc.arg(active_only)::bool OR u.is_active)
  AND (sqlc.narg(driver_id)::uuid IS NULL OR u.id = sqlc.narg(driver_id)::uuid)
  AND (sqlc.narg(search)::text IS NULL
       OR u.full_name ILIKE '%' || sqlc.narg(search)::text || '%'
       OR u.phone ILIKE '%' || sqlc.narg(search)::text || '%')
ORDER BY u.is_active DESC, u.full_name, u.id;

-- name: ListDriverNames :many
-- Those who have left too, in the order of ListDrivers.
SELECT id, full_name, is_active FROM users
WHERE tenant_id = sqlc.arg(tenant_id) AND role = 'driver'
ORDER BY is_active DESC, full_name, id;

-- name: SetDriverProfile :exec
-- A driver's usual vehicle, and the last day their licence holds; null is none.
UPDATE users
SET vehicle_id = sqlc.narg(vehicle_id), licence_expires_on = sqlc.narg(licence_expires_on)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND role = 'driver';

-- name: ClearVehicleFromDrivers :exec
UPDATE users SET vehicle_id = NULL WHERE vehicle_id = $1 AND tenant_id = $2;

-- name: SetDriverAppSettings :exec
-- The driver app's settings, chosen on the phone (FR-026 AC-026.6). The
-- phone sends only those the driver changed; the rest stay as they are.
UPDATE users
SET language = COALESCE(sqlc.narg(language)::text, language),
    app_battery_saver = COALESCE(sqlc.narg(battery_saver)::boolean, app_battery_saver),
    app_vibrate = COALESCE(sqlc.narg(vibrate)::boolean, app_vibrate)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND role = 'driver';

-- name: HoldDriver :one
-- A driver to give a load to. Holds their row until the transaction ends, so
-- that loads given to the driver are counted one transaction at a time. NO KEY
-- UPDATE: it waits for another assignment, not for rows that refer to the
-- driver.
SELECT id, full_name, is_active, licence_expires_on, vehicle_id FROM users
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND role = 'driver'
FOR NO KEY UPDATE;

-- name: ListPapersDue :many
-- The papers check: every active driver's licence and every vehicle's
-- insurance and inspection that runs out on or before a day, across
-- companies. The alert's episode names the date, so each is raised once.
SELECT 'licence'::text AS kind, u.tenant_id, u.id AS subject_id, u.full_name AS name, u.licence_expires_on AS due_on
FROM users u
WHERE u.role = 'driver' AND u.is_active AND u.anonymised_at IS NULL
  AND u.licence_expires_on <= sqlc.arg(until)::date
UNION ALL
SELECT 'insurance', v.tenant_id, v.id, v.plate_number, v.insurance_expires_on
FROM vehicles v
WHERE v.is_active AND v.insurance_expires_on <= sqlc.arg(until)::date
UNION ALL
SELECT 'inspection', v.tenant_id, v.id, v.plate_number, v.inspection_due_on
FROM vehicles v
WHERE v.is_active AND v.inspection_due_on <= sqlc.arg(until)::date;
