.PHONY: help dev dev-down run build test test-scripts tidy vet lint \
	db-up db-down pgadmin-up pgadmin-down stop-all \
	monitoring-up monitoring-down docker-build docker-api-up docker-api-down \
	jwt-key migrate-up migrate-down migrate-status migrate-redo \
	sops-check sops-edit-dev sops-edit-prod sops-updatekeys sops-dev-materialize \
	release release-plan prod-deploy prod-rollback prod-status prod-logs prod-backup prod-db-tunnel prod-rl-reset prod-sync-scripts

APP := bin/app-kita
SOPS_AGE_KEY_FILE ?= $(HOME)/.config/sops/age/keys.txt

# Konfigurasi VPS Production (SSH tetap langsung ke host Azure karena Cloudflare hanya proxy HTTP/HTTPS)
PROD_HOST ?= azureuser@appkita-api.indonesiacentral.cloudapp.azure.com
PROD_KEY  ?= $(HOME)/.ssh/key-appkita-azure.pem
PROD_URL  ?= https://api.rafiyandika-dev.me
SSH_PROD  := ssh -i "$(PROD_KEY)" -o ServerAliveInterval=30 "$(PROD_HOST)"

help:
	@echo "=== LOCAL DEV (MacBook — DB & Redis lokal) ==="
	@echo "  make dev             Nyalakan Postgres+Redis lokal, migrate, lalu jalankan API :8080"
	@echo "  make dev-down        Pause semua container lokal (hemat baterai, data aman)"
	@echo "  make run             Jalankan Go API lokal saja (DB dianggap sudah nyala)"
	@echo "  make test / vet      Jalankan test & go vet sebelum commit"
	@echo "  make monitoring-up   Nyalakan Grafana (:3000) + Prometheus + Loki lokal"
	@echo "  make pgadmin-up      Nyalakan khusus pgAdmin lokal (:5050) tanpa Postgres lokal"
	@echo "  make pgadmin-down    Matikan pgAdmin lokal"
	@echo ""
	@echo "=== CREDENTIALS (SOPS + age) ==="
	@echo "  make sops-check      Verifikasi seluruh secrets/ terenkripsi & 0 plaintext bocor"
	@echo "  make sops-edit-dev   Edit secrets/dev/app.enc.env secara aman di editor"
	@echo "  make sops-edit-prod  Edit secrets/prod/app.enc.env secara aman di editor"
	@echo "  make sops-updatekeys Sinkronkan penerima key di secrets/ setelah edit .sops.yaml"
	@echo "  make sops-dev-materialize  Render .env/jwt/firebase dev lokal (khusus docker-api-up)"
	@echo ""
	@echo "=== PRODUCTION (Azure VPS Jakarta) ==="
	@echo "  make release-plan    Pratinjau rencana rilis & changelog (dry-run, aman)"
	@echo "  make release         Rilis resmi: Plan -> Approval -> Deploy sha -> Verify -> Git Tag (BUMP=patch|minor|major)"
	@echo "  make prod-rollback   Rollback ke tag lama (contoh: make prod-rollback TAG=v1.0.0)"
	@echo "  make prod-status     Tracing versi/commit live di Azure vs Git + status container & RAM"
	@echo "  make prod-deploy     Jalankan deploy.sh langsung di Azure tanpa membuat tag baru"
	@echo "  make prod-sync-scripts  Sinkronkan deploy/scripts/*.sh terbaru ke Azure VPS"
	@echo "  make prod-logs       Pantau log live container api_app_kita di Azure"
	@echo "  make prod-backup     Trigger backup Postgres Azure sekarang ke /opt/appkita/backups/"
	@echo "  make prod-db-tunnel  Buka SSH tunnel pgAdmin/DBeaver (localhost:5433 -> Azure :5432)"
	@echo "  make prod-rl-reset   Reset semua key rate-limit (rl:*) di Redis Azure"

# 1 perintah untuk mulai ngoding backend lokal: cek Docker -> start DB+Redis -> migrate -> run API.
dev:
	@docker info >/dev/null 2>&1 || { echo "ERROR: Docker Desktop belum nyala. Buka Docker Desktop dulu lalu ulangi 'make dev'."; exit 1; }
	@docker compose up -d postgres redis
	@printf "Menunggu Postgres lokal siap"
	@until docker exec postgres_app_kita pg_isready -U postgres -d database_app_kita >/dev/null 2>&1; do printf "."; sleep 1; done; echo " OK"
	@$(MAKE) --no-print-directory migrate-up
	@LAN_IP=$$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || echo "localhost"); \
	echo ""; \
	echo "================================================================"; \
	echo " MODE : LOCAL DEV (DB & Redis lokal MacBook — AMAN dari Azure)"; \
	echo " API  : http://localhost:8080  |  LAN HP: http://$${LAN_IP}:8080/"; \
	echo "================================================================"; \
	echo ""
	@$(MAKE) --no-print-directory run

dev-down:
	docker compose --profile api --profile monitoring stop

run:
	@mkdir -p logs; LOG_FILE=$${LOG_FILE:-logs/api.log} bash scripts/with-dev-env.sh go run ./cmd/api

build:
	go build -o $(APP) ./cmd/api

test:
	go test ./...

test-scripts:
	bash scripts/test-semver.sh
	bash scripts/check-sops.sh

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

pgadmin-up:
	@docker info >/dev/null 2>&1 || { echo "ERROR: Docker Desktop belum nyala."; exit 1; }
	docker compose up -d --no-deps pgadmin
	@echo "pgAdmin aktif di http://localhost:5050/browser/"

pgadmin-down:
	docker compose stop pgadmin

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
	@bash scripts/with-dev-env.sh go run ./cmd/migrate up

migrate-down:
	@bash scripts/with-dev-env.sh go run ./cmd/migrate down

migrate-status:
	@bash scripts/with-dev-env.sh go run ./cmd/migrate status

migrate-redo:
	@bash scripts/with-dev-env.sh go run ./cmd/migrate redo

# ==============================================================================
# Manajemen Kredensial (SOPS + age)
# ==============================================================================
sops-check:
	@bash scripts/check-sops.sh

sops-edit-dev:
	@SOPS_AGE_KEY_FILE="$(SOPS_AGE_KEY_FILE)" sops secrets/dev/app.enc.env

sops-edit-prod:
	@SOPS_AGE_KEY_FILE="$(SOPS_AGE_KEY_FILE)" sops secrets/prod/app.enc.env

sops-updatekeys:
	@SOPS_AGE_KEY_FILE="$(SOPS_AGE_KEY_FILE)" sops updatekeys -y secrets/dev/*.enc.* secrets/prod/*.enc.*

# Opsional: hanya jika ingin menjalankan `make docker-api-up` lokal (yang butuh bind mount file).
sops-dev-materialize:
	@umask 077; \
	{ cat config.dev.env; echo ""; SOPS_AGE_KEY_FILE="$(SOPS_AGE_KEY_FILE)" sops -d secrets/dev/app.enc.env; } > .env; \
	SOPS_AGE_KEY_FILE="$(SOPS_AGE_KEY_FILE)" sops -d --extract '["private_key"]' secrets/dev/jwt_private.enc.yaml > jwt_private.pem; \
	SOPS_AGE_KEY_FILE="$(SOPS_AGE_KEY_FILE)" sops -d secrets/dev/firebase.enc.json > serviceAccountKey.json; \
	chmod 600 .env jwt_private.pem serviceAccountKey.json; \
	echo "OK: .env, jwt_private.pem, dan serviceAccountKey.json lokal siap untuk docker-api-up (di-ignore Git)."

# ==============================================================================
# Operasional Production (Azure VPS Jakarta)
# ==============================================================================
BUMP ?= patch

release-plan:
	@PROD_HOST="$(PROD_HOST)" PROD_KEY="$(PROD_KEY)" PROD_URL="$(PROD_URL)" \
		bash scripts/release.sh plan "$(BUMP)"

release:
	@PROD_HOST="$(PROD_HOST)" PROD_KEY="$(PROD_KEY)" PROD_URL="$(PROD_URL)" \
		bash scripts/release.sh release "$(BUMP)"

prod-rollback:
	@test -n "$(TAG)" || { echo "Pemakaian: make prod-rollback TAG=v1.0.0"; exit 1; }
	@PROD_HOST="$(PROD_HOST)" PROD_KEY="$(PROD_KEY)" PROD_URL="$(PROD_URL)" \
		bash scripts/release.sh rollback "$(TAG)"

prod-sync-scripts:
	@PROD_HOST="$(PROD_HOST)" PROD_KEY="$(PROD_KEY)" \
		bash -c 'source scripts/lib/common.sh && sync_vps_deploy_files "$$(pwd)"'

prod-deploy:
	@echo "==> Deploy image saat ini ke $(PROD_HOST)..."
	$(SSH_PROD) "/opt/appkita/scripts/deploy.sh"

prod-status:
	@PROD_HOST="$(PROD_HOST)" PROD_KEY="$(PROD_KEY)" PROD_URL="$(PROD_URL)" \
		bash scripts/prod-status.sh

prod-logs:
	$(SSH_PROD) "docker logs -f --tail 40 api_app_kita"

prod-backup:
	$(SSH_PROD) "/opt/appkita/scripts/backup-db.sh && ls -lh /opt/appkita/backups/"

prod-db-tunnel:
	@echo "Tunnel aktif: localhost:5433 -> Azure Postgres :5432 (Ctrl+C untuk menutup)"
	ssh -i "$(PROD_KEY)" -o ServerAliveInterval=30 -N -L 5433:127.0.0.1:5432 "$(PROD_HOST)"

prod-rl-reset:
	$(SSH_PROD) 'R="docker exec redis_app_kita redis-cli"; $$R --scan --pattern "rl:*" | xargs -r $$R DEL'
