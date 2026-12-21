# Sentinel local development tasks. Run `make` (or `make help`) to list them.
#
# Two ways to run the project:
#   make up                          whole stack in Docker, in the background (`make logs` to follow)
#   make dev-backend / dev-frontend  two terminals, host-run (Vite hot reload; the Go API
#                                    has no hot reload: stop and re-run dev-backend after changes)

.DEFAULT_GOAL := help
SHELL := /bin/sh

COMPOSE := docker compose
FRONTEND_DIR := frontend
BACKEND_DIR := backend

# Development settings for host-run `make dev-backend` (match compose.yaml defaults).
# APP_ENV is unset (development): any CORS origin and the default secret are accepted.
# Manifest paths are relative to $(BACKEND_DIR)/, where the commands run.
DEV_ENV := \
	DATABASE_URL='postgresql://postgres:postgres@127.0.0.1:5432/sentinel_db' \
	SECRET_KEY='change-me' \
	ACCESS_TOKEN_EXPIRE_MINUTES='30' \
	CORS_ORIGINS='http://localhost:5173' \
	PORT='8000' \
	DEMO_USER_EMAIL='demo@sentinel.dev' \
	DEMO_USER_PASSWORD='DemoPassword123!' \
	DEMO_ACCESS_TOKEN_EXPIRE_MINUTES='15' \
	DEMO_MAX_MONITORS='3' \
	DEMO_MIN_FREQUENCY_SECONDS='60' \
	DEMO_MONITORS_MANIFEST_PATH='../seed/demo-monitors.json' \
	STATUS_OWNER_EMAIL='' \
	STATUS_MONITORS_MANIFEST_PATH='../seed/status-monitors.json'

# End-to-end test settings live in $(BACKEND_DIR)/e2e.env, shared with CI (.github/workflows/ci.yml).
# Always the disposable sentinel_tests_db (the DATABASE_URL in that file), never the development sentinel_db.
TEST_DB_NAME := sentinel_tests_db
TEST_ENV_FILE := ./e2e.env
LOAD_TEST_ENV := set -a && . $(TEST_ENV_FILE) && set +a

SQLC := go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

.PHONY: help up down logs db dev-backend dev-frontend install test test-e2e lint sqlc clean

help: ## Show this help
	@echo "Usage: make <target>"
	@echo
	@awk 'BEGIN { FS = ":.*## " } /^[a-zA-Z0-9_-]+:.*## / { printf "  \033[36m%-13s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

up: ## Whole stack in Docker (db, api, worker, frontend), in the background; follow with `make logs`
	$(COMPOSE) up -d --build

down: ## Stop all containers (stack and the dev-backend worker); keeps the database volume
	$(COMPOSE) down

logs: ## Follow logs of the running containers
	$(COMPOSE) logs -f

db: ## Start only PostgreSQL (port 5432) and wait until it is healthy
	$(COMPOSE) up -d --wait db

dev-backend: db ## Terminal 1: migrate + seed, worker container in background, Go API on :8000 (no hot reload)
	cd $(BACKEND_DIR) && env $(DEV_ENV) go run ./cmd/api migrate
	cd $(BACKEND_DIR) && env $(DEV_ENV) go run ./cmd/api seed
	$(COMPOSE) up -d --build --no-deps worker
	cd $(BACKEND_DIR) && exec env $(DEV_ENV) go run ./cmd/api

dev-frontend: ## Terminal 2: Vite dev server with hot reload on :5173 (proxies /api to :8000)
	cd $(FRONTEND_DIR) && exec bun run dev

install: ## Install dependencies (frontend bun install, backend go mod download)
	cd $(FRONTEND_DIR) && bun install --frozen-lockfile
	cd $(BACKEND_DIR) && go mod download

# The frontend date-format tests expect English month names, so they run under a neutral locale.
test: ## Run unit tests (frontend Vitest, backend go test)
	cd $(FRONTEND_DIR) && LANG=C.UTF-8 LC_ALL=C.UTF-8 bun run test
	cd $(BACKEND_DIR) && go test -count=1 ./...

# -p 1: the e2e packages share and truncate one database, so they must not run in parallel.
test-e2e: db ## Recreate the disposable sentinel_tests_db, migrate + seed, run backend e2e and integration tests
	@cd $(BACKEND_DIR) && $(LOAD_TEST_ENV) && case "$$DATABASE_URL" in */$(TEST_DB_NAME)) ;; \
		*) echo "$(TEST_ENV_FILE) DATABASE_URL must point at $(TEST_DB_NAME)" >&2; exit 1 ;; esac
	$(COMPOSE) exec -T db dropdb -U postgres --if-exists --force $(TEST_DB_NAME)
	$(COMPOSE) exec -T db createdb -U postgres $(TEST_DB_NAME)
	cd $(BACKEND_DIR) && $(LOAD_TEST_ENV) && go run ./cmd/api migrate
	cd $(BACKEND_DIR) && $(LOAD_TEST_ENV) && go run ./cmd/api seed
	cd $(BACKEND_DIR) && $(LOAD_TEST_ENV) && go test -tags e2e -count=1 -p 1 ./...

lint: ## Lint and typecheck (frontend ESLint + tsc, backend gofmt + go vet with and without the e2e tag)
	cd $(FRONTEND_DIR) && bun run lint && bun run typecheck
	@cd $(BACKEND_DIR) && if gofmt -l . | grep -q .; then \
		echo "gofmt: these files need formatting:" >&2; gofmt -l . >&2; exit 1; fi
	cd $(BACKEND_DIR) && go vet ./... && go vet -tags e2e ./...

sqlc: ## Regenerate backend/internal/store from the SQL migrations and queries (needs a C compiler)
	cd $(BACKEND_DIR) && $(SQLC) generate

clean: ## Stop containers and DELETE the local database volume; remove build and coverage outputs
	$(COMPOSE) down -v
	rm -rf $(FRONTEND_DIR)/dist $(FRONTEND_DIR)/coverage $(BACKEND_DIR)/api $(BACKEND_DIR)/worker
