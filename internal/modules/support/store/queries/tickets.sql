-- Questions from companies to the people running Kiflet, and their answers
-- (FR-049 AC-049.5).

-- name: CreateTicket :one
INSERT INTO support_tickets (tenant_id, subject, opened_by)
VALUES ($1, $2, $3)
RETURNING id;

-- name: AddMessage :exec
INSERT INTO support_messages (ticket_id, tenant_id, author_id, author_name, from_platform, body)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: SetTicketStatus :exec
UPDATE support_tickets
SET status = sqlc.arg(status)::text, updated_at = NOW(),
    closed_at = CASE WHEN sqlc.arg(status)::text = 'closed' THEN NOW() END
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: GetTicket :one
-- A company's ticket, or any company's for the operator, who answers them all.
SELECT t.id, t.tenant_id, t.number, t.subject, t.status, t.created_at, c.name AS company,
       COALESCE(u.full_name, '')::text AS opened_by_name, COALESCE(u.email, '')::text AS opened_by_email
FROM support_tickets t
JOIN tenants c ON c.id = t.tenant_id
LEFT JOIN users u ON u.id = t.opened_by AND u.tenant_id = t.tenant_id
WHERE t.id = sqlc.arg(id) AND (sqlc.narg(tenant_id)::uuid IS NULL OR t.tenant_id = sqlc.narg(tenant_id));

-- name: ListMessages :many
SELECT author_name, from_platform, body, created_at FROM support_messages
WHERE ticket_id = $1 AND tenant_id = $2
ORDER BY created_at, id;

-- name: ListTickets :many
-- A company's tickets, the closed ones last.
SELECT t.id, t.tenant_id, t.number, t.subject, t.status, t.created_at, t.updated_at,
       COALESCE(u.full_name, '')::text AS opened_by_name,
       (SELECT COUNT(*) FROM support_messages m WHERE m.tenant_id = t.tenant_id AND m.ticket_id = t.id)::bigint AS messages
FROM support_tickets t
LEFT JOIN users u ON u.id = t.opened_by AND u.tenant_id = t.tenant_id
WHERE t.tenant_id = $1
ORDER BY t.status = 'closed', t.updated_at DESC, t.id
LIMIT 200;

-- name: ListInbox :many
-- Every company's tickets for the operator: those waiting for an answer first.
SELECT t.id, t.tenant_id, t.number, t.subject, t.status, t.created_at, t.updated_at, c.name AS company,
       COALESCE(u.full_name, '')::text AS opened_by_name,
       (SELECT COUNT(*) FROM support_messages m WHERE m.tenant_id = t.tenant_id AND m.ticket_id = t.id)::bigint AS messages
FROM support_tickets t
JOIN tenants c ON c.id = t.tenant_id
LEFT JOIN users u ON u.id = t.opened_by AND u.tenant_id = t.tenant_id
WHERE (sqlc.narg(status)::text IS NULL OR t.status = sqlc.narg(status))
ORDER BY CASE t.status WHEN 'open' THEN 0 WHEN 'answered' THEN 1 ELSE 2 END, t.updated_at DESC, t.id
LIMIT sqlc.arg(max_rows) OFFSET sqlc.arg(skip);

-- name: CountTickets :many
-- tenant: none, the operator's inbox.
SELECT status, COUNT(*)::bigint AS tickets FROM support_tickets GROUP BY status;

-- name: CountWaiting :one
-- tenant: none, the operator's inbox.
SELECT COUNT(*) FROM support_tickets WHERE status = 'open';

-- name: ListOperators :many
-- tenant: none, the people running Kiflet, whom every company's questions go to.
SELECT full_name, email::text AS email FROM users
WHERE role = 'platform_admin' AND is_active AND email IS NOT NULL
ORDER BY created_at, id;

-- name: ListAdmins :many
-- A company's active admins with an email address, for the answer to a question whose asker
-- has gone.
SELECT full_name, email::text AS email FROM users
WHERE tenant_id = $1 AND role = 'admin' AND is_active AND email IS NOT NULL
ORDER BY created_at, id;

-- name: RenameAuthor :exec
UPDATE support_messages SET author_name = sqlc.arg(name)
WHERE author_id = sqlc.arg(author_id) AND tenant_id = sqlc.arg(tenant_id);
