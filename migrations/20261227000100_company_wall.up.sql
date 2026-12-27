-- +goose NO TRANSACTION

-- +goose Up
-- A second wall between companies, behind the tenant_id in every query
-- (docs/architecture.md, section 12). A company's work runs as the role
-- kiflet_company with kiflet.company naming the company, and sees and writes
-- that company's rows only (internal/platform/database/company.go). The role
-- the app signs in as owns the tables, so the policies don't hold it back:
-- it is the one that signs people in, sends every company's texts and shows
-- the platform's pages.
--
-- A new table with a tenant_id needs what wall_off does here, and one
-- without a grant to kiflet_company if a company's work uses it: a test
-- checks the first, and Postgres refuses the second.

-- +goose StatementBegin
DO $$
BEGIN
    CREATE ROLE kiflet_company NOLOGIN;
EXCEPTION
    -- Roles are the server's, not the database's. Two databases may be made
    -- at once, as by the tests.
    WHEN duplicate_object OR unique_violation THEN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    -- A superuser may become any role; another owner is let in.
    IF NOT pg_has_role(current_user, 'kiflet_company', 'SET') THEN
        EXECUTE format('GRANT kiflet_company TO %I', current_user);
    END IF;
END
$$;
-- +goose StatementEnd

GRANT USAGE ON SCHEMA public TO kiflet_company;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO kiflet_company;

-- wall_off gives a company its own rows of a table, found by a column that
-- holds the company's ID. It waits a few seconds at most for the table: behind
-- a backup being taken it would wait for minutes, and every query on the
-- table behind it. The migration can be run again once the backup is done.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION wall_off(tab regclass, col name DEFAULT 'tenant_id') RETURNS void
LANGUAGE plpgsql SET lock_timeout = '5s' AS $$
BEGIN
    EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', tab);
    EXECUTE format('DROP POLICY IF EXISTS company ON %s', tab);
    -- In a subquery, so it is worked out once a query and not once a row.
    -- Without kiflet.company it is an error, not an empty answer.
    EXECUTE format('CREATE POLICY company ON %s USING (%I = (SELECT current_setting(''kiflet.company'')::uuid))', tab, col);
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %s TO kiflet_company', tab);
END
$$;
-- +goose StatementEnd
REVOKE EXECUTE ON FUNCTION wall_off(regclass, name) FROM PUBLIC;

-- A statement each, and so a transaction each: the lock a table needs waits
-- for the queries running on it, and must not hold up the other tables
-- meanwhile.
SELECT wall_off('alert_rules');
SELECT wall_off('alerts');
SELECT wall_off('api_keys');
SELECT wall_off('audit_logs');
SELECT wall_off('billing_notices');
SELECT wall_off('broadcast_recipients');
SELECT wall_off('broadcasts');
SELECT wall_off('driver_devices');
SELECT wall_off('driver_diagnostics');
SELECT wall_off('driver_feed');
SELECT wall_off('driver_feed_heads');
SELECT wall_off('driver_positions');
SELECT wall_off('email_tokens');
SELECT wall_off('emails');
SELECT wall_off('event_outbox');
SELECT wall_off('idempotency_keys');
SELECT wall_off('invoices');
SELECT wall_off('payments');
SELECT wall_off('pod_media');
SELECT wall_off('proof_of_deliveries');
SELECT wall_off('push_tokens');
SELECT wall_off('saved_filters');
SELECT wall_off('sessions');
SELECT wall_off('shipment_charges');
SELECT wall_off('shipment_documents');
SELECT wall_off('shipment_events');
SELECT wall_off('shipments');
SELECT wall_off('sms_messages');
SELECT wall_off('support_messages');
SELECT wall_off('support_tickets');
SELECT wall_off('tracking_events');
SELECT wall_off('uploads');
SELECT wall_off('users');
SELECT wall_off('vehicles');
SELECT wall_off('webhook_deliveries');
SELECT wall_off('webhook_endpoints');
SELECT wall_off('tenants', 'id');

-- A row a driver, without the company: the driver's own wall decides.
ALTER TABLE sync_metadata ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS company ON sync_metadata;
CREATE POLICY company ON sync_metadata USING (EXISTS (SELECT 1 FROM users u WHERE u.id = sync_metadata.driver_id));
GRANT SELECT, INSERT, UPDATE, DELETE ON sync_metadata TO kiflet_company;

-- The next invoice number of a year, for a company that chooses a plan.
GRANT SELECT, INSERT, UPDATE ON invoice_counters TO kiflet_company;

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    tab regclass;
BEGIN
    FOR tab IN SELECT polrelid::regclass FROM pg_policy WHERE polname = 'company' ORDER BY 1
    LOOP
        EXECUTE format('DROP POLICY company ON %s', tab);
        EXECUTE format('ALTER TABLE %s DISABLE ROW LEVEL SECURITY', tab);
    END LOOP;
END
$$;
-- +goose StatementEnd
DROP FUNCTION IF EXISTS wall_off(regclass, name);
-- The role stays: it is the server's, and another database may use it.
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM kiflet_company;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM kiflet_company;
REVOKE USAGE ON SCHEMA public FROM kiflet_company;
