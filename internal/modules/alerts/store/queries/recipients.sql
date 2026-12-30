-- Who gets a copy of an alert: columns of users that are the alerts module's
-- (alert_emails, alert_sms and alerts_seen_at).

-- name: ListEmailCopies :many
-- Office staff who asked to have alerts of this type emailed to them, at a
-- confirmed address.
SELECT full_name, email
FROM users
WHERE tenant_id = sqlc.arg(tenant_id)
  AND role IN ('dispatcher', 'fleet_manager', 'admin')
  AND is_active
  AND email IS NOT NULL
  AND email_verified_at IS NOT NULL
  AND sqlc.arg(alert_type)::text = ANY(alert_emails);

-- name: ListTextCopies :many
-- Office staff who asked to have alerts of this type texted to them.
SELECT phone
FROM users
WHERE tenant_id = sqlc.arg(tenant_id)
  AND role IN ('dispatcher', 'fleet_manager', 'admin')
  AND is_active
  AND phone IS NOT NULL
  AND sqlc.arg(alert_type)::text = ANY(alert_sms);

-- name: ListRecipients :many
-- The company's office, as the settings page shows who gets which alerts.
SELECT id, full_name, role, alert_emails, alert_sms,
       (email_verified_at IS NOT NULL)::bool AS email_confirmed, (phone IS NOT NULL)::bool AS has_phone
FROM users
WHERE tenant_id = sqlc.arg(tenant_id) AND role <> 'driver' AND is_active AND anonymised_at IS NULL
ORDER BY full_name, id;

-- name: GetRecipient :one
-- One of the office, even one who can't sign in now.
SELECT id, full_name, role, alert_emails, alert_sms,
       (email_verified_at IS NOT NULL)::bool AS email_confirmed, (phone IS NOT NULL)::bool AS has_phone
FROM users
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND role <> 'driver';

-- name: SetEmailCopies :exec
UPDATE users SET alert_emails = sqlc.arg(alert_types)::text[], updated_at = NOW()
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: SetCopies :exec
-- Which alert types a member of staff is emailed and texted.
UPDATE users SET alert_emails = sqlc.arg(alert_emails), alert_sms = sqlc.arg(alert_sms)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND role <> 'driver';
