#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Restore Database PostgreSQL dari file backup .sql.gz
# Cocok untuk disaster recovery di Azure maupun migrasi/cloning ke laptop 24 GB.
# Pemakaian:
#   ./scripts/restore-db.sh backups/latest.sql.gz
#   ./scripts/restore-db.sh backups/appkita_2026-12-23_200000.sql.gz --yes
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

if [ $# -lt 1 ]; then
  echo "Pemakaian: $0 <path-file-backup.sql.gz> [--yes]" >&2
  exit 1
fi

BACKUP_FILE="$1"
AUTO_YES="${2:-}"

if [ ! -f "${BACKUP_FILE}" ]; then
  echo "ERROR: File backup tidak ditemukan: ${BACKUP_FILE}" >&2
  exit 1
fi

if [ ! -f "${APP_DIR}/.env" ]; then
  echo "ERROR: ${APP_DIR}/.env tidak ditemukan." >&2
  exit 1
fi

set -a
# shellcheck source=/dev/null
source "${APP_DIR}/.env"
set +a

if [ "${AUTO_YES}" != "--yes" ]; then
  echo "PERINGATAN: Restore akan menimpa seluruh data pada database '${DB_NAME}' dari '${BACKUP_FILE}'."
  read -r -p "Ketik 'RESTORE' untuk melanjutkan: " CONFIRM
  if [ "${CONFIRM}" != "RESTORE" ]; then
    echo "Dibatalkan."
    exit 0
  fi
fi

echo "==> Memastikan container postgres menyala..."
docker compose -f "${APP_DIR}/docker-compose.prod.yml" up -d postgres

echo "==> Menghentikan sementara container api agar tidak menulis selama restore..."
docker compose -f "${APP_DIR}/docker-compose.prod.yml" stop api || true

echo "==> Merestore ${BACKUP_FILE} ke '${DB_NAME}'..."
gunzip -c "${BACKUP_FILE}" | docker exec -i postgres_app_kita psql -v ON_ERROR_STOP=1 -U "${DB_USER}" -d "${DB_NAME}"

echo "==> Menjalankan kembali container api..."
docker compose -f "${APP_DIR}/docker-compose.prod.yml" up -d api

echo "==> Restore selesai! Cek status di http://127.0.0.1:8080/readyz"
