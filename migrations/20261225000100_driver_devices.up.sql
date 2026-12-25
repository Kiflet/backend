-- +goose Up
-- Each phone's health (docs/migration.md, phase 3, M6), as its app last
-- reported it with a sync: which app and version, the battery, what is
-- waiting, what the app may do, and whether it is recording the trip. The
-- driversync module owns it. sync_metadata stays, one row a driver, for
-- the pages that read it.
CREATE TABLE IF NOT EXISTS driver_devices (
    tenant_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    device_id text NOT NULL,
    platform text NOT NULL,
    app_version text,
    app_build text,
    model text,
    os_version text,
    battery_level integer,
    power_saving boolean DEFAULT false NOT NULL,
    tracking_paused boolean DEFAULT false NOT NULL,
    pending integer,
    oldest_pending_at timestamptz,
    positions_waiting integer,
    storage_kb integer,
    data_today_kb integer,
    clock_offset_seconds integer,
    -- always, while_using or denied; precise is false for "approximate".
    location_permission text,
    location_precise boolean,
    notifications boolean,
    battery_exempt boolean,
    -- Whether the recording service is running, since when it isn't, and
    -- the last fix it took.
    recording boolean,
    recording_stopped_at timestamptz,
    last_fix_at timestamptz,
    first_sync_at timestamptz DEFAULT now() NOT NULL,
    last_sync_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT driver_devices_pkey PRIMARY KEY (driver_id, device_id),
    CONSTRAINT driver_devices_driver_id_fkey FOREIGN KEY (tenant_id, driver_id) REFERENCES users (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT driver_devices_platform_check CHECK (platform IN ('pwa', 'android', 'ios'))
);

-- What a driver sent from Help, "Send a report": the app's own log, with no
-- customer data, for support to read. Kept 30 days.
CREATE TABLE IF NOT EXISTS driver_diagnostics (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    tenant_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    device_id text NOT NULL,
    platform text NOT NULL,
    app_version text,
    app_build text,
    report jsonb NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT driver_diagnostics_pkey PRIMARY KEY (id),
    CONSTRAINT driver_diagnostics_driver_id_fkey FOREIGN KEY (tenant_id, driver_id) REFERENCES users (tenant_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_driver_diagnostics_driver ON driver_diagnostics (driver_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS driver_diagnostics;
DROP TABLE IF EXISTS driver_devices;
