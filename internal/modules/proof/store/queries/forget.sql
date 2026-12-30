-- What deliveries say of people, and its removal once the keeping period is over (FR-041).

-- name: ForgetReceivers :exec
-- tenant: none, retention, which has chosen the loads, by their IDs.
UPDATE proof_of_deliveries
SET recipient_name = 'Removed', recipient_phone = NULL, signature_data = NULL, signature_url = NULL,
    photo_urls = '{}', delivery_notes = NULL, delivery_address = NULL, delivery_coordinates = NULL
WHERE shipment_id = ANY(sqlc.arg(loads)::uuid[]);

-- name: RemovePictures :many
-- tenant: none, retention, which has chosen the loads, by their IDs.
DELETE FROM pod_media m
USING proof_of_deliveries p
WHERE p.tenant_id = m.tenant_id AND p.id = m.pod_id AND p.shipment_id = ANY(sqlc.arg(loads)::uuid[])
RETURNING m.storage_key;

-- name: ListTenantFiles :many
-- What storage has of a company: the pictures of its deliveries, and those sent for
-- deliveries still to come.
SELECT m.storage_key FROM pod_media m WHERE m.tenant_id = $1
UNION
SELECT u.storage_key FROM uploads u WHERE u.tenant_id = $1;
