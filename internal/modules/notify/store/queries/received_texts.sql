-- name: RecordReceivedText :one
-- tenant: none, a text is recorded before it is known whose driver sent it.
-- One the provider sent before (the same ID) is not recorded again: no row.
INSERT INTO sms_messages (direction, phone, body, purpose, status, provider, provider_message_id)
VALUES ('inbound', sqlc.arg(phone), sqlc.arg(body), 'inbound', 'received', sqlc.arg(provider), sqlc.narg(provider_message_id))
ON CONFLICT (provider, direction, provider_message_id) WHERE provider_message_id IS NOT NULL DO NOTHING
RETURNING id;

-- name: FileReceivedText :exec
-- Files a received text under the company and the load it turned out to be
-- about, once the sender is known.
UPDATE sms_messages SET tenant_id = sqlc.arg(tenant_id), shipment_id = sqlc.narg(shipment_id)
WHERE id = sqlc.arg(id) AND direction = 'inbound';

-- name: CountRepliesSince :one
-- tenant: none, a limit on one phone number, whoever's it is.
SELECT COUNT(*) FROM sms_messages
WHERE phone = sqlc.arg(phone) AND purpose = 'driver_reply' AND direction = 'outbound' AND created_at >= sqlc.arg(since);

-- name: IsPhoneOptedOut :one
-- tenant: none, opting out is the phone's, from every company's texts.
SELECT EXISTS (SELECT 1 FROM sms_opt_outs WHERE phone = sqlc.arg(phone));

-- name: OptOut :exec
-- tenant: none, opting out is the phone's, from every company's texts.
INSERT INTO sms_opt_outs (phone) VALUES (sqlc.arg(phone)) ON CONFLICT DO NOTHING;

-- name: OptIn :exec
-- tenant: none, opting out is the phone's, from every company's texts.
DELETE FROM sms_opt_outs WHERE phone = sqlc.arg(phone);
