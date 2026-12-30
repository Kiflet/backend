-- A company as billing knows it: the columns of tenants about its plan, its trial and what
-- it owes, which only this module writes. The rest of the table is tenancy's.

-- name: GetAccount :one
-- tenant: none, the company itself, by its ID; the caller holds it from who is signed in or the payment.
SELECT * FROM tenants WHERE id = $1;

-- name: HoldAccount :one
-- tenant: none, the company itself, by its ID; the caller holds it from who is signed in or the payment.
SELECT * FROM tenants WHERE id = $1 FOR UPDATE;

-- name: SaveSubscription :exec
-- tenant: none, the company itself, by its ID; the caller holds it from who is signed in or the payment.
-- The month's allowance of texts only ever rises until the month ends.
UPDATE tenants
SET plan = sqlc.arg(plan),
    billing_cycle = sqlc.arg(billing_cycle),
    max_drivers = sqlc.arg(max_drivers),
    sms_quota = sqlc.arg(sms_quota),
    sms_month_quota = GREATEST(sms_month_quota, sqlc.arg(sms_quota)::int),
    period_start = sqlc.narg(period_start),
    period_end = sqlc.narg(period_end),
    subscribed_at = sqlc.narg(subscribed_at),
    pending_plan = sqlc.narg(pending_plan),
    pending_cycle = sqlc.narg(pending_cycle),
    billing_anchor_day = sqlc.narg(billing_anchor_day),
    renewal_cancelled_at = sqlc.narg(renewal_cancelled_at),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- name: SetOffer :exec
-- tenant: none, the company itself, by its ID; the caller is the platform's operator.
UPDATE tenants
SET enterprise_price_santim = sqlc.narg(price_santim),
    enterprise_max_drivers = sqlc.narg(max_drivers),
    enterprise_sms_quota = sqlc.narg(sms_quota),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- name: SetTrialEnd :exec
-- tenant: none, the company itself, by its ID; the caller is the platform's operator.
UPDATE tenants SET trial_ends_at = $2, updated_at = NOW() WHERE id = $1 AND plan = 'trial';

-- name: SettleTexts :exec
-- tenant: none, the company itself, by its ID, for the billing job.
-- The months before this one are settled: this one starts with the current allowance.
UPDATE tenants SET sms_billed_month = $2, sms_month_quota = sms_quota WHERE id = $1;

-- name: ListContacts :many
-- The company's active admins with an email address: invoices and billing notices go to
-- those who confirmed theirs.
SELECT full_name, email::text AS email, (email_verified_at IS NOT NULL)::bool AS verified FROM users
WHERE tenant_id = $1 AND role = 'admin' AND is_active AND email IS NOT NULL
ORDER BY created_at, id;

-- name: AddNotice :execrows
-- None when the company was told already.
INSERT INTO billing_notices (tenant_id, kind, episode) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: CountTextsSent :one
-- In SMS parts: a long text counts as several.
SELECT COALESCE(SUM(segments), 0)::bigint FROM sms_messages
WHERE tenant_id = $1 AND direction = 'outbound' AND status = 'sent'
  AND sent_at >= sqlc.arg(since) AND sent_at < sqlc.arg(until);
