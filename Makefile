.PHONY: run build test tidy vet lint db-up db-down stop-all monitoring-up monitoring-down docker-build docker-api-up docker-api-down jwt-key migrate-up migrate-down migrate-status migrate-redo

APP := bin/app-kita

run:
	@mkdir -p logs; set -a; [ -f .env ] && . ./.env; set +a; LOG_FILE=$${LOG_FILE:-logs/api.log} go run ./cmd/api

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
	docker compose --profile api --profile monitoring down

stop-all:
	docker compose --profile api --profile monitoring stop

monitoring-up:
	@mkdir -p logs && docker compose --profile monitoring up -d --force-recreate prometheus loki promtail grafana

monitoring-down:
	docker compose --profile monitoring stop prometheus loki promtail grafana

docker-build:
	docker build -t app-kita-api:local .

docker-api-up:
	docker compose --profile api up -d --build

docker-api-down:
	docker compose --profile api stop api migrate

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
