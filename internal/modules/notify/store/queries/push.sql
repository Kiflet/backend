-- name: RegisterToken :exec
-- tenant: none, a phone's token moves to whoever signs in on it, in any company.
-- A phone given a new token by Expo keeps only that one.
WITH older AS (
    DELETE FROM push_tokens o
    WHERE o.tenant_id = sqlc.arg(tenant_id) AND o.driver_id = sqlc.arg(driver_id)
      AND o.device_id = sqlc.arg(device_id) AND sqlc.arg(device_id) <> '' AND o.token <> sqlc.arg(token)
)
INSERT INTO push_tokens (token, tenant_id, driver_id, session_id, device_id, platform)
VALUES (sqlc.arg(token), sqlc.arg(tenant_id), sqlc.arg(driver_id), sqlc.arg(session_id), sqlc.arg(device_id), sqlc.arg(platform))
ON CONFLICT (token) DO UPDATE SET
    tenant_id = EXCLUDED.tenant_id, driver_id = EXCLUDED.driver_id, session_id = EXCLUDED.session_id,
    device_id = EXCLUDED.device_id, platform = EXCLUDED.platform, updated_at = NOW();

-- name: TokensOf :many
-- tenant: none, many companies' events are handled together; the caller
-- matches each token's company with its event's.
SELECT token, tenant_id, driver_id, session_id FROM push_tokens
WHERE driver_id = ANY(sqlc.arg(driver_ids)::uuid[]);

-- name: DropTokens :exec
-- tenant: none, tokens Expo says are gone, or whose sign-in has ended.
DELETE FROM push_tokens WHERE token = ANY(sqlc.arg(tokens)::text[]);

-- name: KeepTickets :exec
-- tenant: none, what Expo answered for the tokens of a batch.
-- The oldest not asked about stays, so a busy phone is asked about too.
UPDATE push_tokens p SET ticket_id = t.ticket, ticket_at = NOW()
FROM (SELECT unnest(sqlc.arg(tokens)::text[]) AS token, unnest(sqlc.arg(tickets)::text[]) AS ticket) t
WHERE p.token = t.token AND p.ticket_id IS NULL;

-- name: TicketsBefore :many
-- tenant: none, the job asks Expo about every company's.
-- order: any, among those of one moment: each is asked about on its own.
SELECT token, ticket_id::text AS ticket_id FROM push_tokens
WHERE ticket_id IS NOT NULL AND ticket_at < sqlc.arg(before)
ORDER BY ticket_at
LIMIT sqlc.arg(max_tickets);

-- name: ClearTickets :exec
-- tenant: none, the tickets the job asked about.
UPDATE push_tokens SET ticket_id = NULL, ticket_at = NULL
WHERE ticket_id = ANY(sqlc.arg(tickets)::text[]);

-- name: ForgetTokens :exec
DELETE FROM push_tokens WHERE driver_id = sqlc.arg(driver_id) AND tenant_id = sqlc.arg(tenant_id);
