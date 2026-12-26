-- +goose Up
-- Where each truck has been standing, and since when: the first of its
-- positions in a row within 300 m of each other. The tracking worker keeps
-- it as it stores positions, so the check for long stops reads a row a
-- truck instead of a day of its positions.

ALTER TABLE driver_positions ADD COLUMN IF NOT EXISTS standing_at geometry(Point,4326);
ALTER TABLE driver_positions ADD COLUMN IF NOT EXISTS standing_since timestamptz;

-- A stop under way is counted from the truck's newest position.
UPDATE driver_positions SET standing_at = coordinates, standing_since = recorded_at WHERE standing_since IS NULL;

-- +goose Down
ALTER TABLE driver_positions DROP COLUMN IF EXISTS standing_since;
ALTER TABLE driver_positions DROP COLUMN IF EXISTS standing_at;
