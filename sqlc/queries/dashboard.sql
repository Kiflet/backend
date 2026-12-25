-- name: ListSavedFilters :many
SELECT * FROM saved_filters
WHERE tenant_id = $1 AND user_id = $2
ORDER BY name;

-- name: CountSavedFilters :one
SELECT COUNT(*) FROM saved_filters WHERE tenant_id = $1 AND user_id = $2;

-- name: SaveFilter :one
-- Saving under an existing name replaces that view.
INSERT INTO saved_filters (tenant_id, user_id, name, query)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, name) DO UPDATE SET query = EXCLUDED.query, created_at = NOW()
RETURNING *;

-- name: DeleteSavedFilter :execrows
DELETE FROM saved_filters WHERE id = $1 AND tenant_id = $2 AND user_id = $3;

-- name: ListDriversOnTheRoad :many
-- Active drivers with a shipment assigned or under way: who a message to
-- "every driver on the road" reaches.
SELECT u.id, u.full_name, u.phone, sm.last_sync_at,
       COUNT(s.id)::bigint AS shipments
FROM users u
JOIN shipments s ON s.driver_id = u.id
     AND s.status IN ('assigned', 'in_transit', 'delayed', 'arrived', 'issue')
LEFT JOIN sync_metadata sm ON sm.driver_id = u.id
WHERE u.tenant_id = $1 AND u.role = 'driver' AND u.is_active
GROUP BY u.id, u.full_name, u.phone, sm.last_sync_at
ORDER BY u.full_name;

-- name: CreateBroadcast :one
INSERT INTO broadcasts (tenant_id, body, sent_by, sender_name)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: AddBroadcastRecipient :exec
INSERT INTO broadcast_recipients (tenant_id, broadcast_id, driver_id, by_sms)
VALUES (sqlc.arg(tenant_id), sqlc.arg(broadcast_id), sqlc.arg(driver_id), sqlc.arg(by_sms))
ON CONFLICT DO NOTHING;

-- name: ListBroadcasts :many
SELECT b.id, b.body, b.sender_name, b.created_at,
       COUNT(r.driver_id)::bigint AS recipients,
       COUNT(r.driver_id) FILTER (WHERE r.by_sms)::bigint AS by_sms
FROM broadcasts b
LEFT JOIN broadcast_recipients r ON r.broadcast_id = b.id
WHERE b.tenant_id = $1
GROUP BY b.id
ORDER BY b.created_at DESC
LIMIT $2;

-- name: ListDriverBroadcasts :many
-- Messages to every driver on the road that reached this driver: those
-- the driver's feed names (ids), or with none named the newest since a
-- time, for a full download.
SELECT b.id, b.body, b.sender_name, b.created_at
FROM broadcasts b
JOIN broadcast_recipients r ON r.broadcast_id = b.id
WHERE b.tenant_id = sqlc.arg(tenant_id)
  AND r.driver_id = sqlc.arg(driver_id)
  AND (sqlc.narg(ids)::uuid[] IS NULL OR b.id = ANY(sqlc.narg(ids)::uuid[]))
  AND b.created_at > sqlc.arg(since)
ORDER BY b.created_at DESC
LIMIT sqlc.arg(max_messages);

-- name: DeleteOldBroadcasts :exec
-- tenant: none, retention, across every company.
DELETE FROM broadcasts WHERE created_at < $1;

-- name: ListAlertEmailRecipients :many
-- Office staff who asked to have alerts of this type emailed to them, at a
-- confirmed address.
SELECT full_name, email
FROM users
WHERE tenant_id = sqlc.arg(tenant_id)
  AND role IN ('dispatcher', 'fleet_manager', 'admin')
  AND is_active
  AND email IS NOT NULL
  AND email_verified_at IS NOT NULL
  AND sqlc.arg(alert_type)::text = ANY(alert_emails);

-- name: ListAlertSMSRecipients :many
-- Office staff who asked to have alerts of this type texted to them.
SELECT full_name, phone
FROM users
WHERE tenant_id = sqlc.arg(tenant_id)
  AND role IN ('dispatcher', 'fleet_manager', 'admin')
  AND is_active
  AND phone IS NOT NULL
  AND sqlc.arg(alert_type)::text = ANY(alert_sms);

-- name: ListLongStops :many
-- Across tenants. Loads on the road whose truck has stood within 300 m of
-- one place for the company's stop_minutes (alert_rules) or longer, going by
-- a position from the last 20 minutes. The stop began when the truck came to
-- stand there (driver_positions.standing_since), or when the load left; that
-- is the episode, so each stop is raised once. Whether it is in a town is
-- decided by the caller.
SELECT s.id, s.tenant_id, s.tracking_number, s.driver_id,
       ST_Y(p.coordinates)::float8 AS latitude, ST_X(p.coordinates)::float8 AS longitude,
       GREATEST(p.standing_since, s.picked_up_at)::timestamptz AS stopped_since,
       floor(extract(epoch FROM GREATEST(p.standing_since, s.picked_up_at)))::bigint::text AS episode
FROM shipments s
JOIN driver_positions p ON p.tenant_id = s.tenant_id AND p.driver_id = s.driver_id
LEFT JOIN alert_rules r ON r.tenant_id = s.tenant_id
WHERE s.status IN ('in_transit', 'delayed')
  AND COALESCE(r.stop_on, true)
  AND p.recorded_at > NOW() - INTERVAL '20 minutes'
  AND p.recorded_at > s.picked_up_at
  AND p.recorded_at - GREATEST(p.standing_since, s.picked_up_at) >= make_interval(mins => COALESCE(r.stop_minutes, 45))
  -- Still there: a release before this one moves the truck and not this.
  AND ST_DWithin(p.coordinates::geography, p.standing_at::geography, 300)
ORDER BY stopped_since, s.id;

-- name: SetAlertEmails :exec
UPDATE users SET alert_emails = sqlc.arg(alert_types)::text[], updated_at = NOW()
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id);

-- name: ListRouteDeviations :many
-- Across tenants. Loads on the road whose truck is heading away from the
-- destination: its latest fix, from the last half hour, is more than
-- the company's route_km (alert_rules) further from the destination than a
-- fix from about an hour earlier. There is no road routing offline, so this is the deviation
-- that can be told from GPS alone (FR-033). The episode, the six-hour
-- window of the latest fix, raises at most one alert per load that often.
SELECT l.id, l.tenant_id, l.tracking_number, l.driver_id, l.destination_city,
       ST_Distance(l.here, l.dest)::float8 AS distance_now,
       ST_Distance(e.there, l.dest)::float8 AS distance_before,
       (floor(extract(epoch FROM l.recorded_at) / 21600))::bigint::text AS episode
FROM (
    SELECT s.id, s.tenant_id, s.tracking_number, s.driver_id, s.destination_city, s.picked_up_at,
           ST_SetSRID(ST_MakePoint(s.destination_lng, s.destination_lat), 4326)::geography AS dest,
           p.coordinates::geography AS here, p.recorded_at,
           COALESCE(r.route_km, 20) * 1000.0 AS min_gain
    FROM shipments s
    JOIN driver_positions p ON p.tenant_id = s.tenant_id AND p.driver_id = s.driver_id
    LEFT JOIN alert_rules r ON r.tenant_id = s.tenant_id
    WHERE s.status IN ('in_transit', 'delayed')
      AND COALESCE(r.route_on, true)
      AND s.destination_lat IS NOT NULL AND s.destination_lng IS NOT NULL
      AND p.recorded_at > NOW() - INTERVAL '30 minutes'
      AND p.recorded_at > s.picked_up_at + INTERVAL '45 minutes'
) l
JOIN LATERAL (
    -- The last fix at least an hour before, or else the first since: one
    -- step into the index each, in one or two days' partitions.
    SELECT ST_SetSRID(ST_MakePoint(f.longitude, f.latitude), 4326)::geography AS there
    FROM (
        (SELECT t.latitude, t.longitude, t.recorded_at FROM tracking_events t
         WHERE t.tenant_id = l.tenant_id AND t.driver_id = l.driver_id AND t.recorded_at > l.picked_up_at
           AND t.recorded_at > NOW() - INTERVAL '2 hours'
           AND t.recorded_at BETWEEN l.recorded_at - INTERVAL '90 minutes' AND l.recorded_at - INTERVAL '60 minutes'
         ORDER BY t.recorded_at DESC LIMIT 1)
        UNION ALL
        (SELECT t.latitude, t.longitude, t.recorded_at FROM tracking_events t
         WHERE t.tenant_id = l.tenant_id AND t.driver_id = l.driver_id AND t.recorded_at > l.picked_up_at
           AND t.recorded_at > NOW() - INTERVAL '2 hours'
           AND t.recorded_at BETWEEN l.recorded_at - INTERVAL '60 minutes' AND l.recorded_at - INTERVAL '45 minutes'
         ORDER BY t.recorded_at LIMIT 1)
    ) f
    ORDER BY f.recorded_at LIMIT 1
) e ON true
WHERE ST_Distance(l.here, l.dest) - ST_Distance(e.there, l.dest) > l.min_gain
ORDER BY l.recorded_at DESC, l.id
LIMIT 500;
