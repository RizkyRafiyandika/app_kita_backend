#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Dekripsi Secret Production di Azure VPS (Pola 1: Materialize Terproteksi)
#
# Sumber (disinkronkan dari Git — semuanya aman & terenkripsi):
#   /opt/appkita/config.prod.env                        (non-secret)
#   /opt/appkita/.release.env                           (API_IMAGE & APP_VERSION)
#   /opt/appkita/secrets-enc/app.enc.env                (SOPS dotenv)
#   /opt/appkita/secrets-enc/jwt_private.enc.yaml       (SOPS YAML -> private_key)
#   /opt/appkita/secrets-enc/firebase.enc.json          (SOPS JSON)
#   /opt/appkita/secrets-enc/cloudflare-origin.enc.yaml (SOPS YAML -> origin_pem & origin_key)
#
# Kunci dekripsi (HANYA ada di VPS, TIDAK pernah masuk Git):
#   /etc/sops/age/keys.txt (chmod 600, milik azureuser)
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
ENC_DIR="${APP_DIR}/secrets-enc"
SEC_DIR="${APP_DIR}/secrets"
CERT_DIR="${APP_DIR}/certs"

export SOPS_AGE_KEY_FILE="${SOPS_AGE_KEY_FILE:-/etc/sops/age/keys.txt}"

if ! command -v sops >/dev/null 2>&1; then
  echo "ERROR: Binary 'sops' belum terpasang di VPS. Jalankan bootstrap-vps.sh atau install getsops/sops." >&2
  exit 1
fi

if [ ! -f "${SOPS_AGE_KEY_FILE}" ]; then
  echo "ERROR: Kunci age VPS tidak ditemukan di ${SOPS_AGE_KEY_FILE}." >&2
  exit 1
fi

# Pastikan izin file kunci age tetap ketat (600).
KEY_PERM="$(stat -c '%a' "${SOPS_AGE_KEY_FILE}" 2>/dev/null || stat -f '%Lp' "${SOPS_AGE_KEY_FILE}")"
if [ "${KEY_PERM}" != "600" ] && [ "${KEY_PERM}" != "400" ]; then
  echo "WARN: Izin ${SOPS_AGE_KEY_FILE} adalah ${KEY_PERM}, mengetatkan ke 600..." >&2
  chmod 600 "${SOPS_AGE_KEY_FILE}"
fi

for req in \
  "${APP_DIR}/config.prod.env" \
  "${ENC_DIR}/app.enc.env" \
  "${ENC_DIR}/jwt_private.enc.yaml" \
  "${ENC_DIR}/firebase.enc.json" \
  "${ENC_DIR}/cloudflare-origin.enc.yaml"; do
  if [ ! -f "${req}" ]; then
    echo "ERROR: File sumber wajib tidak ditemukan: ${req}" >&2
    exit 1
  fi
done

mkdir -p "${SEC_DIR}" "${CERT_DIR}"
chmod 700 "${SEC_DIR}"

# Bootstrap .release.env dari .env lama pada migrasi pertama agar API_IMAGE & APP_VERSION tidak hilang.
RELEASE_ENV="${APP_DIR}/.release.env"
if [ ! -f "${RELEASE_ENV}" ]; then
  API_IMG="ghcr.io/rizkyrafiyandika/app_kita_backend:main"
  APP_VER="untagged"
  if [ -f "${APP_DIR}/.env" ]; then
    OLD_IMG="$(grep '^API_IMAGE=' "${APP_DIR}/.env" | tail -n 1 | cut -d= -f2- || true)"
    OLD_VER="$(grep '^APP_VERSION=' "${APP_DIR}/.env" | tail -n 1 | cut -d= -f2- || true)"
    [ -n "${OLD_IMG}" ] && API_IMG="${OLD_IMG}"
    [ -n "${OLD_VER}" ] && APP_VER="${OLD_VER}"
  fi
  cat > "${RELEASE_ENV}" <<EOF
# State rilis dinamis — dikelola otomatis oleh deploy.sh (jangan campur dengan secret).
API_IMAGE=${API_IMG}
APP_VERSION=${APP_VER}
EOF
  chmod 600 "${RELEASE_ENV}"
fi

umask 077

# 1. Dekripsi secret env -> secrets/.secrets.env
TMP_SEC_ENV="$(mktemp "${SEC_DIR}/.secrets.env.tmp.XXXXXX")"
trap 'rm -f "${TMP_SEC_ENV:-}" "${TMP_JWT:-}" "${TMP_FCM:-}" "${TMP_CERT_PEM:-}" "${TMP_CERT_KEY:-}" "${TMP_MERGED_ENV:-}"' EXIT

sops -d "${ENC_DIR}/app.enc.env" > "${TMP_SEC_ENV}"
chmod 600 "${TMP_SEC_ENV}"
mv -f "${TMP_SEC_ENV}" "${SEC_DIR}/.secrets.env"
TMP_SEC_ENV=""

# 2. Dekripsi JWT private key -> secrets/jwt_private.pem (UID 10001:10001, chmod 600)
TMP_JWT="$(mktemp "${SEC_DIR}/.jwt.tmp.XXXXXX")"
sops -d --extract '["private_key"]' "${ENC_DIR}/jwt_private.enc.yaml" > "${TMP_JWT}"
sudo chown 10001:10001 "${TMP_JWT}"
sudo chmod 600 "${TMP_JWT}"
sudo mv -f "${TMP_JWT}" "${SEC_DIR}/jwt_private.pem"
TMP_JWT=""

# 3. Dekripsi Firebase serviceAccountKey.json -> secrets/serviceAccountKey.json (UID 10001:10001, chmod 600)
TMP_FCM="$(mktemp "${SEC_DIR}/.firebase.tmp.XXXXXX")"
sops -d "${ENC_DIR}/firebase.enc.json" > "${TMP_FCM}"
sudo chown 10001:10001 "${TMP_FCM}"
sudo chmod 600 "${TMP_FCM}"
sudo mv -f "${TMP_FCM}" "${SEC_DIR}/serviceAccountKey.json"
TMP_FCM=""

# 4. Dekripsi Cloudflare Origin Cert & Key -> certs/origin.{pem,key}
TMP_CERT_PEM="$(mktemp "${CERT_DIR}/.origin.pem.tmp.XXXXXX")"
sops -d --extract '["origin_pem"]' "${ENC_DIR}/cloudflare-origin.enc.yaml" > "${TMP_CERT_PEM}"
chmod 644 "${TMP_CERT_PEM}"
mv -f "${TMP_CERT_PEM}" "${CERT_DIR}/origin.pem"
TMP_CERT_PEM=""

TMP_CERT_KEY="$(mktemp "${CERT_DIR}/.origin.key.tmp.XXXXXX")"
sops -d --extract '["origin_key"]' "${ENC_DIR}/cloudflare-origin.enc.yaml" > "${TMP_CERT_KEY}"
chmod 600 "${TMP_CERT_KEY}"
mv -f "${TMP_CERT_KEY}" "${CERT_DIR}/origin.key"
TMP_CERT_KEY=""

# 5. Rakit /opt/appkita/.env secara atomik dari 3 lapisan bersih:
#    config.prod.env (non-secret) + .release.env (state deploy) + secrets/.secrets.env (SOPS).
TMP_MERGED_ENV="$(mktemp "${APP_DIR}/.env.tmp.XXXXXX")"
{
  echo "# ============================================================================="
  echo "# AUTO-GENERATED oleh scripts/decrypt-secrets.sh — JANGAN EDIT MANUAL!"
  echo "# Ubah config non-secret di deploy/config.prod.env, atau secret lewat:"
  echo "#   make sops-edit-prod  (dari repo Git)"
  echo "# ============================================================================="
  echo ""
  cat "${APP_DIR}/config.prod.env"
  echo ""
  cat "${RELEASE_ENV}"
  echo ""
  cat "${SEC_DIR}/.secrets.env"
} > "${TMP_MERGED_ENV}"

# Validasi cepat sebelum menimpa .env live.
if grep -q "GANTI_" "${TMP_MERGED_ENV}"; then
  echo "ERROR: Masih ada placeholder 'GANTI_' pada hasil dekripsi secret!" >&2
  exit 1
fi
for required_key in DB_PASSWORD REDIS_PASSWORD ADMIN_API_KEY; do
  val="$(grep "^${required_key}=" "${TMP_MERGED_ENV}" | tail -n 1 | cut -d= -f2- || true)"
  if [ -z "${val}" ]; then
    echo "ERROR: Variabel wajib ${required_key} kosong pada hasil dekripsi secret!" >&2
    exit 1
  fi
done

chmod 600 "${TMP_MERGED_ENV}"
mv -f "${TMP_MERGED_ENV}" "${APP_DIR}/.env"
TMP_MERGED_ENV=""

echo "SOPS decrypt OK: .env, secrets/{jwt_private.pem,serviceAccountKey.json}, dan certs/origin.{pem,key} terpasang aman."
