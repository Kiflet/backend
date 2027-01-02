-- What loads say of people, and its removal once the keeping period is over or someone asks
-- (FR-041). The history is append-only: only a transaction that says so may change it.

-- name: ListLoadsToForget :many
-- tenant: none, retention, across every company.
-- Loads that finished before a time and still hold their customer's details (AC-041.2,
-- AC-041.3).
SELECT id FROM shipments
WHERE anonymised_at IS NULL AND status IN ('delivered', 'cancelled')
  AND COALESCE(actual_delivery, status_changed_at, updated_at) < sqlc.arg(before)::timestamptz
ORDER BY updated_at, id
LIMIT sqlc.arg(max_rows);

-- name: ForgetCustomers :exec
-- tenant: none, retention, which has chosen the loads, by their IDs.
-- What reports count stays: dates, statuses, reasons, cities, driver, vehicle and cargo.
UPDATE shipments
SET customer_name = 'Former customer', customer_phone = '', consignee_name = NULL, consignee_phone = NULL,
    special_instructions = NULL, status_note = NULL,
    customer_feedback = NULL, confirm_token = NULL, origin_address = '', destination_address = '',
    origin_lat = NULL, origin_lng = NULL, destination_lat = NULL, destination_lng = NULL,
    anonymised_at = NOW()
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: ForgetWhatWasWritten :exec
-- tenant: none, retention, which has chosen the loads, by their IDs.
-- Notes, positions and details may name the receiver; a customer's own confirmation carries
-- their name.
UPDATE shipment_events
SET note = NULL, details = NULL, latitude = NULL, longitude = NULL,
    actor_name = CASE WHEN source = 'customer' THEN 'Customer' ELSE actor_name END
WHERE shipment_id = ANY(sqlc.arg(ids)::uuid[]);

-- name: RemoveDocuments :many
-- tenant: none, retention, which has chosen the loads, by their IDs.
DELETE FROM shipment_documents WHERE shipment_id = ANY(sqlc.arg(ids)::uuid[])
RETURNING storage_key;

-- name: ListTenantDocumentKeys :many
SELECT storage_key FROM shipment_documents WHERE tenant_id = $1;

-- name: RenameActor :exec
UPDATE shipment_events SET actor_name = sqlc.arg(name)
WHERE actor_id = sqlc.arg(actor_id) AND tenant_id = sqlc.arg(tenant_id);
