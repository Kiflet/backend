-- The money of every company, for the platform's operator.

-- name: FindInvoice :one
-- tenant: none, an operator's look at any company's invoice.
SELECT sqlc.embed(i), COALESCE(t.name, i.customer_name)::text AS company
FROM invoices i LEFT JOIN tenants t ON t.id = i.tenant_id
WHERE i.id = $1;

-- name: HoldPayment :one
-- tenant: none, an operator's action on any company's payment.
SELECT sqlc.embed(p), i.number AS invoice_number, i.total_santim AS invoice_total
FROM payments p JOIN invoices i ON i.id = p.invoice_id
WHERE p.id = $1
FOR UPDATE OF p;

-- name: MarkPaymentRefunded :exec
-- tenant: none, an operator's action on any company's payment.
UPDATE payments
SET status = 'refunded', refund_due = false, refunded_at = NOW(),
    refund_reference = sqlc.arg(refund_reference), note = sqlc.arg(note)
WHERE id = sqlc.arg(id);

-- name: ListOpenInvoices :many
-- tenant: none, the platform's unpaid invoices, for operators.
SELECT sqlc.embed(i), COALESCE(t.name, i.customer_name)::text AS company
FROM invoices i LEFT JOIN tenants t ON t.id = i.tenant_id
WHERE i.status = 'open'
ORDER BY i.issued_at DESC, i.id
LIMIT $1;

-- name: ListRecentPayments :many
-- tenant: none, the platform's payments, for operators.
SELECT sqlc.embed(p), i.number AS invoice_number, COALESCE(t.name, i.customer_name)::text AS company
FROM payments p
JOIN invoices i ON i.id = p.invoice_id
LEFT JOIN tenants t ON t.id = p.tenant_id
ORDER BY p.created_at DESC, p.id
LIMIT $1;

-- name: ListRefundsDue :many
-- tenant: none, the money that the platform has to send back, for operators.
SELECT sqlc.embed(p), i.number AS invoice_number, COALESCE(t.name, i.customer_name)::text AS company
FROM payments p
JOIN invoices i ON i.id = p.invoice_id
LEFT JOIN tenants t ON t.id = p.tenant_id
WHERE p.refund_due
ORDER BY p.created_at, p.id;

-- name: SumPaidSince :one
-- tenant: none, the platform's revenue, across every company, for operators.
SELECT COALESCE(SUM(amount_santim), 0)::bigint FROM payments WHERE status = 'paid' AND completed_at >= sqlc.arg(since);

-- name: ListPaying :many
-- tenant: none, the platform's revenue, across every company, for operators.
SELECT plan, billing_cycle, enterprise_price_santim FROM tenants
WHERE is_active AND plan <> 'trial' AND period_end IS NOT NULL;
