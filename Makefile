# Single entry point for building, running and testing the SLO manager.
# Run `make help` for the list of targets.

# Load .env (or the dev defaults in .env.example) and export it to every
# recipe, so host runs (`make dev-api`) and compose see the same values.
ENV_FILE := $(if $(wildcard .env),.env,.env.example)
include $(ENV_FILE)
export

SHELL := /bin/bash
.DEFAULT_GOAL := help

COMPOSE ?= docker compose
GOLANGCI_LINT_VERSION ?= v2.16.0
GO_BINARIES := apps/api apps/worker tools/migrate tools/datagen

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# --- Stack -------------------------------------------------------------------

.PHONY: up
up: ## Start ClickHouse, run migrations, start datagen (default profile)
	$(COMPOSE) up -d --build --wait

.PHONY: up-all
up-all: ## Start the whole stack incl. api and worker (profile app)
	$(COMPOSE) --profile app up -d --build --wait

.PHONY: down
down: ## Stop the stack (keeps data)
	$(COMPOSE) --profile app down

.PHONY: nuke
nuke: ## Stop the stack and delete all data volumes
	$(COMPOSE) --profile app down -v

.PHONY: logs
logs: ## Follow logs of all running services
	$(COMPOSE) --profile app logs -f

.PHONY: migrate
migrate: ## Apply migrations (compose migrate job)
	$(COMPOSE) run --rm --build migrate up

.PHONY: migrate-status
migrate-status: ## Show migration status
	$(COMPOSE) run --rm --build migrate status

.PHONY: ch
ch: ## Open clickhouse-client as the admin user
	$(COMPOSE) exec clickhouse clickhouse-client --user "$(CLICKHOUSE_ADMIN_USER)" --password "$(CLICKHOUSE_ADMIN_PASSWORD)"

# --- Local development (api/worker/web on the host) ---------------------------

.PHONY: dev
dev: ## ClickHouse + datagen in compose; api, worker and Vite on the host
	$(COMPOSE) up -d --build --wait clickhouse migrate datagen
	$(MAKE) -j3 dev-api dev-worker dev-web

.PHONY: dev-api
dev-api: ## Run the API on the host (go run)
	go run ./apps/api

.PHONY: dev-worker
dev-worker: ## Run the worker on the host (go run)
	go run ./apps/worker

.PHONY: dev-web
dev-web: ## Run the Vite dev server (proxies /api to :8080)
	pnpm --filter web dev

# --- Build, test, lint --------------------------------------------------------

.PHONY: install
install: ## Install web dependencies and download Go modules
	pnpm install
	go mod download

.PHONY: build
build: ## Build Go binaries into bin/ and the web app into apps/web/dist
	@mkdir -p bin
	@for t in $(GO_BINARIES); do echo "go build ./$$t"; go build -o bin/$$(basename $$t) ./$$t || exit 1; done
	pnpm --filter web build

.PHONY: test
test: ## Unit tests (Go + web)
	go test ./...
	pnpm -r test

.PHONY: test-integration
test-integration: ## Integration tests against a throwaway ClickHouse (needs Docker)
	go test -tags=integration -count=1 ./...

.PHONY: lint
lint: lint-go lint-web ## Lint Go and web code

.PHONY: lint-go
lint-go: ## golangci-lint (local binary, else the pinned docker image)
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint not installed; using golangci/golangci-lint:$(GOLANGCI_LINT_VERSION)"; \
		docker run --rm -v "$(CURDIR)":/src -w /src \
			-v slo-clickhouse-golangci-cache:/root/.cache \
			-v slo-clickhouse-gomod-cache:/go/pkg/mod \
			golangci/golangci-lint:$(GOLANGCI_LINT_VERSION) golangci-lint run ./...; \
	fi

.PHONY: lint-web
lint-web: ## ESLint + typecheck for the web app
	pnpm -r lint
