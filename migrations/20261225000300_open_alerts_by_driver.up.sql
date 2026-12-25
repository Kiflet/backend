-- +goose Up
-- Every sync resolves the driver's "offline" alert, if one is open. Without
-- this it read the open alerts of every company to find none.
CREATE INDEX IF NOT EXISTS idx_alerts_open_driver ON alerts (driver_id, alert_type) WHERE (acknowledged_at IS NULL AND driver_id IS NOT NULL);

-- +goose Down
DROP INDEX IF EXISTS idx_alerts_open_driver;
