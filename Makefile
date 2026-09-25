.PHONY: run build test tidy vet db-up db-down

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

db-up:
	docker compose up -d

db-down:
	docker compose down
