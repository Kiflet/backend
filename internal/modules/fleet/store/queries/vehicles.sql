-- The fleet module's vehicles, with their papers (insurance, inspection).

-- name: GetVehicleByID :one
SELECT * FROM vehicles
WHERE id = $1 AND tenant_id = $2;

-- name: GetVehicleForUpdate :one
-- A vehicle about to be edited, held until the transaction ends so that no
-- other edit comes between reading it and writing it.
SELECT * FROM vehicles
WHERE id = $1 AND tenant_id = $2
FOR NO KEY UPDATE;

-- name: ListVehicleDrivers :many
-- The drivers who have a vehicle as their usual one.
SELECT id, full_name, is_active FROM users
WHERE vehicle_id = sqlc.arg(vehicle_id) AND tenant_id = sqlc.arg(tenant_id) AND role = 'driver'
ORDER BY is_active DESC, full_name, id;

-- name: ListActiveVehiclesByTenant :many
SELECT * FROM vehicles
WHERE tenant_id = $1 AND is_active
ORDER BY plate_number;

-- name: ListPlates :many
-- Some vehicles' plates, those out of service too: a load still says which
-- truck took it.
SELECT id, plate_number FROM vehicles
WHERE tenant_id = sqlc.arg(tenant_id) AND id = ANY(sqlc.arg(ids)::uuid[]);

-- name: CreateVehicle :one
INSERT INTO vehicles (tenant_id, plate_number, vehicle_type, capacity_kg, is_active, insurance_expires_on, inspection_due_on)
VALUES ($1, $2, $3, $4, true, sqlc.narg(insurance_expires_on), sqlc.narg(inspection_due_on))
RETURNING *;

-- name: UpdateVehicle :one
UPDATE vehicles
SET plate_number = $3,
    vehicle_type = $4,
    capacity_kg = $5,
    is_active = $6,
    insurance_expires_on = sqlc.narg(insurance_expires_on),
    inspection_due_on = sqlc.narg(inspection_due_on)
WHERE id = $1 AND tenant_id = $2
RETURNING *;

-- name: CountVehiclesByTenant :one
SELECT COUNT(*) FROM vehicles WHERE tenant_id = $1 AND is_active;

-- name: ListVehiclesWithDrivers :many
-- The vehicles page: each vehicle with its drivers and what it carries, read
-- from identity's and shipments' tables, since the page is of the fleet.
SELECT sqlc.embed(v),
       COALESCE((SELECT string_agg(u.full_name, ', ' ORDER BY u.full_name)
        FROM users u WHERE u.vehicle_id = v.id AND u.is_active), '')::text AS driver_names,
       (SELECT COUNT(*) FROM shipments s
        WHERE s.vehicle_id = v.id
          AND s.status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue'))::bigint AS active_shipments,
       EXISTS (SELECT 1 FROM shipments s
               WHERE s.vehicle_id = v.id AND s.tenant_id = v.tenant_id
                 AND s.status IN ('in_transit', 'delayed', 'arrived', 'issue'))::bool AS on_road
FROM vehicles v
WHERE v.tenant_id = $1
ORDER BY v.is_active DESC, v.plate_number;
