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

-- name: ListCompanies :many
-- tenant: none, every company for the operator's pages, or one when id is given.
-- With how much each does and the oldest invoice that it owes. A time there is none of is
-- Go's zero time.
SELECT sqlc.embed(t),
       (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id AND u.role = 'driver' AND u.is_active)::bigint AS drivers,
       (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id AND u.role <> 'driver' AND u.is_active)::bigint AS staff,
       (SELECT COUNT(*) FROM shipments s
        WHERE s.tenant_id = t.id AND s.created_at > NOW() - INTERVAL '30 days')::bigint AS booked,
       COALESCE((SELECT MAX(s.created_at) FROM shipments s WHERE s.tenant_id = t.id), '0001-01-01 00:00:00+00')::timestamptz AS last_booked,
       COALESCE((SELECT MIN(i.due_at) FROM invoices i
        WHERE i.tenant_id = t.id AND i.status = 'open' AND i.kind IN ('renewal', 'usage')), '0001-01-01 00:00:00+00')::timestamptz AS debt_due_at,
       COALESCE((SELECT i.number FROM invoices i
        WHERE i.tenant_id = t.id AND i.status = 'open' AND i.kind IN ('renewal', 'usage')
        ORDER BY i.due_at LIMIT 1), '')::text AS debt_number
FROM tenants t
WHERE (sqlc.narg(id)::uuid IS NULL OR t.id = sqlc.narg(id))
ORDER BY t.created_at DESC, t.id;
