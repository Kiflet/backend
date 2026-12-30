-- What each company is alerted about on the road, and when. One that never changed its
-- rules has no row (domain.DefaultRules).

-- name: GetAlertRules :one
SELECT * FROM alert_rules WHERE tenant_id = $1;

-- name: UpsertAlertRules :exec
INSERT INTO alert_rules (tenant_id, problems_on, late_on, late_minutes, offline_on, offline_minutes,
                         stop_on, stop_minutes, route_on, route_km, updated_by)
VALUES (sqlc.arg(tenant_id), sqlc.arg(problems_on), sqlc.arg(late_on), sqlc.arg(late_minutes), sqlc.arg(offline_on),
        sqlc.arg(offline_minutes), sqlc.arg(stop_on), sqlc.arg(stop_minutes), sqlc.arg(route_on), sqlc.arg(route_km),
        sqlc.arg(updated_by))
ON CONFLICT (tenant_id) DO UPDATE
SET problems_on = EXCLUDED.problems_on, late_on = EXCLUDED.late_on, late_minutes = EXCLUDED.late_minutes,
    offline_on = EXCLUDED.offline_on, offline_minutes = EXCLUDED.offline_minutes,
    stop_on = EXCLUDED.stop_on, stop_minutes = EXCLUDED.stop_minutes,
    route_on = EXCLUDED.route_on, route_km = EXCLUDED.route_km,
    updated_by = EXCLUDED.updated_by, updated_at = NOW();
