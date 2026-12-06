DATABASE_URL ?= postgres://postgres:postgres@localhost:5434/finance?sslmode=disable

.PHONY: up down migrate-up migrate-down migrate-status sqlc build test test-race vet fmt lint

up:
	docker compose up -d postgres redis

down:
	docker compose down

migrate-up:
	goose -dir migrations postgres "$(DATABASE_URL)" up

migrate-down:
	goose -dir migrations postgres "$(DATABASE_URL)" down

migrate-status:
	goose -dir migrations postgres "$(DATABASE_URL)" status

sqlc:
	sqlc generate

build:
	go build ./...

test:
	go test -v ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w .
