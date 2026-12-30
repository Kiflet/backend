-- The views that people save of the list of loads.

-- name: ListSavedFilters :many
-- order: no two of a person's views have the same name.
SELECT * FROM saved_filters
WHERE tenant_id = $1 AND user_id = $2
ORDER BY name;

-- name: SaveFilter :one
-- Saving under an existing name replaces that view.
INSERT INTO saved_filters (tenant_id, user_id, name, query)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, name) DO UPDATE SET query = EXCLUDED.query, created_at = NOW()
RETURNING *;

-- name: DeleteSavedFilter :execrows
DELETE FROM saved_filters WHERE id = $1 AND tenant_id = $2 AND user_id = $3;
