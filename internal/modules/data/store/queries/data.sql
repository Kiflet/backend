-- What a company holds, for its download (AC-041.5), and what is needed to delete one.

-- name: AllowForgetting :exec
-- tenant: none, a setting for this transaction, not a table.
-- Lets this transaction change the audit log and the loads' history, which are append-only
-- (the append_only trigger).
SELECT set_config('kiflet.purge', 'on', true);

-- name: HoldCompany :one
-- A company about to be deleted, with how much goes with it.
SELECT t.name,
       (SELECT COUNT(*) FROM shipments s WHERE s.tenant_id = t.id)::bigint AS shipments,
       (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id)::bigint AS people,
       (SELECT COUNT(*) FROM vehicles v WHERE v.tenant_id = t.id)::bigint AS vehicles,
       (SELECT COUNT(*) FROM invoices i WHERE i.tenant_id = t.id)::bigint AS invoices
FROM tenants t
WHERE t.id = sqlc.arg(tenant_id)
FOR UPDATE;

-- name: ExportShipments :many
SELECT s.tracking_number, s.status, COALESCE(s.status_reason, '')::text AS status_reason, s.priority,
       s.created_at, s.planned_pickup_at, s.picked_up_at, s.estimated_delivery, s.actual_delivery,
       COALESCE(s.origin_city, '')::text AS origin_city, s.origin_address,
       COALESCE(s.destination_city, '')::text AS destination_city, s.destination_address,
       s.customer_name, s.customer_phone,
       COALESCE(s.consignee_name, '')::text AS consignee_name, COALESCE(s.consignee_phone, '')::text AS consignee_phone,
       COALESCE(s.cargo_description, '')::text AS cargo_description,
       COALESCE(s.cargo_weight, 0)::float8 AS cargo_weight_kg, s.cargo_value_santim, s.cargo_pieces, s.cargo_unit,
       COALESCE(s.special_instructions, '')::text AS special_instructions,
       COALESCE(u.full_name, '')::text AS driver_name, COALESCE(v.plate_number, '')::text AS vehicle_plate,
       s.customer_confirmed_at, COALESCE(s.customer_feedback, '')::text AS customer_feedback, s.anonymised_at
FROM shipments s
LEFT JOIN users u ON u.id = s.driver_id AND u.tenant_id = s.tenant_id
LEFT JOIN vehicles v ON v.id = s.vehicle_id AND v.tenant_id = s.tenant_id
WHERE s.tenant_id = $1
ORDER BY s.created_at, s.id;

-- name: ExportEvents :many
-- order: events are only added, so those of one moment stay as they were written.
SELECT s.tracking_number, e.occurred_at, e.event_type,
       COALESCE(e.from_status, '')::text AS from_status, COALESCE(e.to_status, '')::text AS to_status,
       COALESCE(e.reason, '')::text AS reason, COALESCE(e.note, '')::text AS note,
       e.actor_name, e.source, e.latitude, e.longitude
FROM shipment_events e
JOIN shipments s ON s.id = e.shipment_id AND s.tenant_id = e.tenant_id
WHERE e.tenant_id = $1
ORDER BY s.created_at, e.occurred_at;

-- name: ExportDeliveries :many
SELECT s.tracking_number, p.status, p.recorded_at, p.synced_at, p.recipient_name,
       COALESCE(p.recipient_phone, '')::text AS recipient_phone, COALESCE(u.full_name, '')::text AS driver_name,
       -- 0,0 stands for a phone that didn't know where it was.
       COALESCE(ST_Y(p.delivery_coordinates), 0)::float8 AS latitude,
       COALESCE(ST_X(p.delivery_coordinates), 0)::float8 AS longitude,
       p.location_verified, COALESCE(p.location_mismatch_meters, 0)::float8 AS mismatch_meters,
       COALESCE(p.location_reason, '')::text AS location_reason, COALESCE(p.delivery_notes, '')::text AS delivery_notes,
       COALESCE((SELECT m.storage_key FROM pod_media m
                 WHERE m.tenant_id = p.tenant_id AND m.pod_id = p.id AND m.position = 0), '')::text AS signature_key,
       ARRAY(SELECT m.storage_key FROM pod_media m
             WHERE m.tenant_id = p.tenant_id AND m.pod_id = p.id AND m.position > 0
             ORDER BY m.position)::text[] AS photo_keys
FROM proof_of_deliveries p
JOIN shipments s ON s.id = p.shipment_id AND s.tenant_id = p.tenant_id
LEFT JOIN users u ON u.id = p.driver_id AND u.tenant_id = p.tenant_id
WHERE p.tenant_id = $1
ORDER BY p.recorded_at, p.id;

-- name: ExportPeople :many
SELECT u.full_name, u.role, COALESCE(u.phone, '')::text AS phone, COALESCE(u.email, '')::text AS email,
       u.is_active, COALESCE(v.plate_number, '')::text AS vehicle_plate, u.created_at, u.last_login_at, u.anonymised_at,
       u.licence_expires_on
FROM users u
LEFT JOIN vehicles v ON v.id = u.vehicle_id AND v.tenant_id = u.tenant_id
WHERE u.tenant_id = $1
ORDER BY u.role = 'driver', u.full_name, u.id;

-- name: ExportVehicles :many
SELECT plate_number, COALESCE(vehicle_type, '')::text AS vehicle_type, COALESCE(capacity_kg, 0)::float8 AS capacity_kg,
       is_active, created_at, insurance_expires_on, inspection_due_on
FROM vehicles
WHERE tenant_id = $1
ORDER BY plate_number;

-- name: ExportDocuments :many
SELECT s.tracking_number, d.kind, d.name, d.storage_key, d.size_bytes, d.uploaded_by_name, d.created_at
FROM shipment_documents d
JOIN shipments s ON s.id = d.shipment_id AND s.tenant_id = d.tenant_id
WHERE d.tenant_id = $1
ORDER BY s.created_at, d.created_at, d.id;

-- name: ExportCharges :many
SELECT s.tracking_number, c.description, c.amount_santim, c.created_at
FROM shipment_charges c
JOIN shipments s ON s.id = c.shipment_id AND s.tenant_id = c.tenant_id
WHERE c.tenant_id = $1
ORDER BY s.created_at, c.created_at, c.id;
