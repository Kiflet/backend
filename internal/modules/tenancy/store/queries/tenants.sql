-- The tenancy module's own table, tenants: the companies. What a company
-- pays for, in the same table, is changed by the billing module only.

-- name: GetTenantByID :one
-- tenant: none, the company itself, by its ID; the caller holds it from the principal or the payment.
SELECT * FROM tenants WHERE id = $1;

-- name: GetTenantForUpdate :one
-- tenant: none, the company itself, by its ID; the caller holds it from the principal or the payment.
SELECT * FROM tenants WHERE id = $1 FOR UPDATE;

-- name: CreateTenant :one
-- tenant: none, a new company, which has no ID before this.
-- A slug already taken returns no row, so the caller can try another
-- without aborting its transaction.
INSERT INTO tenants (name, slug, plan, max_drivers, contact_phone, contact_email, region_city, trial_ends_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (slug) DO NOTHING
RETURNING *;

-- name: UpdateTenantSettings :one
-- tenant: none, the company itself, by its ID; the caller holds it from the principal or the payment.
UPDATE tenants
SET name = $2,
    contact_phone = $3,
    contact_email = $4,
    region_city = $5,
    max_active_per_driver = $6,
    sms_on_created = $7,
    sms_on_dispatched = $8,
    sms_on_arrived = $9,
    sms_on_delivered = $10,
    sms_on_cancelled = $11,
    sms_on_delayed = $12,
    sms_driver_on_assign = $13,
    tin = $14,
    alert_on_delivery = $15,
    customer_language = $16,
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: SetTenantActive :exec
-- tenant: none, the company itself, by its ID; the caller holds it from the principal or the payment.
UPDATE tenants SET is_active = $2 WHERE id = $1;

-- name: TenantNamesByIDs :many
-- tenant: none, the operator's view of every company's audit log (audit's Reader checks the role).
SELECT id, name FROM tenants WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: DeleteTenant :exec
-- tenant: none, deleting the company itself, by its ID, for the platform's operator.
DELETE FROM tenants WHERE id = $1;
