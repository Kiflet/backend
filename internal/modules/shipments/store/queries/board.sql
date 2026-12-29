-- The office's list of loads. It reads what other modules know of them, who
-- drives, which vehicle and when their phone last synced, in the one query,
-- since the list is searched and sorted by them.

-- name: ListShipments :many
-- Every filter is optional: an empty status list or a NULL argument means "no
-- constraint". Sorting goes through a whitelist of keys rather than
-- interpolated SQL.
SELECT sqlc.embed(s),
       d.full_name AS driver_name,
       v.plate_number AS vehicle_plate,
       sm.last_sync_at AS driver_last_sync
FROM shipments s
LEFT JOIN users d ON d.id = s.driver_id
LEFT JOIN vehicles v ON v.id = s.vehicle_id
LEFT JOIN sync_metadata sm ON sm.driver_id = s.driver_id
WHERE s.tenant_id = sqlc.arg(tenant_id)
  AND (cardinality(sqlc.arg(statuses)::text[]) = 0 OR s.status = ANY(sqlc.arg(statuses)::text[]))
  AND (sqlc.narg(driver_id)::uuid IS NULL OR s.driver_id = sqlc.narg(driver_id)::uuid)
  AND (sqlc.narg(vehicle_id)::uuid IS NULL OR s.vehicle_id = sqlc.narg(vehicle_id)::uuid)
  AND (sqlc.narg(priority)::text IS NULL OR s.priority = sqlc.narg(priority)::text)
  AND (sqlc.narg(date_from)::timestamptz IS NULL OR s.created_at >= sqlc.narg(date_from)::timestamptz)
  AND (sqlc.narg(date_to)::timestamptz IS NULL OR s.created_at < sqlc.narg(date_to)::timestamptz)
  AND (sqlc.narg(origin)::text IS NULL
       OR s.origin_city ILIKE sqlc.narg(origin)::text
       OR s.origin_address ILIKE '%' || sqlc.narg(origin)::text || '%')
  AND (sqlc.narg(destination)::text IS NULL
       OR s.destination_city ILIKE sqlc.narg(destination)::text
       OR s.destination_address ILIKE '%' || sqlc.narg(destination)::text || '%')
  -- All in one text, put in lower case once: twice as fast as an ILIKE on
  -- each. A line end keeps a word from matching across two of them.
  AND (sqlc.narg(query)::text IS NULL
       OR lower(concat_ws(E'\n', s.tracking_number, s.customer_name, s.customer_phone, s.consignee_name, s.consignee_phone, d.full_name))
          LIKE lower('%' || sqlc.narg(query)::text || '%'))
ORDER BY
  CASE WHEN sqlc.arg(sort)::text = 'created_asc' THEN s.created_at END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'eta_asc' THEN s.estimated_delivery END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'eta_desc' THEN s.estimated_delivery END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'updated_desc' THEN s.updated_at END DESC,
  -- Statuses sort in the order a shipment goes through them.
  CASE WHEN sqlc.arg(sort)::text = 'status' THEN array_position(ARRAY['pending', 'assigned', 'in_transit', 'delayed', 'arrived', 'issue', 'delivered', 'cancelled'], s.status) END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'status_desc' THEN array_position(ARRAY['pending', 'assigned', 'in_transit', 'delayed', 'arrived', 'issue', 'delivered', 'cancelled'], s.status) END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'customer' THEN lower(s.customer_name) END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'customer_desc' THEN lower(s.customer_name) END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'tracking' THEN s.tracking_number END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'tracking_desc' THEN s.tracking_number END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'driver' THEN lower(d.full_name) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'driver_desc' THEN lower(d.full_name) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'route' THEN lower(COALESCE(s.origin_city, s.origin_address)) END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'route' THEN lower(COALESCE(s.destination_city, s.destination_address)) END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'route_desc' THEN lower(COALESCE(s.origin_city, s.origin_address)) END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'route_desc' THEN lower(COALESCE(s.destination_city, s.destination_address)) END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'priority' THEN
      CASE s.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 ELSE 2 END
  END ASC,
  -- The ID settles what is left, so that no load is on two pages or on none.
  s.created_at DESC, s.id
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- name: CountShipments :one
SELECT COUNT(*)
FROM shipments s
LEFT JOIN users d ON d.id = s.driver_id
WHERE s.tenant_id = sqlc.arg(tenant_id)
  AND (cardinality(sqlc.arg(statuses)::text[]) = 0 OR s.status = ANY(sqlc.arg(statuses)::text[]))
  AND (sqlc.narg(driver_id)::uuid IS NULL OR s.driver_id = sqlc.narg(driver_id)::uuid)
  AND (sqlc.narg(vehicle_id)::uuid IS NULL OR s.vehicle_id = sqlc.narg(vehicle_id)::uuid)
  AND (sqlc.narg(priority)::text IS NULL OR s.priority = sqlc.narg(priority)::text)
  AND (sqlc.narg(date_from)::timestamptz IS NULL OR s.created_at >= sqlc.narg(date_from)::timestamptz)
  AND (sqlc.narg(date_to)::timestamptz IS NULL OR s.created_at < sqlc.narg(date_to)::timestamptz)
  AND (sqlc.narg(origin)::text IS NULL
       OR s.origin_city ILIKE sqlc.narg(origin)::text
       OR s.origin_address ILIKE '%' || sqlc.narg(origin)::text || '%')
  AND (sqlc.narg(destination)::text IS NULL
       OR s.destination_city ILIKE sqlc.narg(destination)::text
       OR s.destination_address ILIKE '%' || sqlc.narg(destination)::text || '%')
  -- All in one text, put in lower case once: twice as fast as an ILIKE on
  -- each. A line end keeps a word from matching across two of them.
  AND (sqlc.narg(query)::text IS NULL
       OR lower(concat_ws(E'\n', s.tracking_number, s.customer_name, s.customer_phone, s.consignee_name, s.consignee_phone, d.full_name))
          LIKE lower('%' || sqlc.narg(query)::text || '%'));
