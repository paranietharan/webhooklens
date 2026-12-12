.PHONY: dev build test lint migrate-up migrate-down migrate-status docker-up docker-down loadtest

dev:
	go run ./cmd/server

build:
	CGO_ENABLED=0 go build -ldflags="-w -s" -o bin/webhooklens ./cmd/server

test:
	go test -race -cover ./...

lint:
	go vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed, skipping"; fi

migrate-up:
	go run ./cmd/migration up

migrate-down:
	go run ./cmd/migration down

migrate-status:
	go run ./cmd/migration status

docker-up:
	docker compose up -d

docker-down:
	docker compose down

loadtest:
	k6 run scripts/loadtest.js
