-- +goose Up
-- When a row was made and last changed is never missing: these columns have
-- had a default from the start and nothing writes NULL to them. With it said
-- here, the code takes them as times, not as times that may be missing
-- (docs/rewrite.md, section 5). A release before this one works as it did.
ALTER TABLE users ALTER COLUMN created_at SET NOT NULL, ALTER COLUMN updated_at SET NOT NULL;
ALTER TABLE vehicles ALTER COLUMN created_at SET NOT NULL, ALTER COLUMN updated_at SET NOT NULL;
ALTER TABLE tenants ALTER COLUMN created_at SET NOT NULL, ALTER COLUMN updated_at SET NOT NULL;
ALTER TABLE sessions ALTER COLUMN created_at SET NOT NULL;
ALTER TABLE sync_metadata ALTER COLUMN updated_at SET NOT NULL;
ALTER TABLE audit_logs ALTER COLUMN created_at SET NOT NULL;

-- +goose Down
ALTER TABLE users ALTER COLUMN created_at DROP NOT NULL, ALTER COLUMN updated_at DROP NOT NULL;
ALTER TABLE vehicles ALTER COLUMN created_at DROP NOT NULL, ALTER COLUMN updated_at DROP NOT NULL;
ALTER TABLE tenants ALTER COLUMN created_at DROP NOT NULL, ALTER COLUMN updated_at DROP NOT NULL;
ALTER TABLE sessions ALTER COLUMN created_at DROP NOT NULL;
ALTER TABLE sync_metadata ALTER COLUMN updated_at DROP NOT NULL;
ALTER TABLE audit_logs ALTER COLUMN created_at DROP NOT NULL;
