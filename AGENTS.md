# AGENTS.md

Sentinel is an uptime-monitoring service: a NestJS REST API and a Go worker share one PostgreSQL 17 database, and a React SPA presents the data. The repository targets local development only; there is no production deployment configuration.

## Layout

```text
sentinel-project/
├── sentinel-api/      # NestJS + Prisma (Bun tooling): REST API, owns schema migrations and seeding
├── sentinel-worker/   # Go: sole polling engine, writes check results and alerts
├── frontend/          # React 19 + Vite SPA (Vitest tests)
├── seed/              # demo-monitors.json, status-monitors.json (read by the API seed and the worker)
├── compose.yaml       # local stack: db, api, worker, frontend
└── Makefile           # entry point for every development task
```

There is no root package manager; each app keeps its own dependencies.

## Commands

From the repository root (`make help` lists every target):

```bash
make dev-backend    # terminal 1: db + migrations + seed, worker container in background, API with hot reload on :8000
make dev-frontend   # terminal 2: Vite with hot reload on :5173, proxies /api to :8000
make up             # whole stack in Docker, in the background (make logs / make down)
make db             # PostgreSQL only, on :5432
make install        # dependencies for API, frontend and worker + Prisma client
make lint           # frontend ESLint + tsc, API tsc --noEmit, worker go vet
make test           # API Jest, frontend Vitest, worker go test
make test-e2e       # API end-to-end suite against the disposable sentinel_tests_db
make clean          # down -v (DELETES the local database volume) + remove dist/coverage
```

Package-level commands, when a single app is enough:

```bash
# sentinel-api/
bun run start:dev | build | test | test:e2e
bunx prisma generate | migrate deploy | migrate dev --name <change>

# frontend/
bun run dev | build | lint | typecheck | test

# sentinel-worker/
go build ./cmd/worker/ && go test -count=1 ./...
```

## Environment

- `make dev-backend`, `make up` and `make test-e2e` need no dotenv file: development values live in the `Makefile` (`DEV_ENV`) and `compose.yaml`, test values in `sentinel-api/test/e2e.env`.
- The root `.env.example` lists optional overrides for `compose.yaml`.
- Only when running `bun run start:dev` directly, copy `sentinel-api/env.template` to `sentinel-api/.env`.
- Local demo account (seeded): `demo@sentinel.dev` / `DemoPassword123!`, used by the "Try the demo" button.

## Tests

- Unit tests run without a database: `make test`.
- E2E: always use `make test-e2e`. It drops and recreates `sentinel_tests_db`, applies the migrations, seeds, and runs the suite with `sentinel-api/test/e2e.env`, the single source of test configuration that CI also loads.
- Prisma loads `sentinel-api/.env` on its own (Nest ignores dotenv under `NODE_ENV=test`), so a bare `bun run test:e2e` could reach the development database. A Jest `globalSetup` guard (`sentinel-api/test/e2e-database-guard.ts`) refuses any `DATABASE_URL` whose database name does not contain `test`.
- The frontend date-label test depends on locale; `make test` runs Vitest with `LANG=C.UTF-8`.

## Architecture

- **Worker is the only checker.** Every ~2 s it loads `Active` monitors that are due by `frequency` (seconds), runs the checker, inserts a `check_result` row, updates `monitor.last_state`/`last_checked_at`, and inserts an `alert` only on state transitions (healthy→unhealthy = `down`, unhealthy→healthy = `recovery`). If the worker is not running, nothing is checked. The API is REST-only.
- **Checker strategy + registry** in `sentinel-worker/internal/checker/`: `Checker` interface (`checker.go`), HTTP implementation with SSRF protection (`http.go`, `ssrf.go`), type-name registry (`registry.go`) wired in `cmd/worker/main.go`. New check types are added in Go only.
- **One schema.** The API owns it through Prisma (`sentinel-api/prisma/schema.prisma`, migrations in `prisma/migrations/`); the worker uses pgx and never migrates. Schema changes are new Prisma migrations, never manual SQL.
- **Demo account** is limited (3 monitors, 60 s minimum interval) and reset by the worker every 60 minutes from `seed/demo-monitors.json`.

## Gotchas

- `sentinel-worker/Dockerfile` builds with `golang:1.26.10-alpine` (then `alpine:3.20`, `CGO_ENABLED=0`); keep the tag in step with the `go` line in `go.mod`.
- `sentinel-api/tsconfig.build.json` keeps `tsBuildInfoFile` inside `dist/`; moving it elsewhere makes `start:dev` fail with "Cannot find module dist/main" after Nest deletes `dist`.
- `sentinel-api/Dockerfile` sets `NODE_ENV=production`, so the Docker API (`make up`) uses production-mode CORS and dotenv handling; the host-run API (`make dev-backend`) does not.
