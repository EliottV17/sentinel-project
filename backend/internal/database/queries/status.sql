-- name: ListPublicStatus :many
SELECT
    m.name,
    m.last_state,
    (CASE
        WHEN checks.total_checks = 0 THEN NULL
        ELSE checks.healthy_checks::float8 * 100 / checks.total_checks
    END)::float8 AS uptime_percentage,
    m.last_checked_at,
    checks.total_checks::bigint AS total_checks,
    checks.healthy_checks::bigint AS healthy_checks,
    (boundaries.window_end - sqlc.arg(window_hours)::float8 * INTERVAL '1 hour')::timestamptz AS window_start,
    boundaries.window_end::timestamptz AS window_end,
    checks.first_check_at::timestamp AS first_check_at,
    checks.last_check_at::timestamp AS last_check_at
FROM monitor AS m
INNER JOIN users AS u ON u.id = m.user_id
CROSS JOIN (SELECT now() AS window_end) AS boundaries
CROSS JOIN LATERAL (
    SELECT
        count(*) AS total_checks,
        count(*) FILTER (WHERE cr.state = 'healthy') AS healthy_checks,
        min(cr.created_at) AS first_check_at,
        max(cr.created_at) AS last_check_at
    FROM check_result AS cr
    WHERE cr.monitor_id = m.id
      AND cr.created_at >= boundaries.window_end - sqlc.arg(window_hours)::float8 * INTERVAL '1 hour'
      AND cr.created_at <= boundaries.window_end
) AS checks
WHERE m.state = 'Active'
  AND m.is_public = TRUE
  AND u.is_demo = FALSE
ORDER BY m.name ASC, m.id ASC;
