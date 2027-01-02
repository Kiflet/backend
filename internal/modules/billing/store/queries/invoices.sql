-- What companies are asked to pay. An invoice keeps the company as it was when it was
-- issued, and outlives it.

-- name: NextInvoiceNumber :one
-- tenant: none, invoice numbers are the platform's, one sequence for every company.
-- Moves the year's counter within the caller's transaction, so that numbers have no gaps.
INSERT INTO invoice_counters (year, last) VALUES ($1, 1)
ON CONFLICT (year) DO UPDATE SET last = invoice_counters.last + 1
RETURNING last;

-- name: CreateInvoice :one
INSERT INTO invoices (
    tenant_id, number, kind, plan, billing_cycle, period_start, period_end,
    lines, usage, subtotal_santim, vat_santim, total_santim, issued_at, due_at,
    customer_name, customer_tin, customer_city, created_by
) VALUES (
    sqlc.arg(tenant_id), sqlc.arg(number), sqlc.arg(kind), sqlc.arg(plan), sqlc.arg(billing_cycle),
    sqlc.narg(period_start), sqlc.narg(period_end),
    sqlc.arg(lines), sqlc.narg(usage), sqlc.arg(subtotal_santim), sqlc.arg(vat_santim), sqlc.arg(total_santim),
    sqlc.arg(issued_at), sqlc.arg(due_at),
    sqlc.arg(customer_name), sqlc.narg(customer_tin), sqlc.narg(customer_city), sqlc.narg(created_by)
) RETURNING *;

-- name: GetInvoice :one
SELECT * FROM invoices WHERE id = $1 AND tenant_id = $2;

-- name: HoldInvoice :one
SELECT * FROM invoices WHERE id = $1 AND tenant_id = $2 FOR UPDATE;

-- name: GetInvoiceByNumber :one
-- tenant: none, a provider quotes the invoice by its number, which is unique across companies; the invoice carries its company.
SELECT * FROM invoices WHERE number = $1;

-- name: HoldInvoiceByNumber :one
-- tenant: none, a provider quotes the invoice by its number, which is unique across companies; the invoice carries its company.
SELECT * FROM invoices WHERE number = $1 FOR UPDATE;

-- name: ListInvoices :many
SELECT * FROM invoices WHERE tenant_id = $1 ORDER BY issued_at DESC, number DESC LIMIT $2;

-- name: GetOldestDebt :one
-- The oldest unpaid renewal or usage invoice, which read-only mode hangs on.
SELECT number, due_at FROM invoices
WHERE tenant_id = $1 AND status = 'open' AND kind IN ('renewal', 'usage')
ORDER BY due_at LIMIT 1;

-- name: GetOpenRenewal :one
-- The renewal that waits to be paid, if any. There is at most one.
SELECT * FROM invoices
WHERE tenant_id = $1 AND status = 'open' AND kind = 'renewal'
ORDER BY issued_at DESC LIMIT 1;

-- name: GetOpenPlanInvoice :one
-- The choice of plan that waits to be paid, if any. There is at most one.
SELECT * FROM invoices
WHERE tenant_id = $1 AND status = 'open' AND kind IN ('subscription', 'upgrade')
ORDER BY issued_at DESC LIMIT 1;

-- name: VoidOpenPlanInvoices :exec
UPDATE invoices SET status = 'void', voided_at = NOW()
WHERE tenant_id = $1 AND status = 'open' AND kind IN ('subscription', 'upgrade');

-- name: VoidInvoice :execrows
UPDATE invoices SET status = 'void', voided_at = NOW()
WHERE id = $1 AND tenant_id = $2 AND status = 'open';

-- name: MarkInvoicePaid :exec
-- A plan's period runs from when it is paid for, so a subscription invoice gets its dates
-- then, and a renewal paid after read-only mode began has them moved.
UPDATE invoices
SET status = 'paid', paid_at = sqlc.arg(paid_at),
    period_start = COALESCE(sqlc.narg(period_start), period_start),
    period_end = COALESCE(sqlc.narg(period_end), period_end)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: VoidOpenInvoices :many
-- Invoices outlive a deleted company; those still open are cancelled.
UPDATE invoices SET status = 'void', voided_at = NOW()
WHERE tenant_id = $1 AND status = 'open'
RETURNING number;
