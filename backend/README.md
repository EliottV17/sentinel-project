# Sentinel backend (Go API + worker)

One Go module (`github.com/EliottV17/sentinel-project/backend`) with two binaries that share one PostgreSQL 17 schema:

- **`cmd/api`** — the REST API (standard library `net/http`, pgx v5 + sqlc, goose migrations, argon2id passwords, HS256 JWT). It also applies migrations and seeds the database.
- **`cmd/worker`** — the independent poller and sole checking engine: the only component that runs checks and honors `monitor.frequency`. No message queue or service coupling.

```text
sentinel-project/
├── backend/           # This module: cmd/api, cmd/worker, shared internal packages
├── frontend/          # React + Vite SPA (login, monitors dashboard, public status page)
└── seed/              # Demo and public-status monitor manifests
```

## API

```bash
api            # serve the HTTP API (same as `api serve`) on PORT until SIGINT/SIGTERM
api serve
api migrate    # apply pending goose migrations (needs only DATABASE_URL)
api seed       # reconcile the public status monitors, then seed the demo account and its monitors
```

Routes live under `/api/v1` plus `GET /`; they keep the HTTP contract of the former NestJS API (JSON shapes, status codes, error bodies `{"statusCode","message","error"}`, rate limits, CORS) that the frontend relies on:

- `GET /` — service banner (used by the container healthcheck); `GET /api/v1/health` — database health.
- `POST /api/v1/auth/login` (JSON or `x-www-form-urlencoded`, email or username), `POST /api/v1/auth/demo-login`.
- `POST /api/v1/users` (registration), `GET /api/v1/users/me`.
- `POST|GET /api/v1/monitors`, `PATCH|DELETE /api/v1/monitors/{id}`, `GET /api/v1/monitors/{id}/history?limit=50`, `GET /api/v1/monitors/{id}/alerts?limit=20`.
- `GET /api/v1/public/status` — anonymous, cached (see [Public status API](#public-status-api)).

### Configuration

The binaries read only the process environment (no dotenv file). `make dev-backend`, `compose.yaml` and `e2e.env` provide complete sets.

| Variable | Default | Notes |
|---|---|---|
| `DATABASE_URL` | — (required) | `postgres://` or `postgresql://` URL |
| `PORT` | `8000` | |
| `APP_ENV` | unset | `production` (set in the API image) requires an explicit `SECRET_KEY` that is not a placeholder and explicit HTTP(S) `CORS_ORIGINS` |
| `SECRET_KEY` | `default-secret-key` outside production | JWT HS256 signing key |
| `ACCESS_TOKEN_EXPIRE_MINUTES` / `DEMO_ACCESS_TOKEN_EXPIRE_MINUTES` | `30` / `15` | |
| `CORS_ORIGINS` | any origin outside production | comma-separated |
| `DEMO_USER_EMAIL`, `DEMO_USER_PASSWORD` | — | demo account created by `api seed` |
| `DEMO_MAX_MONITORS`, `DEMO_MIN_FREQUENCY_SECONDS` | `3`, `60` | demo limits |
| `MIN_MONITOR_FREQUENCY_SECONDS`, `MAX_MONITORS_PER_USER` | `60`, `10` | ordinary account limits |
| `DEMO_MONITORS_MANIFEST_PATH`, `STATUS_MONITORS_MANIFEST_PATH` | `../seed/demo-monitors.json`, `../seed/status-monitors.json` | relative to the working directory |
| `STATUS_OWNER_EMAIL` | unset | owner of the published status monitors; unset hides every public monitor |
| `STATUS_UPTIME_WINDOW_HOURS`, `STATUS_CACHE_TTL_SECONDS` | `24`, `30` | public status window and cache |
| `THROTTLE_DEFAULT_TTL` (ms), `THROTTLE_DEFAULT_LIMIT` | `60000`, `100` | default per-IP rate limit |

## Schema: goose + sqlc

`internal/database` owns the schema: embedded goose migrations in `migrations/` (applied by `api migrate`, under an advisory lock so concurrent API containers are safe) and SQL queries in `queries/` compiled by [sqlc](https://sqlc.dev) into `internal/store` (pgx/v5). To change the schema, add a goose migration, update the queries, and run `make sqlc` (needs a C compiler); CI fails if `sqlc diff` reports generated code out of date. The worker uses pgx directly and never migrates.

The baseline migration replaced the former Prisma migrations: a local database created by Prisma must be reset with `make clean` (deletes the database volume).

## Worker: how it works

Every 2 seconds the worker loop queries `monitor` for rows where `state = 'Active'` and `last_checked_at + frequency` has passed, then for each due monitor it:

1. Runs the registered checker (`check_type`) against `monitor.target`.
2. Runs the network probe before opening a database transaction.
3. Atomically inserts the raw probe state in `check_result` and updates `monitor.last_state`, `last_checked_at`, and `consecutive_failures` in one `pgx.Tx`.
4. Inserts an `alert` row only for confirmed thresholded transitions (`healthy → unhealthy` = "down", `unhealthy → healthy` = "recovery").

This is the only checking engine; the API performs no checks. Alerts fire only on state transitions.

Without `DATABASE_URL`, the worker defaults to `postgres://postgres:postgres@127.0.0.1:5432/sentinel_db`. `WORKER_CONCURRENCY` controls concurrent monitor checks (default `100`, maximum `500`); `WORKER_FAILURE_THRESHOLD` controls consecutive failures before a down alert (default `3`, maximum `100`). Transient failures below the threshold do not alert; a confirmed recovery emits one recovery alert. The worker also resets the demo account every `DEMO_RESET_INTERVAL_MINUTES` (default `60`) from `DEMO_MONITORS_MANIFEST_PATH` and applies hourly retention.

## Project layout

```text
cmd/api/                  # API entrypoint: serve, migrate, seed
cmd/worker/               # worker entrypoint: config, pgx pool, checker registration, loop
internal/api/             # HTTP handlers, router, middleware (JWT, CORS, rate limits), validation
internal/api/config/      # API settings from the environment
internal/auth/            # argon2id password hashing, JWT
internal/database/        # goose migrations, sqlc queries, Migrate
internal/store/           # sqlc-generated code (do not edit)
internal/seed/            # demo account and public status seeding
internal/target/          # monitor target validation (API early guard)
internal/checker/         # Checker interface, registry, HTTP checker with SSRF protection
internal/config/          # worker settings
internal/db/, models/     # worker pgx pool and monitor struct
internal/worker/          # poll loop, check/persist logic, demo reset, retention
internal/health/          # worker heartbeat health command
```

## Build, run and test

From `backend/` (the root `Makefile` wraps these):

```bash
go build ./cmd/api/ ./cmd/worker/
go test -count=1 ./...                               # unit tests, no database
DATABASE_URL=postgres://postgres:postgres@127.0.0.1:5432/sentinel_db go run ./cmd/api migrate
```

Integration tests: `make test-e2e` recreates the disposable `sentinel_tests_db`, runs `api migrate` and `api seed`, then `go test -tags e2e -count=1 -p 1 ./...` with `e2e.env` (also loaded by CI). The e2e tests refuse a `DATABASE_URL` whose database name does not contain `test`; `TEST_DATABASE_URL` enables the migration and retention integration tests. Run e2e packages one at a time (`-p 1`): they share and truncate one database.

## Docker

`Dockerfile` has one builder and two final stages:

- `api`: `APP_ENV=production`, `PORT=8000`, non-root user. `docker-entrypoint.sh` runs `api migrate` and `api seed`, then `exec`s the command (default `api serve`); a failing step stops the container. `sh docker-entrypoint_test.sh` checks that order with a stub binary.
- `worker` (the default/last stage): non-root, entrypoint `/worker`.

```bash
make up                                                   # whole stack (compose.yaml)
docker build --target api -t sentinel/api ./backend       # from the repository root
docker build --target worker -t sentinel/worker ./backend
```

## Public status API

`GET /api/v1/public/status` is anonymous and explicitly public. It returns active, published monitors owned by non-demo users, ordered by name. The response remains a flat array and contains exactly these five top-level fields:

| Field | Meaning |
|---|---|
| `name` | Published monitor name |
| `last_state` | Current monitor state (`healthy`, `unhealthy`, or `null`) |
| `uptime_percentage` | Legacy field name retained for compatibility: healthy checks divided by checks in the configured window, from 0 to 100; `null` when there are no samples |
| `last_checked_at` | Current monitor check timestamp, independent of the sample window; `null` if the monitor has never been checked |
| `check_summary` | Safe sampling context from the same aggregation and time snapshot as the ratio |

`check_summary` has exactly these fields: `window_hours` (configured window), `total_checks`, `healthy_checks`, `window_start`, `window_end`, `first_check_at`, and `last_check_at`. `window_start` and `window_end` describe the rolling configured window at query time; `first_check_at` and `last_check_at` are the oldest and newest included sample timestamps and are `null` when the window has no samples. Counts are JSON numbers. The cached response preserves this original snapshot until the cache refreshes. The public contract omits monitor IDs, target URLs, owners, check configuration, and frequency.

The ratio and sampling metadata are aggregated together in one SQL query over `STATUS_UPTIME_WINDOW_HOURS` (default `24`). Checks older than the window and future-dated checks are excluded. Frontends must use the returned `window_hours`; they must not assume the default. `last_state` and `last_checked_at` come directly from the monitor row, so the response retains the actual latest worker state and check time even when that check is outside the uptime window or no history rows are present. The API uses an in-process cache controlled by `STATUS_CACHE_TTL_SECONDS` (default `30`); each value must be positive and finite. Each process has its own cache. The default per-IP rate limit (100 requests per minute) applies; the endpoint does not relax or override it.

Publication is controlled only by the status seed (`api seed`). After each successful seed, `is_public` is true exactly for monitors owned by the current `STATUS_OWNER_EMAIL` whose non-null `seed_key` appears in the current status manifest. Omitted keys, prior owners, and null keys are made private; an empty manifest hides every published monitor. If no status owner is configured, the seed hides every published monitor without requiring a status manifest. Reconciliation is atomic with owner creation and monitor upserts, logs the actual number hidden (including zero), and never deletes owners, monitors, check history, or alerts. Monitor create/update request bodies do not accept `is_public`, and demo-owned monitors are excluded even if publication is misconfigured.

### Frontend classification

The single classifier lives in `frontend/src/features/status/status.ts`; the API returns facts and does not duplicate this presentation logic. Both service badges and the overall summary use that classifier. The overall summary uses the worst service severity in this order: **Down > Degraded > No data > Operational**. An empty list is presented separately as no configured public services, never as an all-operational result.

| Condition (in precedence order) | Public label |
|---|---|
| Missing/invalid/future check time, missing/unknown state, or check older than configured staleness | No data |
| Fresh `unhealthy` state | Down (the ratio is irrelevant) |
| Fresh `healthy` state with no valid samples | No data |
| Fresh `healthy` state with ratio below degradation threshold | Degraded |
| Fresh `healthy` state with ratio at or above degradation threshold | Operational |

Staleness uses `VITE_STATUS_STALE_AFTER_MINUTES` (default `5`); degradation uses `VITE_STATUS_DEGRADED_THRESHOLD_PERCENT` (default `99`). Both are frontend build-time settings, parsed and validated by the classifier with safe defaults when values are invalid. For a local Vite run, set those `VITE_` variables in the frontend process environment. For the Compose build, set the root-level `STATUS_STALE_AFTER_MINUTES` and `STATUS_DEGRADED_THRESHOLD_PERCENT`; Compose maps them to Docker build arguments and the final SPA. Example values (not secrets):

```dotenv
STATUS_STALE_AFTER_MINUTES=5
STATUS_DEGRADED_THRESHOLD_PERCENT=99
```

Changing these values for a Compose deployment requires rebuilding the frontend image; they are not API runtime settings. The frontend presents `uptime_percentage` as **Healthy checks**, shows the configured window, sample count, and observed sample coverage when metadata is available, and displays a dash for zero samples. Legacy payloads with only the original four fields remain supported; the frontend labels their period unavailable rather than assuming a duration. Classification thresholds and precedence are unchanged.
