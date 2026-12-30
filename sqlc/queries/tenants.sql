-- name: GetTenant :one
-- tenant: none, the company itself, by its ID; the caller holds it from the principal or the payment.
-- A company with what it pays for, for the code that isn't in modules yet; the
-- rest asks the tenancy module.
SELECT * FROM tenants WHERE id = $1;
