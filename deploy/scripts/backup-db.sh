#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Backup Harian PostgreSQL — Format terstandar & siap ditarik off-site
# oleh laptop server 24 GB (lewat rsync/scp backups/latest.sql.gz).
# Pemakaian: ./scripts/backup-db.sh
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
BACKUP_DIR="${APP_DIR}/backups"
RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-7}"

if [ ! -f "${APP_DIR}/.env" ]; then
  echo "ERROR: ${APP_DIR}/.env tidak ditemukan." >&2
  exit 1
fi

set -a
# shellcheck source=/dev/null
source "${APP_DIR}/.env"
set +a

mkdir -p "${BACKUP_DIR}"
TIMESTAMP="$(date -u +%Y-%m-%d_%H%M%S)"
TARGET_FILE="${BACKUP_DIR}/appkita_${TIMESTAMP}.sql.gz"
TMP_FILE="${TARGET_FILE}.tmp"

echo "[$(date -u +%FT%TZ)] Memulai backup database '${DB_NAME}'..."
docker exec postgres_app_kita pg_dump \
  -U "${DB_USER}" \
  -d "${DB_NAME}" \
  --clean \
  --if-exists \
  --no-owner \
  --no-privileges \
  | gzip -9 > "${TMP_FILE}"

mv "${TMP_FILE}" "${TARGET_FILE}"
chmod 600 "${TARGET_FILE}"
ln -sfn "${TARGET_FILE}" "${BACKUP_DIR}/latest.sql.gz"

# Hapus backup lokal yang lebih tua dari RETENTION_DAYS agar disk 64 GB tetap lega.
find "${BACKUP_DIR}" -maxdepth 1 -type f -name "appkita_*.sql.gz" -mtime +"${RETENTION_DAYS}" -delete

SIZE="$(du -h "${TARGET_FILE}" | cut -f1)"
echo "[$(date -u +%FT%TZ)] Backup selesai: ${TARGET_FILE} (${SIZE})"
