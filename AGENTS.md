# AGENTS.md

Sentinel is an uptime-monitoring service: a Go REST API and a Go worker (one Go module in `backend/`) share one PostgreSQL 17 database, and a React SPA presents the data. The repository targets local development only; there is no production deployment configuration.

## Layout

```text
sentinel-project/
├── backend/           # Go module: cmd/api (REST API, migrations, seed), cmd/worker (sole polling engine)
├── frontend/          # React 19 + Vite SPA (Vitest tests)
├── seed/              # demo-monitors.json, status-monitors.json (read by the API seed and the worker)
├── compose.yaml       # local stack: db, api, worker, frontend
└── Makefile           # entry point for every development task
```

There is no root package manager; each app keeps its own dependencies.

## Commands

From the repository root (`make help` lists every target):

```bash
make dev-backend    # terminal 1: db + migrations + seed, worker container in background, Go API on :8000 (no hot reload: re-run after changes)
make dev-frontend   # terminal 2: Vite with hot reload on :5173, proxies /api to :8000
make up             # whole stack in Docker, in the background (make logs / make down)
make db             # PostgreSQL only, on :5432
make install        # frontend bun install + backend go mod download
make lint           # frontend ESLint + tsc, backend gofmt check + go vet (with and without -tags e2e)
make test           # frontend Vitest, backend go test
make test-e2e       # backend e2e + database integration tests against the disposable sentinel_tests_db
make sqlc           # regenerate backend/internal/store from the SQL (needs a C compiler)
make clean          # down -v (DELETES the local database volume) + remove dist/coverage/binaries
```

Package-level commands, when a single app is enough:

```bash
# backend/
go run ./cmd/api [serve] | migrate | seed    # needs DATABASE_URL (and the API settings below)
go build ./cmd/api/ ./cmd/worker/ && go test -count=1 ./...

# frontend/
bun run dev | build | lint | typecheck | test
```

## Environment

- `make dev-backend`, `make up` and `make test-e2e` need no dotenv file: development values live in the `Makefile` (`DEV_ENV`) and `compose.yaml`, test values in `backend/e2e.env`.
- The Go binaries read only the process environment (no dotenv loading). API settings: `DATABASE_URL`, `PORT`, `APP_ENV`, `SECRET_KEY`, `ACCESS_TOKEN_EXPIRE_MINUTES`, `CORS_ORIGINS`, `DEMO_*`, `STATUS_*`, `MIN_MONITOR_FREQUENCY_SECONDS`, `MAX_MONITORS_PER_USER`, `THROTTLE_DEFAULT_*` (see `backend/internal/api/config/config.go` and `backend/internal/seed`).
- The root `.env.example` lists optional overrides for `compose.yaml`.
- Local demo account (seeded): `demo@sentinel.dev` / `DemoPassword123!`, used by the "Try the demo" button.

## Tests

- Unit tests run without a database: `make test`.
- E2E: always use `make test-e2e`. It drops and recreates `sentinel_tests_db`, runs `api migrate` and `api seed`, then `go test -tags e2e -count=1 -p 1 ./...` with `backend/e2e.env`, the single source of test configuration that CI also loads. That file also sets `TEST_DATABASE_URL`, which enables the migration and worker retention integration tests.
- E2E tests (`//go:build e2e`) refuse any `DATABASE_URL` whose database name does not contain `test`; the Makefile additionally requires `sentinel_tests_db`.
- The frontend date-label test depends on locale; `make test` runs Vitest with `LANG=C.UTF-8`.

## Architecture

- **Worker is the only checker.** Every ~2 s it loads `Active` monitors that are due by `frequency` (seconds), runs the checker, inserts a `check_result` row, updates `monitor.last_state`/`last_checked_at`, and inserts an `alert` only on state transitions (healthy→unhealthy = `down`, unhealthy→healthy = `recovery`). If the worker is not running, nothing is checked. The API is REST-only.
- **Checker strategy + registry** in `backend/internal/checker/`: `Checker` interface (`checker.go`), HTTP implementation with SSRF protection (`http.go`, `ssrf.go`), type-name registry (`registry.go`) wired in `cmd/worker/main.go`. New check types are added in Go only.
- **API** (`backend/internal/api/`): standard library `net/http` router, no framework; it keeps the HTTP contract of the former NestJS API (routes, JSON shapes, error bodies) that the frontend relies on.
- **One schema.** Owned by `backend/internal/database`: embedded goose migrations in `migrations/` (applied by `api migrate`, also run by the API container on start) and SQL queries in `queries/` compiled by sqlc into `backend/internal/store` (pgx/v5). The worker uses pgx and never migrates. Schema changes are new goose migration files plus `make sqlc`, never manual SQL against a database.
- **Demo account** is limited (3 monitors, 60 s minimum interval) and reset by the worker every 60 minutes from `seed/demo-monitors.json`.

## Gotchas

- `backend/Dockerfile` builds both binaries with `golang:1.26.12-alpine` (then `alpine:3.20`, `CGO_ENABLED=0`, targets `api` and `worker`); keep the tag in step with the `go` line in `go.mod`.
- The `api` image sets `APP_ENV=production` (explicit `CORS_ORIGINS` and a non-placeholder `SECRET_KEY` required), so the Docker API (`make up`) uses production-mode CORS; the host-run API (`make dev-backend`) does not.
- A local database created by the former Prisma migrations is incompatible with the goose baseline: reset it with `make clean` (deletes the volume) before `make dev-backend` or `make up`.
- E2E packages share and truncate one database: always run them with `-p 1` (the Makefile and CI do).
- `internal/store` is generated: edit `internal/database/queries/*.sql` or the migrations, then `make sqlc`; CI fails on `sqlc diff`.

## History

- The API was a NestJS + Prisma + Bun app in `sentinel-api/` until the Go migration (`odd/tasks/go-api-migration.md`); the old Prisma migrations were replaced by the goose baseline.
