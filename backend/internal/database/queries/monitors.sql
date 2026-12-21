-- name: CountMonitorsByUser :one
SELECT count(*) FROM monitor WHERE user_id = $1;

-- name: CreateMonitor :one
INSERT INTO monitor (
    name, target, frequency, state, check_type, check_config,
    consecutive_failures, created_at, user_id
) VALUES (
    $1, $2, $3, 'Active', $4, $5,
    0, (now() AT TIME ZONE 'utc'), $6
)
RETURNING *;

-- name: ListMonitorsByUser :many
SELECT * FROM monitor WHERE user_id = $1 ORDER BY id;

-- name: GetMonitor :one
SELECT * FROM monitor WHERE id = $1;

-- name: GetMonitorForUser :one
SELECT * FROM monitor WHERE id = $1 AND user_id = $2;

-- name: UpdateMonitor :one
UPDATE monitor SET
    name = coalesce(sqlc.narg(name), name),
    target = coalesce(sqlc.narg(target), target),
    check_type = coalesce(sqlc.narg(check_type), check_type),
    check_config = coalesce(sqlc.narg(check_config)::json, check_config),
    frequency = coalesce(sqlc.narg(frequency), frequency)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteMonitor :exec
DELETE FROM monitor WHERE id = $1;

-- name: ListCheckResults :many
SELECT * FROM check_result WHERE monitor_id = $1 ORDER BY created_at DESC LIMIT $2;

-- name: ListAlerts :many
SELECT * FROM alert WHERE monitor_id = $1 ORDER BY created_at DESC LIMIT $2;

-- name: UpsertSeedMonitor :exec
INSERT INTO monitor (
    name, target, frequency, state, check_type, check_config,
    consecutive_failures, is_public, seed_key, user_id, created_at
) VALUES (
    sqlc.arg(name), sqlc.arg(target), sqlc.arg(frequency), 'Active', sqlc.arg(check_type), sqlc.arg(check_config),
    0, sqlc.arg(is_public), sqlc.arg(seed_key), sqlc.arg(user_id), (now() AT TIME ZONE 'utc')
)
ON CONFLICT (user_id, seed_key) DO UPDATE SET
    name = EXCLUDED.name,
    target = EXCLUDED.target,
    frequency = EXCLUDED.frequency,
    state = EXCLUDED.state,
    check_type = EXCLUDED.check_type,
    check_config = EXCLUDED.check_config,
    consecutive_failures = EXCLUDED.consecutive_failures,
    is_public = EXCLUDED.is_public;

-- name: HideAllPublicMonitors :execrows
UPDATE monitor SET is_public = FALSE WHERE is_public;

-- name: HidePublicMonitorsOutsideManifest :execrows
UPDATE monitor SET is_public = FALSE
WHERE is_public
  AND (user_id <> sqlc.arg(owner_id)
       OR seed_key IS NULL
       OR NOT (seed_key = ANY (sqlc.arg(seed_keys)::text[])));
