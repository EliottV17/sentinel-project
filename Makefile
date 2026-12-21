# Sentinel local development tasks. Run `make` (or `make help`) to list them.
#
# Two ways to run the project:
#   make up                          whole stack in Docker, in the background (`make logs` to follow)
#   make dev-backend / dev-frontend  two terminals, host-run with hot reload

.DEFAULT_GOAL := help
SHELL := /bin/sh

COMPOSE := docker compose
API_DIR := sentinel-api
FRONTEND_DIR := frontend
WORKER_DIR := sentinel-worker

# Development settings for host-run `make dev-backend` (match compose.yaml defaults).
DEV_ENV := \
	DATABASE_URL='postgresql://postgres:postgres@127.0.0.1:5432/sentinel_db' \
	SECRET_KEY='change-me' \
	ALGORITHM='HS256' \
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

# End-to-end test settings: same as the `env:` block of .github/workflows/ci.yml.
# Always the disposable sentinel_tests_db, never the development sentinel_db.
TEST_DB_NAME := sentinel_tests_db
TEST_ENV := \
	DATABASE_URL='postgresql://postgres:postgres@127.0.0.1:5432/$(TEST_DB_NAME)' \
	SECRET_KEY='super-secret-key-para-tests-ci' \
	DEMO_USER_EMAIL='demo@sentinel.dev' \
	DEMO_USER_PASSWORD='DemoPassword123!' \
	DEMO_MAX_MONITORS='3' \
	DEMO_MIN_FREQUENCY_SECONDS='60' \
	DEMO_ACCESS_TOKEN_EXPIRE_MINUTES='15' \
	DEMO_MONITORS_MANIFEST_PATH='../seed/demo-monitors.json' \
	STATUS_OWNER_EMAIL='status-owner-7c92@example.com' \
	STATUS_MONITORS_MANIFEST_PATH='../seed/status-monitors.json'

.PHONY: help up down logs db dev-backend dev-frontend install test test-e2e lint clean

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

dev-backend: db ## Terminal 1: migrate + seed, worker container in background, API with hot reload on :8000
	cd $(API_DIR) && env $(DEV_ENV) bunx prisma migrate deploy
	cd $(API_DIR) && env $(DEV_ENV) bun run prisma:seed
	$(COMPOSE) up -d --build --no-deps worker
	cd $(API_DIR) && exec env $(DEV_ENV) bun run start:dev

dev-frontend: ## Terminal 2: Vite dev server with hot reload on :5173 (proxies /api to :8000)
	cd $(FRONTEND_DIR) && exec bun run dev

install: ## Install dependencies (API, frontend, worker) and generate the Prisma client
	cd $(API_DIR) && bun install --frozen-lockfile && bunx prisma generate
	cd $(FRONTEND_DIR) && bun install --frozen-lockfile
	cd $(WORKER_DIR) && go mod download

# The frontend date-format tests expect English month names, so they run under a neutral locale.
test: ## Run unit tests (API, frontend, worker)
	cd $(API_DIR) && bun run test
	cd $(FRONTEND_DIR) && LANG=C.UTF-8 LC_ALL=C.UTF-8 bun run test
	cd $(WORKER_DIR) && go test -count=1 ./...

test-e2e: db ## Run API end-to-end tests against the disposable sentinel_tests_db (created if missing)
	@$(COMPOSE) exec -T db psql -U postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '$(TEST_DB_NAME)'" | grep -q 1 \
		|| $(COMPOSE) exec -T db createdb -U postgres $(TEST_DB_NAME)
	cd $(API_DIR) && env $(TEST_ENV) bunx prisma db push --skip-generate
	cd $(API_DIR) && env $(TEST_ENV) bun run prisma:seed
	cd $(API_DIR) && env $(TEST_ENV) bun run test:e2e

lint: ## Lint and typecheck (frontend ESLint + tsc, API tsc, worker go vet)
	cd $(FRONTEND_DIR) && bun run lint && bun run typecheck
	cd $(API_DIR) && bunx tsc --noEmit
	cd $(WORKER_DIR) && go vet ./...

clean: ## Stop containers and DELETE the local database volume; remove build and coverage outputs
	$(COMPOSE) down -v
	rm -rf $(API_DIR)/dist $(API_DIR)/coverage $(FRONTEND_DIR)/dist $(FRONTEND_DIR)/coverage
