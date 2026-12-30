-- Money for invoices, and tries at paying them.

-- name: CreatePayment :one
INSERT INTO payments (
    tenant_id, invoice_id, provider, reference, provider_ref, payer_phone, amount_santim,
    status, raw, note, recorded_by, completed_at
) VALUES (
    sqlc.arg(tenant_id), sqlc.arg(invoice_id), sqlc.arg(provider), sqlc.arg(reference),
    sqlc.narg(provider_ref), sqlc.narg(payer_phone), sqlc.arg(amount_santim), sqlc.arg(status),
    sqlc.narg(raw), sqlc.narg(note), sqlc.narg(recorded_by), sqlc.narg(completed_at)
) RETURNING *;

-- name: SetProviderRef :exec
-- tenant: none, a payment the caller has already found, by its ID.
UPDATE payments SET provider_ref = $2 WHERE id = $1;

-- name: HoldPaymentByReference :one
-- tenant: none, a payment found by its reference, unique across companies; the payment carries its company.
-- A provider's report carries only our reference, which is random.
SELECT * FROM payments WHERE reference = $1 FOR UPDATE;

-- name: GetPayment :one
SELECT sqlc.embed(p), i.number AS invoice_number
FROM payments p JOIN invoices i ON i.id = p.invoice_id
WHERE p.id = $1 AND p.tenant_id = $2;

-- name: ListPaymentsByInvoice :many
SELECT * FROM payments WHERE invoice_id = $1 AND tenant_id = $2 ORDER BY created_at DESC, id;

-- name: GetPaymentByReference :one
-- tenant: none, the page that plays a provider's checkout, where the reference is the secret.
SELECT sqlc.embed(p), i.number AS invoice_number, COALESCE(t.name, i.customer_name)::text AS company
FROM payments p
JOIN invoices i ON i.id = p.invoice_id
LEFT JOIN tenants t ON t.id = p.tenant_id
WHERE p.reference = $1;

-- name: FinishPayment :exec
-- tenant: none, a payment the caller has already found, by its ID.
UPDATE payments
SET status = sqlc.arg(status),
    provider_ref = COALESCE(sqlc.narg(provider_ref), provider_ref),
    raw = COALESCE(sqlc.narg(raw), raw),
    note = COALESCE(sqlc.narg(note), note),
    completed_at = NOW()
WHERE id = sqlc.arg(id);

-- name: FlagRefundDue :exec
-- tenant: none, a payment the caller has already found, by its ID.
UPDATE payments SET refund_due = true, note = $2 WHERE id = $1;

-- name: ClaimPaymentCheck :one
-- tenant: none, a payment the caller has already found, by its ID.
-- Notes that the provider is being asked how a payment ended, unless it was asked since
-- checked_before. No row means that another is asking, or did a moment ago.
UPDATE payments SET checked_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND status IN ('pending', 'expired')
  AND (checked_at IS NULL OR checked_at < sqlc.arg(checked_before))
RETURNING provider, reference;
