-- name: ReportDevice :exec
-- What a phone says of itself with a sync, in one round trip: its own row,
-- and the driver's in sync_metadata, which the pages still read. A phone
-- that doesn't name itself has no row of its own.
WITH device AS (
    INSERT INTO driver_devices (
        tenant_id, driver_id, device_id, platform, app_version, app_build, model, os_version,
        battery_level, power_saving, tracking_paused, pending, oldest_pending_at, positions_waiting,
        storage_kb, data_today_kb, clock_offset_seconds, location_permission, location_precise,
        notifications, battery_exempt, recording, recording_stopped_at, last_fix_at
    )
    SELECT sqlc.arg(tenant_id), sqlc.arg(driver_id), sqlc.arg(device_id)::text, sqlc.arg(platform),
           sqlc.narg(app_version), sqlc.narg(app_build), sqlc.narg(model), sqlc.narg(os_version),
           sqlc.narg(battery_level), sqlc.arg(power_saving), sqlc.arg(tracking_paused), sqlc.narg(pending),
           sqlc.narg(oldest_pending_at), sqlc.narg(positions_waiting), sqlc.narg(storage_kb), sqlc.narg(data_today_kb),
           sqlc.narg(clock_offset_seconds), sqlc.narg(location_permission), sqlc.narg(location_precise),
           sqlc.narg(notifications), sqlc.narg(battery_exempt), sqlc.narg(recording)::boolean,
           CASE WHEN NOT sqlc.narg(recording)::boolean THEN NOW() END, sqlc.narg(last_fix_at)
    WHERE sqlc.arg(device_id)::text <> ''
    ON CONFLICT (driver_id, device_id) DO UPDATE SET
        platform = EXCLUDED.platform, app_version = EXCLUDED.app_version, app_build = EXCLUDED.app_build,
        model = EXCLUDED.model, os_version = EXCLUDED.os_version, battery_level = EXCLUDED.battery_level,
        power_saving = EXCLUDED.power_saving, tracking_paused = EXCLUDED.tracking_paused, pending = EXCLUDED.pending,
        oldest_pending_at = EXCLUDED.oldest_pending_at, positions_waiting = EXCLUDED.positions_waiting,
        storage_kb = EXCLUDED.storage_kb, data_today_kb = EXCLUDED.data_today_kb,
        clock_offset_seconds = EXCLUDED.clock_offset_seconds, location_permission = EXCLUDED.location_permission,
        location_precise = EXCLUDED.location_precise, notifications = EXCLUDED.notifications,
        battery_exempt = EXCLUDED.battery_exempt, recording = EXCLUDED.recording,
        -- Since the first report that said so, until one that doesn't.
        recording_stopped_at = CASE WHEN EXCLUDED.recording_stopped_at IS NOT NULL
            THEN COALESCE(driver_devices.recording_stopped_at, EXCLUDED.recording_stopped_at) END,
        last_fix_at = EXCLUDED.last_fix_at, last_sync_at = NOW()
    WHERE driver_devices.tenant_id = EXCLUDED.tenant_id
)
INSERT INTO sync_metadata (
    driver_id, last_sync_at, device_id, app_version, battery_level,
    pending_sync_count, storage_used_kb, clock_offset_seconds, tracking_paused, power_saving
) VALUES (
    sqlc.arg(driver_id), NOW(), NULLIF(sqlc.arg(device_id)::text, ''), sqlc.narg(app_version), sqlc.narg(battery_level),
    sqlc.narg(pending), sqlc.narg(storage_kb), sqlc.narg(clock_offset_seconds), sqlc.arg(tracking_paused), sqlc.arg(power_saving)
)
ON CONFLICT (driver_id) DO UPDATE SET
    last_sync_at = NOW(),
    device_id = EXCLUDED.device_id,
    app_version = EXCLUDED.app_version,
    battery_level = EXCLUDED.battery_level,
    pending_sync_count = EXCLUDED.pending_sync_count,
    storage_used_kb = EXCLUDED.storage_used_kb,
    clock_offset_seconds = EXCLUDED.clock_offset_seconds,
    tracking_paused = EXCLUDED.tracking_paused,
    power_saving = EXCLUDED.power_saving;

-- name: ListDevices :many
-- The phones a driver has used, the latest first.
SELECT * FROM driver_devices
WHERE driver_id = sqlc.arg(driver_id) AND tenant_id = sqlc.arg(tenant_id)
ORDER BY last_sync_at DESC, device_id
LIMIT 10;

-- name: AddDiagnostics :one
-- A driver's report, of which the newest twenty are kept.
WITH old AS (
    DELETE FROM driver_diagnostics WHERE id IN (
        SELECT d.id FROM driver_diagnostics d
        WHERE d.driver_id = sqlc.arg(driver_id) AND d.tenant_id = sqlc.arg(tenant_id)
        ORDER BY d.created_at DESC OFFSET 19)
)
INSERT INTO driver_diagnostics (tenant_id, driver_id, device_id, platform, app_version, app_build, report)
VALUES (sqlc.arg(tenant_id), sqlc.arg(driver_id), sqlc.arg(device_id), sqlc.arg(platform),
        sqlc.narg(app_version), sqlc.narg(app_build), sqlc.arg(report))
RETURNING id;

-- name: ListDiagnostics :many
SELECT id, device_id, platform, app_version, app_build, created_at FROM driver_diagnostics
WHERE driver_id = sqlc.arg(driver_id) AND tenant_id = sqlc.arg(tenant_id)
ORDER BY created_at DESC, id;

-- name: GetDiagnostics :one
SELECT report FROM driver_diagnostics
WHERE id = sqlc.arg(id) AND driver_id = sqlc.arg(driver_id) AND tenant_id = sqlc.arg(tenant_id);

-- name: PruneDevices :exec
-- tenant: none, retention across every company: old reports, and phones not used for a long time.
WITH reports AS (
    DELETE FROM driver_diagnostics WHERE created_at < sqlc.arg(reports_before)
)
DELETE FROM driver_devices WHERE last_sync_at < sqlc.arg(devices_before);

-- name: ForgetDevices :exec
-- tenant: none for sync_metadata, which has no tenant_id: the caller found the driver in their company.
WITH devices AS (
    DELETE FROM driver_devices d WHERE d.driver_id = sqlc.arg(driver_id) AND d.tenant_id = sqlc.arg(tenant_id)
), reports AS (
    DELETE FROM driver_diagnostics r WHERE r.driver_id = sqlc.arg(driver_id) AND r.tenant_id = sqlc.arg(tenant_id)
)
DELETE FROM sync_metadata m WHERE m.driver_id = sqlc.arg(driver_id);

-- name: GetLastSync :one
-- tenant: none, sync_metadata has no tenant_id: the caller found the driver in their company.
SELECT last_sync_at FROM sync_metadata WHERE driver_id = sqlc.arg(driver_id);
