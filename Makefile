SHELL := /bin/bash
DATABASE_HOST ?= 127.0.0.1
DATABASE_PORT ?= 5439
export DATABASE_HOST
export DATABASE_PORT

.PHONY: bootstrap up down reset dev build lint test verify verify-baseline verify-skills sync-skills test-skills redteam reconcile scenario demo

bootstrap:
	@go mod download
	@$(MAKE) up

up:
	@docker compose up -d --wait
	@echo "PostgreSQL 17 ready at $(DATABASE_HOST):$(DATABASE_PORT)"

down:
	@docker compose down -v

reset:
	@docker compose down -v
	@docker compose up -d --wait
	@echo "Disposable PostgreSQL state wiped and recreated."

build:
	@go build ./...

lint:
	@test -z "$$(gofmt -l cmd internal tests)" || (echo "gofmt check failed:"; gofmt -l cmd internal tests; exit 1)
	@go vet ./...

test:
	@go test -race -count=1 ./internal/... ./tests/integration/...

verify:
	@./scripts/verify.sh

verify-baseline:
	@./scripts/verify_baseline.sh

verify-skills:
	@node scripts/validate-skills.mjs

sync-skills:
	@node scripts/sync-skill-adapters.mjs

test-skills:
	@node --test tests/skills.test.mjs

redteam:
	@./scripts/redteam_selftest.sh

dev: up
	@go run ./cmd/server

reconcile:
	@go run ./cmd/reconcile

scenario: up
	@go run ./cmd/scenario -pilot=2

demo: up
	@go test -v -count=1 ./tests/integration/... -run TestBaselineLifecycleAndReconciliation
