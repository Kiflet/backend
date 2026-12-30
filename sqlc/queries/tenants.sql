-- Every company with activity figures from other modules' tables (users,
-- shipments, invoices), for the platform's companies page: a read model,
-- which moves to reports with that module. The tenants table itself is the
-- tenancy module's (internal/modules/tenancy).

-- name: GetTenant :one
-- tenant: none, the company itself, by its ID; the caller holds it from the principal or the payment.
-- A company with what it pays for, for the code that isn't in modules yet; the
-- rest asks the tenancy module.
SELECT * FROM tenants WHERE id = $1;

-- name: ListTenantsWithStats :many
-- One company when id is given. A time there is none of is Go's zero time.
SELECT t.*,
       (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id AND u.role = 'driver' AND u.is_active)::bigint AS drivers,
       (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id AND u.role <> 'driver' AND u.is_active)::bigint AS staff,
       (SELECT COUNT(*) FROM shipments s WHERE s.tenant_id = t.id AND s.created_at > NOW() - INTERVAL '30 days')::bigint AS shipments_30d,
       COALESCE((SELECT MAX(s.created_at) FROM shipments s WHERE s.tenant_id = t.id), '0001-01-01 00:00:00+00')::timestamptz AS last_shipment_at,
       COALESCE((SELECT MIN(i.due_at) FROM invoices i
        WHERE i.tenant_id = t.id AND i.status = 'open' AND i.kind IN ('renewal', 'usage')), '0001-01-01 00:00:00+00')::timestamptz AS debt_due_at,
       COALESCE((SELECT i.number FROM invoices i
        WHERE i.tenant_id = t.id AND i.status = 'open' AND i.kind IN ('renewal', 'usage')
        ORDER BY i.due_at LIMIT 1), '')::text AS debt_number
FROM tenants t
WHERE (sqlc.narg(id)::uuid IS NULL OR t.id = sqlc.narg(id))
ORDER BY t.created_at DESC, t.id;
