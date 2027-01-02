-- The proofs of delivery, and the pictures that show them.

-- name: CreateProof :one
INSERT INTO proof_of_deliveries (
    tenant_id, shipment_id, driver_id,
    recipient_name, recipient_phone,
    signature_url, photo_urls,
    delivery_address, delivery_coordinates,
    delivery_notes, location_verified, location_mismatch_meters, location_reason,
    recorded_at, synced_at, client_id, status, held_reason
) VALUES (
    sqlc.arg(tenant_id), sqlc.arg(shipment_id), sqlc.arg(driver_id),
    sqlc.arg(recipient_name), sqlc.narg(recipient_phone),
    -- Written for a release, so a rollback finds them; pod_media is read.
    sqlc.narg(signature_url), sqlc.arg(photo_urls)::text[],
    sqlc.narg(delivery_address),
    CASE WHEN sqlc.narg(latitude)::float8 IS NULL OR sqlc.narg(longitude)::float8 IS NULL THEN NULL
         ELSE ST_SetSRID(ST_MakePoint(sqlc.narg(longitude)::float8, sqlc.narg(latitude)::float8), 4326)
    END,
    sqlc.narg(delivery_notes), sqlc.arg(location_verified), sqlc.narg(location_mismatch_meters), sqlc.narg(location_reason),
    sqlc.arg(recorded_at), NOW(), sqlc.narg(client_id), sqlc.arg(status), sqlc.narg(held_reason)
) RETURNING id;

-- name: AddPicture :exec
-- A stored picture of a proof: position 0 is the signature, 1, 2… the photos.
INSERT INTO pod_media (
    tenant_id, pod_id, kind, position, storage_key, content_type, size_bytes, md5, taken_at, latitude, longitude
) VALUES (
    sqlc.arg(tenant_id), sqlc.arg(pod_id), sqlc.arg(kind), sqlc.arg(position), sqlc.arg(storage_key), sqlc.arg(content_type),
    sqlc.narg(size_bytes), sqlc.narg(md5), sqlc.narg(taken_at), sqlc.narg(latitude), sqlc.narg(longitude)
);

-- name: GetProofByClientID :one
-- What became of a proof that the driver's app sent before, by the app's own ID
-- for it.
SELECT status, held_reason FROM proof_of_deliveries
WHERE tenant_id = sqlc.arg(tenant_id) AND driver_id = sqlc.arg(driver_id) AND client_id = sqlc.arg(client_id)::text;

-- name: GetAcceptedDriver :one
-- Who recorded the proof that completed a load, if one did.
SELECT driver_id FROM proof_of_deliveries
WHERE tenant_id = $1 AND shipment_id = $2 AND status = 'accepted';

-- name: ListProofs :many
-- Every proof of a load's delivery: the accepted one first, then those held for
-- the office to review and those it dismissed, the newest first.
SELECT p.id, p.status, p.recipient_name, p.recipient_phone, p.delivery_notes, p.recorded_at, p.synced_at,
       EXISTS (SELECT 1 FROM pod_media m WHERE m.tenant_id = p.tenant_id AND m.pod_id = p.id AND m.position = 0) AS has_signature,
       -- The photos' positions, 1, 2…, for the pages' /media/{n} links.
       ARRAY(SELECT m.position FROM pod_media m WHERE m.tenant_id = p.tenant_id AND m.pod_id = p.id AND m.position > 0 ORDER BY m.position)::int[] AS photos,
       -- 0,0 stands for "no fix": it is in the Gulf of Guinea, never a delivery here.
       COALESCE(ST_Y(p.delivery_coordinates), 0)::float8 AS latitude,
       COALESCE(ST_X(p.delivery_coordinates), 0)::float8 AS longitude,
       p.location_verified, p.location_mismatch_meters, p.location_reason,
       p.held_reason, p.reviewed_at,
       u.full_name AS driver_name, r.full_name AS reviewer_name
FROM proof_of_deliveries p
LEFT JOIN users u ON u.tenant_id = p.tenant_id AND u.id = p.driver_id
LEFT JOIN users r ON r.tenant_id = p.tenant_id AND r.id = p.reviewed_by
WHERE p.tenant_id = $1 AND p.shipment_id = $2
ORDER BY (p.status = 'accepted') DESC, p.recorded_at DESC, p.id;

-- name: GetPicture :one
-- The stored picture n of one of a load's proofs: 0 is the signature, then the
-- photos.
SELECT m.storage_key, m.content_type
FROM pod_media m
JOIN proof_of_deliveries p ON p.tenant_id = m.tenant_id AND p.id = m.pod_id
WHERE m.tenant_id = sqlc.arg(tenant_id) AND p.shipment_id = sqlc.arg(shipment_id)
  AND m.pod_id = sqlc.arg(pod_id) AND m.position = sqlc.arg(position);

-- name: GetHeldProof :one
-- A proof that waits for the office, held until the transaction ends.
SELECT p.driver_id, p.recipient_name, p.recorded_at, u.full_name AS driver_name
FROM proof_of_deliveries p
JOIN users u ON u.tenant_id = p.tenant_id AND u.id = p.driver_id
WHERE p.id = sqlc.arg(id) AND p.shipment_id = sqlc.arg(shipment_id) AND p.tenant_id = sqlc.arg(tenant_id)
  AND p.status = 'held'
FOR UPDATE OF p;

-- name: ReviewProof :exec
UPDATE proof_of_deliveries
SET status = sqlc.arg(status), reviewed_at = NOW(), reviewed_by = sqlc.arg(reviewed_by)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: CountHeldProofs :one
SELECT COUNT(*) FROM proof_of_deliveries
WHERE shipment_id = $1 AND tenant_id = $2 AND status = 'held';

-- name: ListRecentRecipients :many
-- Who signed for each receiver's deliveries in the last year, newest first,
-- so the driver app can suggest the name (AC-020.4). The receiver is the
-- consignee, or the customer when the shipment names none.
-- order: a row for each phone and name.
SELECT COALESCE(s.consignee_phone, s.customer_phone)::text AS receiver_phone, p.recipient_name, MAX(p.recorded_at)::timestamptz AS last_at
FROM proof_of_deliveries p
JOIN shipments s ON s.id = p.shipment_id AND s.tenant_id = p.tenant_id
WHERE p.tenant_id = sqlc.arg(tenant_id)
  AND p.status = 'accepted'
  AND COALESCE(s.consignee_phone, s.customer_phone) = ANY(sqlc.arg(phones)::text[])
  AND p.recorded_at > NOW() - INTERVAL '365 days'
GROUP BY receiver_phone, p.recipient_name
ORDER BY receiver_phone, last_at DESC, p.recipient_name;
