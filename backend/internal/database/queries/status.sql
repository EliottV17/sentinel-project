-- name: ListPublicStatus :many
-- ListPublicStatus returns the public, active, non-demo monitors with their check counts in
-- the uptime window. Timestamp columns are TIMESTAMP holding UTC wall time, so the window is
-- computed from `now() AT TIME ZONE 'utc'` and never depends on the session TimeZone.
-- first/last check times come from LEFT JOINed check_result rows so sqlc generates nullable
-- fields (NULL when the window has no checks); the caller derives uptime_percentage from the
-- counts (NULL when total_checks is 0).
SELECT
    m.name,
    m.last_state,
    m.last_checked_at,
    checks.total_checks::bigint AS total_checks,
    checks.healthy_checks::bigint AS healthy_checks,
    boundaries.window_start::timestamp AS window_start,
    boundaries.window_end::timestamp AS window_end,
    first_check.created_at AS first_check_at,
    last_check.created_at AS last_check_at
FROM monitor AS m
INNER JOIN users AS u ON u.id = m.user_id
CROSS JOIN (
    SELECT
        (now() AT TIME ZONE 'utc') - sqlc.arg(window_hours)::float8 * INTERVAL '1 hour' AS window_start,
        (now() AT TIME ZONE 'utc') AS window_end
) AS boundaries
CROSS JOIN LATERAL (
    SELECT
        count(*) AS total_checks,
        count(*) FILTER (WHERE cr.state = 'healthy') AS healthy_checks
    FROM check_result AS cr
    WHERE cr.monitor_id = m.id
      AND cr.created_at >= boundaries.window_start
      AND cr.created_at <= boundaries.window_end
) AS checks
LEFT JOIN check_result AS first_check ON first_check.id = (
    SELECT cr.id FROM check_result AS cr
    WHERE cr.monitor_id = m.id
      AND cr.created_at >= boundaries.window_start
      AND cr.created_at <= boundaries.window_end
    ORDER BY cr.created_at ASC, cr.id ASC
    LIMIT 1
)
LEFT JOIN check_result AS last_check ON last_check.id = (
    SELECT cr.id FROM check_result AS cr
    WHERE cr.monitor_id = m.id
      AND cr.created_at >= boundaries.window_start
      AND cr.created_at <= boundaries.window_end
    ORDER BY cr.created_at DESC, cr.id DESC
    LIMIT 1
)
WHERE m.state = 'Active'
  AND m.is_public = TRUE
  AND u.is_demo = FALSE
ORDER BY m.name ASC, m.id ASC;
