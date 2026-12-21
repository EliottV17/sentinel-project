# Sentinel — uptime monitoring and public status

Sentinel is an uptime-monitoring service for HTTP and HTTPS endpoints. Authenticated users manage monitors and inspect check history; a separate Go worker performs checks and records state transitions in PostgreSQL. The React dashboard presents monitoring data, while an optional public status page exposes a deliberately limited view. The monorepo contains a Go module with the REST API and the worker, a React/Vite frontend, and one PostgreSQL 17 schema. It uses no message broker.

<!-- TODO: add demo video link -->
<!-- TODO: add demo screenshots -->

## Run locally

Requirements: Git, Docker Engine with the Docker Compose plugin, and `make` (on Windows, use WSL). Host-run development also needs Go 1.26.12 or later (for the API) and Bun 1.4.x (for the frontend). Run `make` to list every target.

```bash
git clone https://github.com/EliottV17/sentinel-project.git
cd sentinel-project
make up        # whole stack in Docker, in the background
make logs      # follow the logs; `make down` stops everything
```

For day-to-day work, use two terminals instead of `make up` (run `make install` once first). The frontend hot-reloads; the Go API does not, so stop and re-run `make dev-backend` after backend changes:

```bash
make dev-backend    # terminal 1: PostgreSQL + worker containers, migrations + seed, Go API on :8000
make dev-frontend   # terminal 2: Vite dev server on :5173 (proxies /api to :8000)
```

Open the dashboard at <http://localhost:5173>. The API listens at <http://localhost:8000>, and the development database publishes port `5432`. Both workflows start the worker. Development monitor manifests in `seed/` include public example HTTP targets, and the worker makes real requests to them. Review `seed/demo-monitors.json` and `seed/status-monitors.json` before enabling checks if that network activity is not wanted. The Compose configuration and defaults are for local development only.

### Demo account (local)

After `make up` (or `make dev-backend` + `make dev-frontend`), select **Try the demo** on the login page to sign in with the seeded demo account. With the `compose.yaml` defaults, manual sign-in uses `demo@sentinel.dev` / `DemoPassword123!`. The demo account is limited to 3 monitors with a 60-second minimum interval, and its account and example monitors are reset every 60 minutes.

## Architecture and data flow

```mermaid
flowchart LR
  Browser[Browser / React dashboard]
  Frontend[React static frontend / Nginx]
  API[Go REST API<br/>JWT auth and CRUD]
  Worker[Go poller<br/>Checker strategy and registry]
  DB[(PostgreSQL 17<br/>shared schema)]
  Targets[Configured HTTP / HTTPS targets]

  Browser -->|localhost:8000| API
  Browser -->|localhost:5173| Frontend
  API -->|pgx + sqlc queries| DB
  Worker -->|pgx: due monitors, results, transitions| DB
  Worker -->|bounded, SSRF-filtered requests| Targets
```

Compose exposes the API, frontend, and database on their local ports; the frontend's Nginx also proxies `/api/` to the API.

| Component | Responsibility | Implementation |
|---|---|---|
| API | Authentication, user/monitor endpoints, health, public status, migrations and seeding | Go 1.26, standard library `net/http`, pgx v5 with sqlc-generated queries, goose migrations, argon2id + HS256 JWT |
| Worker | Poll due monitors, run checks, persist results and transition events | Go 1.26, pgx v5, bounded concurrent work; one registered HTTP checker |
| Frontend | Dashboard, login/demo flow, history and status presentation | React 19, TypeScript 5.9, Vite 7, Tailwind CSS 4, TanStack Query 5, React Router 7; Nginx serves static files |
| Database | Shared users, monitors, checks, and alerts | PostgreSQL 17; one goose baseline schema in `backend/internal/database`, used by the API and the worker |

## Monitoring behavior

### Polling and checker strategy + registry

The Go worker is the only component that performs checks. It polls approximately every two seconds for active monitors that are due, then honors each monitor's configured frequency. A bounded worker pool runs the registered `http` checker. The checker interface and type-name registry implement a Strategy + Registry extension point; HTTP is the only checker currently registered. It supports HTTP and HTTPS on allowed ports (defaults: 80, 443, 8080, and 8443).

The worker is decoupled from the API so polling and network checks continue independently of API request handling and deployments. It reads and writes the shared PostgreSQL schema directly through pgx; the API owns migrations and provides REST access, but does not poll on the worker's behalf. If the worker stops, checks stop.

Every completed check is recorded in `check_result`, and the worker updates the monitor's `last_state` and `last_checked_at`. An `alert` event is recorded only on a state transition: healthy → unhealthy (`down`) or unhealthy → healthy (`recovery`). These are persisted events, not email, SMS, or push notifications.

### Accounts, monitor safety, and public status

- Passwords are hashed with Argon2. Authenticated API routes use JWT bearer tokens; the JWT guard is global and public routes are explicitly marked.
- The checker validates HTTP/HTTPS schemes and allowed ports, resolves and checks all addresses, pins a validated IP for the socket connection, blocks private/local/link-local and other restricted ranges (including metadata and CGNAT ranges), disables proxy use, and revalidates redirects (maximum three). API validation is an early guard; the worker independently enforces target safety. These controls reduce SSRF and DNS-rebinding risk but cannot guarantee every external service is reachable or safe to monitor.
- Default per-IP throttles are 100 requests/minute overall, 5/minute for login and registration, 30/minute for demo login, and 20/minute for monitor mutations. These in-process limits are not distributed coordination. CORS origins are configured explicitly.
- Ordinary accounts default to at most 10 monitors with a 60-second minimum interval. The shared demo is limited to 3 monitors and the same 60-second minimum, cannot publish monitors, and is reset every 60 minutes. Demo JWTs expire after 15 minutes by default.
- The anonymous status web page is `/status`; its API endpoint is `GET /api/v1/public/status`. It lists only active, published, non-demo monitors and remains a flat array with the original `name`, `last_state`, `uptime_percentage` (legacy name), and `last_checked_at` fields plus safe `check_summary` sampling context. It omits target URLs, IDs, and owner data. The healthy-check ratio and sample metadata share the configured SQL window (`STATUS_UPTIME_WINDOW_HOURS`, default 24) and cached query-time snapshot (30 seconds by default); clients use the returned window, not an assumed 24 hours.
- The frontend labels the ratio “Healthy checks,” shows actual sample coverage when supplied, and explicitly marks the period unavailable for legacy payloads. It classifies missing or stale data as “No data”, fresh unhealthy state as “Down”, and fresh healthy state according to the unchanged threshold (99% by default). These are presentation labels, not a monitoring guarantee.

See the [public status contract](./backend/README.md#public-status-api) for response and classification details.

## Data retention

The worker applies hourly retention by default: check results older than 30 days and alerts older than 90 days are deleted in bounded batches.

## Repository map

```text
backend/               Go module: REST API (cmd/api), worker (cmd/worker), goose migrations, sqlc queries
frontend/              React SPA, Vite, Vitest, Nginx configurations
seed/                  Demo and public-status monitor manifests used by seeding
compose.yaml           Local development stack
Makefile               Development tasks (run `make` for the list)
```

The API binary owns schema migrations (`api migrate`) and seed execution (`api seed`). The worker does not create or migrate tables. The frontend and worker do not share a background engine or message broker.

## Development and verification

Use Go 1.26.12 or later for the backend (matching `backend/go.mod`) and Bun 1.4.x for the frontend package scripts (Vitest runs under Node.js). The root `Makefile` wraps the package-scoped commands; there is no root package manager.

```bash
make install    # frontend bun install, backend go mod download
make lint       # frontend ESLint + typecheck, backend gofmt + go vet (with and without the e2e tag)
make test       # unit tests: frontend (Vitest), backend (go test)
make test-e2e   # backend end-to-end and database integration tests against the disposable sentinel_tests_db
make sqlc       # regenerate backend/internal/store from the SQL migrations and queries
make clean      # stop containers, DELETE the local database volume, remove build outputs
```

`make test-e2e` starts PostgreSQL, drops and recreates `sentinel_tests_db`, applies the migrations (`api migrate`), seeds it (`api seed`), and runs `go test -tags e2e -count=1 -p 1 ./...` with `backend/e2e.env`, the single source of the test configuration that CI also loads. The end-to-end tests seed and truncate test data; use a dedicated disposable test database, never development or production data. They refuse to start unless the `DATABASE_URL` database name contains `test` (for example `sentinel_tests_db`), and the packages run one at a time (`-p 1`) because they share that database. Frontend component tests use Vitest/jsdom and mock API calls.

A local database created before the Go migration (by the former Prisma migrations) does not match the new baseline schema; run `make clean` once to delete it, then start again.

## Author

**Eliott Velarde** · [Portfolio](https://eliottvelarde.com)
