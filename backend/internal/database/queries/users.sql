-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = $1;

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = $1;

-- name: CreateUser :one
INSERT INTO users (
    name, last_name, username, email, password, phonenumber,
    created_at, updated_at, status, is_active, is_demo
) VALUES (
    $1, $2, $3, $4, $5, $6,
    (now() AT TIME ZONE 'utc'), (now() AT TIME ZONE 'utc'), 'Active', TRUE, FALSE
)
RETURNING *;

-- name: UpsertDemoUser :one
INSERT INTO users (
    name, last_name, username, email, password,
    created_at, updated_at, status, is_active, is_demo
) VALUES (
    'Demo', 'User', sqlc.arg(email), sqlc.arg(email), sqlc.arg(password),
    (now() AT TIME ZONE 'utc'), (now() AT TIME ZONE 'utc'), 'Active', TRUE, TRUE
)
ON CONFLICT (email) DO UPDATE SET password = EXCLUDED.password, is_demo = TRUE
RETURNING id;

-- name: CreateStatusOwner :one
INSERT INTO users (
    name, last_name, username, email, password,
    created_at, updated_at, status, is_active, is_demo
) VALUES (
    'Public Status', 'Owner', sqlc.arg(email), sqlc.arg(email), sqlc.arg(password),
    (now() AT TIME ZONE 'utc'), (now() AT TIME ZONE 'utc'), 'Active', FALSE, FALSE
)
RETURNING id;
