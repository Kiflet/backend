-- +goose Up
-- tracking_events at half its size. It is the one table that grows fast
-- (about six million rows a day at 12,000 trucks), and each row carried a
-- random ID nothing read, decimal numbers of any length, the phone's ID, and
-- six indexes, most of the row's bytes.
--
-- Now a position is its driver, its time and the ID the phone gave it, which
-- is the key: a driver's positions lie together in order of time, as they
-- are read, and one index more finds a shipment's. event_type, status and
-- note went too: only positions were ever written.
--
-- The rows are copied inside this migration, as when the table was
-- partitioned: before the first customer it is small.

-- Aside, since the new table's partitions take the old ones' names. An ID
-- that isn't a UUID, from before the app made them, is hashed into one.
-- Run again, on the new table, it keeps the rows as they are. (In a DO
-- block, which sqlc doesn't read: it knows no temporary tables.)
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'tracking_events'::regclass AND attname = 'coordinates' AND NOT attisdropped) THEN
        CREATE TEMPORARY TABLE tracking_events_kept ON COMMIT DROP AS SELECT * FROM tracking_events;
        RETURN;
    END IF;
    CREATE TEMPORARY TABLE tracking_events_kept ON COMMIT DROP AS
    SELECT DISTINCT ON (driver_id, recorded_at, client_id) *
    FROM (
        SELECT recorded_at, synced_at, ST_Y(coordinates)::float8 AS latitude, ST_X(coordinates)::float8 AS longitude,
               tenant_id, driver_id, shipment_id,
               CASE WHEN client_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN client_id::uuid
                    WHEN client_id <> '' THEN md5(client_id)::uuid
                    ELSE id END AS client_id,
               accuracy_meters::real, speed_kph::real, heading::real, battery_level::smallint
        FROM tracking_events
        WHERE driver_id IS NOT NULL AND event_type = 'gps_ping'
    ) p
    ORDER BY driver_id, recorded_at, client_id;
END;
$$;
-- +goose StatementEnd

DROP TABLE tracking_events;

-- Widest first, so that no byte is padding.
CREATE TABLE tracking_events (
    recorded_at timestamptz NOT NULL,
    synced_at timestamptz,
    latitude float8 NOT NULL,
    longitude float8 NOT NULL,
    tenant_id uuid NOT NULL,
    driver_id uuid NOT NULL,
    shipment_id uuid NOT NULL,
    client_id uuid NOT NULL,
    accuracy_meters real,
    speed_kph real,
    heading real,
    battery_level smallint,
    CONSTRAINT tracking_events_pkey PRIMARY KEY (driver_id, recorded_at, client_id),
    -- The company is checked through both.
    CONSTRAINT tracking_events_driver_id_fkey FOREIGN KEY (tenant_id, driver_id) REFERENCES users (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT tracking_events_shipment_id_fkey FOREIGN KEY (tenant_id, shipment_id) REFERENCES shipments (tenant_id, id) ON DELETE CASCADE
) PARTITION BY RANGE (recorded_at);
CREATE INDEX idx_tracking_shipment_recorded ON tracking_events (shipment_id, recorded_at);

-- +goose StatementBegin
DO $$
BEGIN
    CREATE TABLE tracking_events_default PARTITION OF tracking_events DEFAULT;
    INSERT INTO tracking_events (recorded_at, synced_at, latitude, longitude, tenant_id, driver_id, shipment_id, client_id,
                                 accuracy_meters, speed_kph, heading, battery_level)
    SELECT recorded_at, synced_at, latitude, longitude, tenant_id, driver_id, shipment_id, client_id,
           accuracy_meters, speed_kph, heading, battery_level
    FROM tracking_events_kept;
END;
$$;
-- +goose StatementEnd

SELECT tracking_events_maintain(7, interval '90 days');

-- +goose Down
CREATE TEMPORARY TABLE tracking_events_kept ON COMMIT DROP AS SELECT * FROM tracking_events;
DROP TABLE tracking_events;
CREATE TABLE tracking_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    tenant_id uuid NOT NULL,
    shipment_id uuid NOT NULL,
    driver_id uuid,
    coordinates geometry(Point,4326) NOT NULL,
    accuracy_meters numeric(10,2),
    speed_kph numeric(10,2),
    heading numeric(5,2),
    event_type text NOT NULL,
    status text,
    note text,
    recorded_at timestamptz NOT NULL,
    synced_at timestamptz,
    device_id text,
    battery_level integer,
    client_id text,
    CONSTRAINT tracking_events_pkey PRIMARY KEY (id, recorded_at),
    CONSTRAINT tracking_events_driver_id_fkey FOREIGN KEY (tenant_id, driver_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (driver_id),
    CONSTRAINT tracking_events_shipment_id_fkey FOREIGN KEY (tenant_id, shipment_id) REFERENCES shipments (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT tracking_events_tenant_id_fkey FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE,
    CONSTRAINT tracking_events_event_type_check CHECK (event_type IN ('gps_ping', 'checkpoint', 'status_change'))
) PARTITION BY RANGE (recorded_at);
CREATE TABLE tracking_events_default PARTITION OF tracking_events DEFAULT;
CREATE INDEX idx_tracking_driver ON tracking_events (driver_id);
CREATE INDEX idx_tracking_driver_recorded ON tracking_events (tenant_id, driver_id, recorded_at DESC);
CREATE INDEX idx_tracking_shipment_recorded ON tracking_events (shipment_id, recorded_at);
CREATE INDEX idx_tracking_recorded ON tracking_events USING brin (recorded_at);
CREATE UNIQUE INDEX idx_tracking_events_device_client ON tracking_events (device_id, client_id, recorded_at)
    WHERE client_id IS NOT NULL AND device_id IS NOT NULL;
INSERT INTO tracking_events (tenant_id, shipment_id, driver_id, coordinates, accuracy_meters, speed_kph, heading,
                             event_type, recorded_at, synced_at, battery_level, client_id)
SELECT tenant_id, shipment_id, driver_id, ST_SetSRID(ST_MakePoint(longitude, latitude), 4326), accuracy_meters, speed_kph, heading,
       'gps_ping', recorded_at, synced_at, battery_level, client_id::text
FROM tracking_events_kept;
SELECT tracking_events_maintain(7, interval '90 days');
