#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Deploy / Update App Kita Backend di VPS (Zero-compile — pull image dari GHCR)
#
# Fitur keamanan operasional:
# - Concurrency lock (flock) agar dua deploy tidak pernah berjalan bersamaan.
# - Mendukung pinning image immutable (--image), versi rilis (--version),
#   auto-backup sebelum migrasi (--backup), dan verifikasi commit live (--expect-commit).
# - Otomatis mengembalikan .env jika docker pull gagal (mis. image CI belum siap).
#
# Pemakaian:
#   ./scripts/deploy.sh
#   ./scripts/deploy.sh --image ghcr.io/...:sha-9be5675 --version v1.0.0 --backup --expect-commit 9be5675
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
COMPOSE_FILE="${APP_DIR}/docker-compose.prod.yml"
LOCK_FILE="/tmp/appkita-deploy.lock"

TARGET_IMAGE=""
TARGET_VERSION=""
DO_BACKUP=0
EXPECT_COMMIT=""

usage() {
  cat <<'USAGE'
Pemakaian: deploy.sh [opsi]
  --image <ref>           Pin API_IMAGE di .env ke image tertentu (mis. ghcr.io/...:sha-abc1234)
  --version <semver>      Set APP_VERSION di .env (mis. v1.0.1) untuk pelaporan /admin/runtime
  --backup                Jalankan backup-db.sh sebelum migrasi & restart container
  --expect-commit <sha7>  Verifikasi short_commit live di /api/v1/admin/runtime setelah deploy
  -h, --help              Tampilkan bantuan ini
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --image)
      TARGET_IMAGE="${2:?--image membutuhkan nilai}"
      shift 2
      ;;
    --version)
      TARGET_VERSION="${2:?--version membutuhkan nilai}"
      shift 2
      ;;
    --backup)
      DO_BACKUP=1
      shift
      ;;
    --expect-commit)
      EXPECT_COMMIT="${2:?--expect-commit membutuhkan nilai}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "ERROR: Argumen tidak dikenal: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

# Cegah dua deploy berjalan bersamaan (menghindari balapan migrasi DB).
if command -v flock >/dev/null 2>&1; then
  exec 200>"${LOCK_FILE}"
  if ! flock -n 200; then
    echo "ERROR: Deploy lain sedang berjalan (${LOCK_FILE}). Tunggu selesai lalu coba lagi." >&2
    exit 1
  fi
fi

upsert_env_file() {
  local file="$1"
  local key="$2"
  local val="$3"
  local tmp="${file}.tmp.$$"
  if [ -f "${file}" ] && grep -q "^${key}=" "${file}"; then
    awk -v k="${key}" -v v="${val}" 'BEGIN{FS="="} $1==k {print k "=" v; next} {print}' "${file}" > "${tmp}"
  else
    [ -f "${file}" ] && cat "${file}" > "${tmp}" || : > "${tmp}"
    printf '%s=%s\n' "${key}" "${val}" >> "${tmp}"
  fi
  chmod 600 "${tmp}"
  mv "${tmp}" "${file}"
}

USE_SOPS=0
if [ -f "${APP_DIR}/secrets-enc/app.enc.env" ] && [ -x "${SCRIPT_DIR}/decrypt-secrets.sh" ]; then
  USE_SOPS=1
fi

RELEASE_STATE_FILE="${APP_DIR}/.env"
if [ "${USE_SOPS}" -eq 1 ]; then
  RELEASE_STATE_FILE="${APP_DIR}/.release.env"
fi

ENV_BACKUP=""
restore_env_on_pull_fail() {
  if [ -n "${ENV_BACKUP}" ] && [ -f "${ENV_BACKUP}" ]; then
    echo "WARN: Mengembalikan $(basename "${RELEASE_STATE_FILE}") ke kondisi sebelum deploy..." >&2
    mv "${ENV_BACKUP}" "${RELEASE_STATE_FILE}"
    chmod 600 "${RELEASE_STATE_FILE}"
    if [ "${USE_SOPS}" -eq 1 ]; then
      "${SCRIPT_DIR}/decrypt-secrets.sh" >/dev/null || true
    fi
  fi
}

cleanup_env_backup() {
  if [ -n "${ENV_BACKUP}" ] && [ -f "${ENV_BACKUP}" ]; then
    rm -f "${ENV_BACKUP}"
  fi
}

cd "${APP_DIR}"

echo "==> [1/6] Validasi & dekripsi konfigurasi/kredensial..."
if [ "${USE_SOPS}" -eq 1 ]; then
  # Pastikan .release.env sudah ter-bootstrap sebelum kita simpan backup-nya.
  "${SCRIPT_DIR}/decrypt-secrets.sh"
fi

for required in ".env" "Caddyfile" "secrets/jwt_private.pem" "secrets/serviceAccountKey.json" "certs/origin.pem" "certs/origin.key"; do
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

# Simpan salinan state rilis sebelum diubah agar bisa dikembalikan otomatis jika pull gagal.
if [ -n "${TARGET_IMAGE}" ] || [ -n "${TARGET_VERSION}" ]; then
  ENV_BACKUP="${RELEASE_STATE_FILE}.predeploy.$$"
  cp -p "${RELEASE_STATE_FILE}" "${ENV_BACKUP}"
  if [ -n "${TARGET_IMAGE}" ]; then
    echo "    Pin API_IMAGE=${TARGET_IMAGE}"
    upsert_env_file "${RELEASE_STATE_FILE}" "API_IMAGE" "${TARGET_IMAGE}"
  fi
  if [ -n "${TARGET_VERSION}" ]; then
    echo "    Set APP_VERSION=${TARGET_VERSION}"
    upsert_env_file "${RELEASE_STATE_FILE}" "APP_VERSION" "${TARGET_VERSION}"
  fi
  # Rakit ulang .env dengan API_IMAGE / APP_VERSION terbaru bila mode SOPS aktif.
  if [ "${USE_SOPS}" -eq 1 ]; then
    "${SCRIPT_DIR}/decrypt-secrets.sh" >/dev/null
  fi
fi

echo "==> [2/6] Pull image terbaru dari GHCR..."
if ! docker compose -f "${COMPOSE_FILE}" pull; then
  restore_env_on_pull_fail
  echo "ERROR: Gagal pull image. Pastikan GitHub Actions CI sudah hijau dan tag image tersedia di GHCR." >&2
  exit 1
fi
cleanup_env_backup

if [ "${DO_BACKUP}" -eq 1 ]; then
  echo "==> [3/6] Backup database sebelum migrasi/deploy..."
  "${SCRIPT_DIR}/backup-db.sh"
else
  echo "==> [3/6] Backup pre-deploy dilewati (gunakan --backup untuk memaksa backup sebelum deploy)."
fi

echo "==> [4/6] Jalankan migrasi & update container..."
# Urutan otomatis Docker Compose: postgres & redis healthy -> migrate up -> api -> caddy.
docker compose -f "${COMPOSE_FILE}" up -d --remove-orphans

echo "==> [5/6] Verifikasi readiness (/readyz) & metadata build..."
READY_OK=0
for _ in $(seq 1 20); do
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

if [ -n "${EXPECT_COMMIT}" ]; then
  ADMIN_KEY="$(grep '^ADMIN_API_KEY=' "${APP_DIR}/.env" | cut -d= -f2- | tr -d '"' | tr -d "'")"
  RUNTIME_JSON="$(curl -fsS -H "X-Admin-Key: ${ADMIN_KEY}" "http://127.0.0.1:8080/api/v1/admin/runtime" || true)"
  if echo "${RUNTIME_JSON}" | grep -q "\"short_commit\":\"${EXPECT_COMMIT}\""; then
    echo "Build provenance OK: commit live cocok (${EXPECT_COMMIT})."
  elif echo "${RUNTIME_JSON}" | grep -q "\"commit\":\"${EXPECT_COMMIT}"; then
    echo "Build provenance OK: commit live cocok (${EXPECT_COMMIT})."
  else
    echo "WARN: Tidak dapat mencocokkan short_commit '${EXPECT_COMMIT}' di /api/v1/admin/runtime (mungkin image lama sebelum buildinfo)." >&2
  fi
fi

echo "==> [6/6] Bersihkan image lama (jaga disk 64 GB tetap lega)..."
docker image prune -f >/dev/null

echo ""
echo "Status container:"
docker compose -f "${COMPOSE_FILE}" ps
echo ""
echo "Pemakaian RAM saat ini:"
free -h
