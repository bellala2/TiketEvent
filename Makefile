-include .env
DB_URL ?= $(DATABASE_URL)
TEST_DB_URL ?= postgres://postgres:postgres@localhost:5433/TiketEvent_test?sslmode=disable
MIGRATE = docker run --rm --network host -v $(CURDIR)/migrations:/migrations migrate/migrate:v4.17.1 -path=/migrations

.PHONY: db-up db-down db-test-up migrate-up migrate-down run fmt vet test test-integration check

db-up:
	docker compose up -d --wait db

db-test-up:
	docker compose up -d --wait db_test

db-down:
	docker compose down

migrate-up:
	$(MIGRATE) -database "$(DB_URL)" up

migrate-down:
	$(MIGRATE) -database "$(DB_URL)" down 1

run:
	go run ./cmd/api

fmt:
	gofmt -l -w .

vet:
	go vet ./...

# Semua test. Integration test otomatis di-skip kalau TEST_DATABASE_URL kosong.
test:
	go test -race ./...

# Integration test dengan PostgreSQL sungguhan (migrasi dijalankan oleh TestMain dari folder migrations/).
test-integration: db-test-up
	TEST_DATABASE_URL="$(TEST_DB_URL)" go test -race -count=1 -v ./internal/integration/...

check: fmt vet test-integration
