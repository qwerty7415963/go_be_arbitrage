# ═══════════════════════════════════════════════════════════════
# Arbitrage Platform — Makefile
# ═══════════════════════════════════════════════════════════════

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

# ═══════════════════════════════════════════════════════════════
# Git Hooks
# ═══════════════════════════════════════════════════════════════

.PHONY: hooks-install hooks-uninstall

hooks-install: ## Install git hooks (pre-commit, pre-push)
	@echo "Installing git hooks..."
	@mkdir -p .git/hooks
	@echo '#!/bin/sh' > .git/hooks/pre-commit
	@echo 'echo "Running pre-commit checks..."' >> .git/hooks/pre-commit
	@echo 'make check' >> .git/hooks/pre-commit
	@echo 'exit $$?' >> .git/hooks/pre-commit
	@chmod +x .git/hooks/pre-commit
	@echo '#!/bin/sh' > .git/hooks/pre-push
	@echo 'echo "Running pre-push checks..."' >> .git/hooks/pre-push
	@echo 'make test-unit' >> .git/hooks/pre-push
	@echo 'exit $$?' >> .git/hooks/pre-push
	@chmod +x .git/hooks/pre-push
	@echo "✓ Git hooks installed"

hooks-uninstall: ## Remove git hooks
	@rm -f .git/hooks/pre-commit .git/hooks/pre-push
	@echo "✓ Git hooks removed"

# ═══════════════════════════════════════════════════════════════
# Code Quality
# ═══════════════════════════════════════════════════════════════

.PHONY: fmt lint vet check

fmt: ## Format code with gofmt
	@echo "Formatting code..."
	@gofmt -s -w .
	@echo "✓ Formatted"

lint: ## Run golangci-lint
	@echo "Running linter..."
	@golangci-lint run ./...
	@echo "✓ Lint passed"

vet: ## Run go vet
	@echo "Running go vet..."
	@go vet ./...
	@echo "✓ Vet passed"

check: fmt vet lint ## Run all checks (fmt + vet + lint)
	@echo "✓ All checks passed"

# ═══════════════════════════════════════════════════════════════
# Testing
# ═══════════════════════════════════════════════════════════════

.PHONY: test test-unit test-integration test-e2e test-race test-cover test-bench

test: test-unit ## Run all tests
	@echo "✓ All tests passed"

test-unit: ## Run unit tests
	@echo "Running unit tests..."
	@go test -short -race -count=1 ./...
	@echo "✓ Unit tests passed"

test-integration: ## Run integration tests (requires PostgreSQL)
	@echo "Running integration tests..."
	@go test -tags=integration -race -count=1 -p 1 ./...
	@echo "✓ Integration tests passed"

test-e2e: ## Run E2E tests
	@echo "Running E2E tests..."
	@go test -tags=e2e -race -count=1 -p 1 ./...
	@echo "✓ E2E tests passed"

test-race: ## Run tests with race detector
	@echo "Running race detector..."
	@go test -race -count=1 ./...
	@echo "✓ Race tests passed"

test-cover: ## Generate coverage report
	@echo "Generating coverage..."
	@go test -coverprofile=coverage.out ./...
	@go tool cover -html=coverage.out -o coverage.html
	@echo "✓ Coverage report: coverage.html"

test-bench: ## Run benchmarks
	@echo "Running benchmarks..."
	@go test -bench=. -benchmem ./...
	@echo "✓ Benchmarks completed"

# ═══════════════════════════════════════════════════════════════
# Build & Run
# ═══════════════════════════════════════════════════════════════

.PHONY: build run stop dev clean

build: ## Build binary
	@echo "Building binary..."
	@go build -o bin/arbitrage-be ./cmd/server
	@echo "✓ Built: bin/arbitrage-be"

run: ## Run the application (supervised, auto-restart, logs to logs/)
	@powershell -NoProfile -ExecutionPolicy Bypass -File "$(CURDIR)/scripts/be-supervised.ps1" -Port 8080

stop: ## Stop the supervised BE instance
	@powershell -NoProfile -ExecutionPolicy Bypass -File "$(CURDIR)/scripts/be-supervised.ps1" -Stop -Port 8080

run-supervised: ## Run supervised (single instance, auto-restart, PORT=8080)
	@powershell -NoProfile -ExecutionPolicy Bypass -File scripts/be-supervised.ps1 -Port $(or $(PORT),8080)

dev: ## Run with hot-reload (air)
	@which air > /dev/null 2>&1 || go install github.com/air-verse/air@latest
	@air

clean: ## Remove build artifacts
	@rm -rf bin/ coverage.out coverage.html
	@echo "✓ Cleaned"

# ═══════════════════════════════════════════════════════════════
# Database
# ═══════════════════════════════════════════════════════════════

.PHONY: db-migrate-up db-migrate-down db-migrate-version db-migrate-create

db-migrate-up: ## Run migrations up
	@go run ./cmd/server migrate up

db-migrate-down: ## Roll back last migration (usage: make db-migrate-down STEPS=2)
	@go run ./cmd/server migrate down $(STEPS)

db-migrate-version: ## Show current migration version
	@go run ./cmd/server migrate version

db-migrate-create: ## Create new migration (usage: make db-migrate-create name=add_users)
	@read -p "Migration name: " name; \
	migrate create -ext sql -dir migrations -seq $$name

# ═══════════════════════════════════════════════════════════════
# Docker
# ═══════════════════════════════════════════════════════════════

.PHONY: docker-build docker-up docker-down docker-test

docker-build: ## Build Docker image
	@docker build -t arbitrage-be .

docker-up: ## Start test database
	@docker compose -f docker-compose.test.yml up -d
	@echo "✓ Test database started on port 5433"

docker-down: ## Stop test database
	@docker compose -f docker-compose.test.yml down

docker-staging: ## Start staging (app + database)
	@docker compose -f docker-compose.staging.yml up -d
	@echo "✓ Staging started"

docker-staging-down: ## Stop staging
	@docker compose -f docker-compose.staging.yml down

# ═══════════════════════════════════════════════════════════════
# CI
# ═══════════════════════════════════════════════════════════════

.PHONY: ci

ci: fmt vet lint test-unit build ## Run full CI pipeline
	@echo "✓ CI passed"

# ═══════════════════════════════════════════════════════════════
# Swagger
# ═══════════════════════════════════════════════════════════════

.PHONY: swagger-gen swagger-serve

swagger-gen: ## Generate swagger docs
	@echo "Generating swagger docs..."
	@swag init -g cmd/server/main.go -o docs
	@echo "✓ Swagger docs generated"

swagger-serve: ## Run app and access /swagger/index.html
	@go run ./cmd/server

# Performance suite (watchlist / trader scanner / overview)
# See perf/README.md for the full runbook (perf DB, mock HL, BE flags).
K6_IMAGE ?= grafana/k6:latest
PERF_K6_DIR ?= $(CURDIR)/perf/k6
PERF_BASE_URL ?= http://host.docker.internal:8080
PERF_WALLETS ?= 100000
PERF_DURATION ?= 60s
K6_ENV ?= -e PERF_DURATION=$(PERF_DURATION)
K6_DOCKER = docker run --rm --add-host=host.docker.internal:host-gateway -v "$(PERF_K6_DIR):/scripts" -e BASE_URL=$(PERF_BASE_URL) -e PERF_WALLETS=$(PERF_WALLETS) $(K6_ENV) $(K6_IMAGE)

.PHONY: perf-seed perf-clean perf-mock perf-smoke perf-load perf-live perf-writes perf-stress

perf-seed: ## Seed the isolated perf database (uses PERF_DB_URL / PERF_* env)
	@go run ./perf/seed

perf-clean: ## Remove all seeded perf rows from the isolated perf database
	@go run ./perf/seed -clean

perf-mock: ## Run the deterministic Hyperliquid mock on 127.0.0.1:18081
	@go run ./perf/hlmock -addr 127.0.0.1:18081

perf-smoke: ## One pass over every endpoint (correctness smoke; no latency gate)
	$(K6_DOCKER) run --summary-export /scripts/results/smoke.json /scripts/smoke.js

perf-load: ## All DB-backed read flows (add K6_ENV="-e PERF_DURATION=120s -e PERF_SCANNER_RATE=8 ...")
	$(K6_DOCKER) run --summary-export /scripts/results/all.json /scripts/all.js

perf-live: ## Wallet live-detail tabs through the mock HL client (warm + cold cache)
	$(K6_DOCKER) run --summary-export /scripts/results/wallet-live.json /scripts/scenarios/wallet-live.js

perf-writes: ## Watchlist mutation lifecycle (group/member/alert/follow CRUD)
	$(K6_DOCKER) run --summary-export /scripts/results/watchlist-writes.json /scripts/scenarios/watchlist-writes.js

perf-stress: ## Same suite as perf-load with caller-supplied K6_ENV rates/duration
	$(K6_DOCKER) run --summary-export /scripts/results/stress.json /scripts/all.js
