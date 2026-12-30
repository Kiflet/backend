-- How the system runs, for whoever runs Kiflet (FR-049).

-- name: MeasureDatabase :one
-- tenant: none, the database itself.
SELECT pg_database_size(current_database())::bigint AS size;

-- name: CountMessages :many
-- tenant: none, the platform's own page, for operators.
-- order: a row for each channel and status.
-- The texts and email that wait, and those sent or failed in the last day.
SELECT 'sms'::text AS channel, status, COUNT(*)::bigint AS messages, MIN(created_at)::timestamptz AS oldest
FROM sms_messages
WHERE direction = 'outbound' AND (status IN ('queued', 'sending') OR created_at > NOW() - INTERVAL '24 hours')
GROUP BY status
UNION ALL
SELECT 'email'::text, status, COUNT(*)::bigint, MIN(created_at)::timestamptz
FROM emails
WHERE status IN ('queued', 'sending') OR created_at > NOW() - INTERVAL '24 hours'
GROUP BY status
ORDER BY 1, 2;
