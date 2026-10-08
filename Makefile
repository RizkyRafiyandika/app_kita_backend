.PHONY: run build test tidy vet lint db-up db-down jwt-key migrate-up migrate-down migrate-status migrate-redo

APP := bin/app-kita

run:
	@set -a; [ -f .env ] && . ./.env; set +a; go run ./cmd/api

build:
	go build -o $(APP) ./cmd/api

test:
	go test ./...

tidy:
	go mod tidy

vet:
	go vet ./...

lint:
	go run honnef.co/go/tools/cmd/staticcheck@latest ./...

db-up:
	docker compose up -d

db-down:
	docker compose down

jwt-key:
	go run ./cmd/jwtkey

migrate-up:
	@set -a; [ -f .env ] && . ./.env; set +a; go run ./cmd/migrate up

migrate-down:
	@set -a; [ -f .env ] && . ./.env; set +a; go run ./cmd/migrate down

migrate-status:
	@set -a; [ -f .env ] && . ./.env; set +a; go run ./cmd/migrate status

migrate-redo:
	@set -a; [ -f .env ] && . ./.env; set +a; go run ./cmd/migrate redo
