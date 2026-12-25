-- +goose Up
-- A company's audit log is read newest first, from a place in it. The
-- index on tenant_id alone read and sorted the whole log for each page.
CREATE INDEX IF NOT EXISTS idx_audit_feed ON audit_logs (tenant_id, created_at DESC, id DESC);
DROP INDEX IF EXISTS idx_audit_tenant;

-- +goose Down
CREATE INDEX IF NOT EXISTS idx_audit_tenant ON audit_logs (tenant_id);
DROP INDEX IF EXISTS idx_audit_feed;
