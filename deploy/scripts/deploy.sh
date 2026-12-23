#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Deploy / Update App Kita Backend (Zero-compile di VPS — pull image dari GHCR)
# Pemakaian: ./scripts/deploy.sh
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
COMPOSE_FILE="${APP_DIR}/docker-compose.prod.yml"

cd "${APP_DIR}"

echo "==> [1/5] Validasi file konfigurasi & kredensial..."
for required in ".env" "Caddyfile" "secrets/jwt_private.pem" "secrets/serviceAccountKey.json"; do
  if [ ! -f "${APP_DIR}/${required}" ]; then
    echo "ERROR: File wajib tidak ditemukan: ${APP_DIR}/${required}" >&2
    exit 1
  fi
done

if grep -q "GANTI_" "${APP_DIR}/.env"; then
  echo "ERROR: Masih ada placeholder 'GANTI_' di ${APP_DIR}/.env. Isi dengan nilai sungguhan terlebih dahulu." >&2
  exit 1
fi

# Pastikan file secret bisa dibaca oleh user non-root 'appkita' (UID 10001) di dalam container.
for secret in "secrets/jwt_private.pem" "secrets/serviceAccountKey.json"; do
  uid="$(stat -c '%u' "${APP_DIR}/${secret}" 2>/dev/null || stat -f '%u' "${APP_DIR}/${secret}")"
  if [ "${uid}" != "10001" ]; then
    echo "WARN: Pemilik ${secret} bukan UID 10001 (saat ini UID ${uid}). Memperbaiki dengan sudo chown 10001:10001..."
    sudo chown 10001:10001 "${APP_DIR}/${secret}"
    sudo chmod 600 "${APP_DIR}/${secret}"
  fi
done

echo "==> [2/5] Pull image terbaru dari GHCR..."
docker compose -f "${COMPOSE_FILE}" pull

echo "==> [3/5] Jalankan migrasi & update container..."
# Docker Compose otomatis menjalankan urutan: postgres & redis healthy -> migrate up -> api -> caddy.
docker compose -f "${COMPOSE_FILE}" up -d --remove-orphans

echo "==> [4/5] Verifikasi readiness (/readyz)..."
READY_OK=0
for i in $(seq 1 20); do
  if curl -fsS "http://127.0.0.1:8080/readyz" >/tmp/appkita_readyz.json 2>/dev/null; then
    READY_OK=1
    break
  fi
  sleep 2
done

if [ "${READY_OK}" -ne 1 ]; then
  echo "ERROR: API belum ready setelah 40 detik. Log terakhir api_app_kita:" >&2
  docker logs --tail 50 api_app_kita >&2 || true
  exit 1
fi

echo "Readiness OK: $(cat /tmp/appkita_readyz.json)"
rm -f /tmp/appkita_readyz.json

echo "==> [5/5] Bersihkan image lama (jaga disk 64 GB tetap lega)..."
docker image prune -f >/dev/null

echo ""
echo "Status container:"
docker compose -f "${COMPOSE_FILE}" ps
echo ""
echo "Pemakaian RAM saat ini:"
free -h
