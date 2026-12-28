#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Jalankan perintah local dev (go run ./cmd/api, ./cmd/migrate, dll.) dengan
# environment variable dari:
#   1. config.dev.env (non-secret)
#   2. secrets/dev/app.enc.env + jwt_private.enc.yaml + firebase.enc.json (SOPS)
#      langsung di memori (RAM) — TANPA perlu file .env / .pem / .json plaintext!
#
# Fallback: jika `sops` atau age key belum terpasang dan file `.env` lokal ada,
# otomatis membaca `.env` lama agar onboarding kontributor tetap mulus.
# ==============================================================================

if [ $# -lt 1 ]; then
  echo "Pemakaian: $0 <perintah> [argumen...]" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

DEV_CONFIG="${REPO_ROOT}/config.dev.env"
DEV_ENV_ENC="${REPO_ROOT}/secrets/dev/app.enc.env"
DEV_JWT_ENC="${REPO_ROOT}/secrets/dev/jwt_private.enc.yaml"
DEV_FIREBASE_ENC="${REPO_ROOT}/secrets/dev/firebase.enc.json"

# Deteksi lokasi age key di macOS & Linux.
resolve_age_key_file() {
  if [ -n "${SOPS_AGE_KEY_FILE:-}" ] && [ -f "${SOPS_AGE_KEY_FILE}" ]; then
    echo "${SOPS_AGE_KEY_FILE}"
    return 0
  fi
  if [ -f "${HOME}/.config/sops/age/keys.txt" ]; then
    echo "${HOME}/.config/sops/age/keys.txt"
    return 0
  fi
  if [ -f "${HOME}/Library/Application Support/sops/age/keys.txt" ]; then
    echo "${HOME}/Library/Application Support/sops/age/keys.txt"
    return 0
  fi
  return 1
}

# 1. Muat konfigurasi non-secret lokal (jika ada).
if [ -f "${DEV_CONFIG}" ]; then
  set -a
  # shellcheck source=/dev/null
  source "${DEV_CONFIG}"
  set +a
fi

# 2. Prioritas utama: dekripsi SOPS langsung ke RAM tanpa menulis file plaintext ke disk.
if [ "${USE_LEGACY_ENV:-0}" != "1" ] && [ -f "${DEV_ENV_ENC}" ] && command -v sops >/dev/null 2>&1; then
  AGE_KEY_PATH=""
  if [ -n "${SOPS_AGE_KEY:-}" ]; then
    AGE_KEY_PATH="inline"
  elif AGE_KEY_PATH="$(resolve_age_key_file)"; then
    export SOPS_AGE_KEY_FILE="${AGE_KEY_PATH}"
  fi

  if [ -n "${AGE_KEY_PATH}" ]; then
    if [ -z "${JWT_PRIVATE_KEY:-}" ] && [ -f "${DEV_JWT_ENC}" ]; then
      JWT_PRIVATE_KEY="$(sops -d --extract '["private_key"]' "${DEV_JWT_ENC}")"
      export JWT_PRIVATE_KEY
    fi
    if [ -z "${FIREBASE_CREDENTIALS_JSON:-}" ] && [ -f "${DEV_FIREBASE_ENC}" ]; then
      FIREBASE_CREDENTIALS_JSON="$(sops -d "${DEV_FIREBASE_ENC}")"
      export FIREBASE_CREDENTIALS_JSON
    fi

    CMD_STR=""
    for arg in "$@"; do
      CMD_STR+="$(printf '%q ' "${arg}")"
    done
    exec sops exec-env --same-process "${DEV_ENV_ENC}" "${CMD_STR}"
  fi
fi

# 3. Fallback ke .env lokal (jika belum setup age key / sops).
if [ -f "${REPO_ROOT}/.env" ]; then
  set -a
  # shellcheck source=/dev/null
  source "${REPO_ROOT}/.env"
  set +a
  exec "$@"
fi

echo "ERROR: Kredensial dev tidak ditemukan." >&2
echo "  - Opsi utama (SOPS): pasang 'sops' & 'age' lalu taruh key di ~/.config/sops/age/keys.txt" >&2
echo "  - Opsi fallback    : salin .env.example menjadi .env lalu isi nilainya." >&2
exit 1
