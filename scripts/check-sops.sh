#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Guardrail SOPS — memastikan TIDAK ADA file rahasia plaintext yang lolos ke Git.
# Dijalankan di `make sops-check`, `make test-scripts`, dan GitHub Actions CI.
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${REPO_ROOT}"

ERRORS=0
fail() {
  echo "ERROR: $*" >&2
  ERRORS=$((ERRORS + 1))
}

# 1. Pastikan .sops.yaml ada dan tidak pernah mengandung private key age.
if [ ! -f ".sops.yaml" ]; then
  fail ".sops.yaml tidak ditemukan di root repo."
elif grep -q "AGE-SECRET-KEY-" ".sops.yaml"; then
  fail ".sops.yaml mengandung private key AGE-SECRET-KEY-! Hapus segera dan rotasi key."
fi

# 2. Pastikan config non-secret tidak mengandung kunci rahasia.
FORBIDDEN_SECRET_KEYS='^(DB_PASSWORD|REDIS_PASSWORD|ADMIN_API_KEY|EMAIL_API_KEY|JWT_PRIVATE_KEY|FIREBASE_CREDENTIALS_JSON)='
for cfg in "config.dev.env" "deploy/config.prod.env"; do
  if [ -f "${cfg}" ]; then
    if grep -Eq "${FORBIDDEN_SECRET_KEYS}" "${cfg}"; then
      fail "${cfg} mengandung variabel rahasia! Pindahkan ke secrets/*/app.enc.env."
    fi
  fi
done

# 3. Pastikan seluruh file di dalam secrets/ benar-benar terenkripsi SOPS.
CHECKED_COUNT=0
if [ -d "secrets" ]; then
  while IFS= read -r -d '' file; do
    CHECKED_COUNT=$((CHECKED_COUNT + 1))

    # Wajib memakai penamaan *.enc.{env,yaml,json}
    case "${file}" in
      *.enc.env|*.enc.yaml|*.enc.json) ;;
      *)
        fail "File di secrets/ tidak mengikuti pola *.enc.{env,yaml,json}: ${file}"
        continue
        ;;
    esac

    # Dilarang mengandung private key age atau PEM mentah
    if grep -q "AGE-SECRET-KEY-" "${file}"; then
      fail "${file} mengandung AGE-SECRET-KEY-!"
    fi
    if grep -q "BEGIN PRIVATE KEY" "${file}" || grep -q "BEGIN RSA PRIVATE KEY" "${file}" || grep -q "BEGIN EC PRIVATE KEY" "${file}"; then
      fail "${file} mengandung header PEM private key plaintext!"
    fi

    # Wajib mengandung ciphertext SOPS & metadata SOPS
    if ! grep -q "ENC\[AES256_GCM," "${file}"; then
      fail "${file} TIDAK mengandung ciphertext SOPS (ENC[AES256_GCM,) — kemungkinan plaintext!"
    fi
    case "${file}" in
      *.enc.env)
        if ! grep -q "^sops_mac=ENC\[" "${file}"; then
          fail "${file} tidak memiliki metadata sops_mac= yang valid."
        fi
        ;;
      *.enc.yaml)
        if ! grep -q "^sops:" "${file}"; then
          fail "${file} tidak memiliki blok metadata 'sops:' yang valid."
        fi
        ;;
      *.enc.json)
        if ! grep -q '"sops":' "${file}"; then
          fail "${file} tidak memiliki blok metadata '\"sops\":' yang valid."
        fi
        ;;
    esac
  done < <(find secrets -type f -print0)
fi

# 4. Cek file tracked di Git (jika berjalan di dalam git repo) agar file mentah tidak ikut ter-stage/track.
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  for forbidden in ".env" ".secrets.env" "jwt_private.pem" "serviceAccountKey.json" "deploy/.env" "deploy/certs/origin.key"; do
    if git ls-files --error-unmatch "${forbidden}" >/dev/null 2>&1; then
      fail "File rahasia plaintext '${forbidden}' ter-track di Git!"
    fi
  done
fi

if [ "${ERRORS}" -gt 0 ]; then
  echo "SOPS guardrail GAGAL dengan ${ERRORS} pelanggaran." >&2
  exit 1
fi

echo "OK: SOPS guardrail lulus (${CHECKED_COUNT} file terenkripsi di secrets/ terverifikasi)."
