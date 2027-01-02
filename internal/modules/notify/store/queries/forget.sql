-- The texts and email to someone whose details are removed (FR-041).

-- name: DeleteTextsOfLoads :exec
-- tenant: none, retention, which has chosen the loads, by their IDs.
DELETE FROM sms_messages WHERE shipment_id = ANY(sqlc.arg(loads)::uuid[]);

-- name: DeleteTextsTo :exec
DELETE FROM sms_messages WHERE tenant_id = sqlc.arg(tenant_id) AND phone = sqlc.arg(phone);

-- name: DeleteEmailsTo :exec
DELETE FROM emails WHERE tenant_id = sqlc.arg(tenant_id) AND to_address = sqlc.arg(address);
