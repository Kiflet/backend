-- What the billing job looks for, across companies.

-- name: ListPaymentsToCheck :many
-- tenant: none, the billing job, across every company.
-- Payments that a provider may have finished without its report reaching us.
SELECT id, reference FROM payments
WHERE status IN ('pending', 'expired') AND provider = ANY(sqlc.arg(providers)::text[])
  AND created_at < sqlc.arg(started_before) AND created_at > sqlc.arg(started_after)
  AND (checked_at IS NULL OR checked_at < sqlc.arg(checked_before))
ORDER BY created_at, id
LIMIT 50;

-- name: ExpirePayments :exec
-- tenant: none, the billing job, across every company.
-- Checkouts that nobody finished. One approved late still counts.
UPDATE payments SET status = 'expired', completed_at = NOW()
WHERE status = 'pending' AND created_at < sqlc.arg(started_before);

-- name: VoidLapsedPlanInvoices :exec
-- tenant: none, the billing job, across every company.
-- An offer left unpaid past its due date lapses: its price was worked out for that moment.
UPDATE invoices SET status = 'void', voided_at = NOW()
WHERE status = 'open' AND kind IN ('subscription', 'upgrade') AND due_at < sqlc.arg(now);

-- name: ListAccountsToRenew :many
-- Paid periods that have ended, unless the last renewal is still unpaid or the company
-- turned renewal off.
SELECT t.id FROM tenants t
WHERE t.is_active AND t.plan <> 'trial' AND t.period_end IS NOT NULL AND t.period_end <= sqlc.arg(now)
  AND t.renewal_cancelled_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM invoices i WHERE i.tenant_id = t.id AND i.status = 'open' AND i.kind = 'renewal');

-- name: ListAccountsWithUnsettledTexts :many
-- tenant: none, the billing job, across every company.
SELECT id FROM tenants WHERE sms_billed_month IS NULL OR sms_billed_month < sqlc.arg(month);

-- name: ListTrialsEnding :many
-- Trials that end before a time and whose end hasn't been told of. The episode is when it
-- ends, so that an extended trial is told of again.
SELECT t.* FROM tenants t
WHERE t.is_active AND t.plan = 'trial' AND t.trial_ends_at IS NOT NULL AND t.trial_ends_at <= sqlc.arg(before)
  AND NOT EXISTS (
      SELECT 1 FROM billing_notices n
      WHERE n.tenant_id = t.id AND n.kind = 'trial_ended'
        AND n.episode = floor(extract(epoch FROM t.trial_ends_at))::bigint::text
  );

-- name: ListOverdueDebts :many
-- Unpaid renewal and usage invoices past their due date, until the company has been told
-- that it is read-only.
SELECT i.* FROM invoices i
JOIN tenants t ON t.id = i.tenant_id
WHERE t.is_active AND i.status = 'open' AND i.kind IN ('renewal', 'usage') AND i.due_at <= sqlc.arg(now)
  AND NOT EXISTS (
      SELECT 1 FROM billing_notices n
      WHERE n.tenant_id = i.tenant_id AND n.kind = 'read_only' AND n.episode = i.number
  );

-- name: ListAccountsNearLimits :many
-- Companies that use 80% or more of their driver places or of the month's texts.
WITH usage AS (
    SELECT t.id, t.plan, t.max_drivers, t.sms_month_quota, t.period_start,
           (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id AND u.role = 'driver' AND u.is_active)::bigint AS active_drivers,
           (SELECT COALESCE(SUM(m.segments), 0) FROM sms_messages m
            WHERE m.tenant_id = t.id AND m.direction = 'outbound' AND m.status = 'sent'
              -- Texts from before a subscription started were the trial's.
              AND m.sent_at >= GREATEST(sqlc.arg(month_start)::timestamptz, t.subscribed_at))::bigint AS texts_sent
    FROM tenants t
    WHERE t.is_active
)
SELECT * FROM usage
WHERE (max_drivers > 0 AND active_drivers * 5 >= max_drivers * 4)
   OR (sms_month_quota > 0 AND texts_sent * 5 >= sms_month_quota * 4);
