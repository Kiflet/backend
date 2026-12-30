-- What the scheduler looks for every minute, across every company: the episode of each is
-- the situation, which is told of once.

-- name: ListStaleActiveDrivers :many
-- Drivers carrying a shipment who have not been heard from since the cutoff.
-- Last contact is the later of the last app sync and the shipment's last
-- status change, so a driver reporting by SMS counts as in touch and one who
-- never installed the app is still caught. How long counts as quiet is the
-- company's rule (alert_rules.offline_minutes, four hours by default).
SELECT DISTINCT ON (s.driver_id)
       s.tenant_id, s.driver_id, s.id AS shipment_id, s.tracking_number,
       u.full_name AS driver_name,
       GREATEST(sm.last_sync_at, s.status_changed_at, s.created_at)::timestamptz AS last_contact,
       floor(extract(epoch FROM GREATEST(sm.last_sync_at, s.status_changed_at, s.created_at)))::bigint::text AS episode
FROM shipments s
JOIN users u ON u.id = s.driver_id
LEFT JOIN sync_metadata sm ON sm.driver_id = s.driver_id
LEFT JOIN alert_rules r ON r.tenant_id = s.tenant_id
WHERE s.status IN ('in_transit', 'delayed', 'arrived', 'issue')
  AND COALESCE(r.offline_on, true)
  AND GREATEST(sm.last_sync_at, s.status_changed_at, s.created_at) < NOW() - make_interval(mins => COALESCE(r.offline_minutes, 240))
ORDER BY s.driver_id, s.status_changed_at DESC, s.id;

-- name: AcknowledgeStaleETAAlerts :exec
-- tenant: none, the alerts job, across every company; each alert is matched to its own load.
-- A "past ETA" alert is moot once its shipment has a new ETA, is no longer on
-- the road, or is no longer late.
UPDATE alerts a
SET acknowledged_at = NOW(), read_at = COALESCE(a.read_at, NOW())
FROM shipments s
WHERE a.shipment_id = s.id
  AND a.alert_type = 'eta_exceeded'
  AND a.acknowledged_at IS NULL
  AND (s.status NOT IN ('in_transit', 'delayed', 'arrived', 'issue')
       OR s.estimated_delivery IS NULL
       OR s.estimated_delivery > NOW()
       OR a.episode IS DISTINCT FROM floor(extract(epoch FROM s.estimated_delivery))::bigint::text);

-- name: ListOverdueShipments :many
-- Across tenants: the job that raises ETA alerts runs once for the platform.
-- Only loads on the road can be late; one not yet collected is caught by
-- ListPickupOverdue. The episode identifies the ETA the alert is about.
-- Loads already alerted for that ETA are left out, so a backlog of more
-- than a run's worth is worked through, oldest first, over the next runs.
-- How late counts is the company's rule (alert_rules.late_minutes).
SELECT s.id, s.tenant_id, s.tracking_number, s.driver_id, s.estimated_delivery,
       floor(extract(epoch FROM s.estimated_delivery))::bigint::text AS episode
FROM shipments s
LEFT JOIN alert_rules r ON r.tenant_id = s.tenant_id
WHERE s.status IN ('in_transit', 'delayed', 'arrived', 'issue')
  AND COALESCE(r.late_on, true)
  AND s.estimated_delivery IS NOT NULL
  AND s.estimated_delivery < NOW() - make_interval(mins => COALESCE(r.late_minutes, 0))
  AND NOT EXISTS (
      SELECT 1 FROM alerts a
      WHERE a.tenant_id = s.tenant_id AND a.alert_type = 'eta_exceeded' AND a.shipment_id = s.id
        AND a.episode = floor(extract(epoch FROM s.estimated_delivery))::bigint::text)
ORDER BY s.estimated_delivery, s.id
LIMIT 1000;

-- name: AcknowledgeStalePickupAlerts :exec
-- tenant: none, the alerts job, across every company; each alert is matched to its own load.
-- Likewise a "not collected" alert once the load has left or been rescheduled.
UPDATE alerts a
SET acknowledged_at = NOW(), read_at = COALESCE(a.read_at, NOW())
FROM shipments s
WHERE a.shipment_id = s.id
  AND a.alert_type = 'pickup_overdue'
  AND a.acknowledged_at IS NULL
  AND (s.status NOT IN ('pending', 'assigned')
       OR s.planned_pickup_at IS NULL
       OR a.episode IS DISTINCT FROM floor(extract(epoch FROM s.planned_pickup_at))::bigint::text);

-- name: ListPickupOverdue :many
-- Loads still waiting to be collected well after their planned pickup, not
-- yet alerted for that pickup time, oldest first.
SELECT s.id, s.tenant_id, s.tracking_number, s.driver_id, s.status, s.planned_pickup_at,
       floor(extract(epoch FROM s.planned_pickup_at))::bigint::text AS episode
FROM shipments s
WHERE s.status IN ('pending', 'assigned')
  AND s.planned_pickup_at IS NOT NULL
  AND s.planned_pickup_at < sqlc.arg(due_before)
  AND NOT EXISTS (
      SELECT 1 FROM alerts a
      WHERE a.tenant_id = s.tenant_id AND a.alert_type = 'pickup_overdue' AND a.shipment_id = s.id
        AND a.episode = floor(extract(epoch FROM s.planned_pickup_at))::bigint::text)
ORDER BY s.planned_pickup_at, s.id
LIMIT 1000;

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

-- name: AcknowledgeMovedStops :exec
-- tenant: none, the alerts job, across every company; each alert is matched to its own load.
-- A truck that has moved on is no longer on a long stop.
UPDATE alerts
SET acknowledged_at = NOW(), read_at = COALESCE(read_at, NOW())
WHERE alert_type = 'long_stop' AND acknowledged_at IS NULL
  AND NOT (shipment_id = ANY(sqlc.arg(still_stopped)::uuid[]));

-- name: ListRecordingStopped :many
-- tenant: none, the alerts job, across every company; each phone is matched to its own driver's loads.
-- Loads on the road whose driver's phone, the one that synced last, has said
-- for ten minutes that its app isn't recording the trip, though the driver
-- shares their location. The first of each driver's loads stands for them
-- all. It isn't recording since it stopped, or since the load left; that is
-- the episode.
SELECT DISTINCT ON (s.driver_id)
       s.id, s.tenant_id, s.tracking_number, s.driver_id, u.full_name AS driver_name,
       GREATEST(d.recording_stopped_at, s.picked_up_at)::timestamptz AS stopped_at,
       COALESCE(d.location_permission, '')::text AS location_permission,
       floor(extract(epoch FROM GREATEST(d.recording_stopped_at, s.picked_up_at)))::bigint::text AS episode
FROM shipments s
JOIN users u ON u.id = s.driver_id AND u.tenant_id = s.tenant_id
JOIN LATERAL (
    SELECT * FROM driver_devices dd
    WHERE dd.driver_id = s.driver_id AND dd.tenant_id = s.tenant_id
    ORDER BY dd.last_sync_at DESC LIMIT 1
) d ON true
WHERE s.status IN ('in_transit', 'delayed')
  AND s.picked_up_at < NOW() - INTERVAL '10 minutes'
  AND NOT d.recording AND NOT d.tracking_paused
  AND d.recording_stopped_at < NOW() - INTERVAL '10 minutes'
ORDER BY s.driver_id, s.picked_up_at, s.id;

-- name: AcknowledgeRecordingAgain :exec
-- tenant: none, the alerts job, across every company; each alert is matched to its own load.
-- A phone recording again, or a load no longer on the road.
UPDATE alerts
SET acknowledged_at = NOW(), read_at = COALESCE(read_at, NOW())
WHERE alert_type = 'recording_stopped' AND acknowledged_at IS NULL
  AND NOT (shipment_id = ANY(sqlc.arg(still_stopped)::uuid[]));
