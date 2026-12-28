#!/usr/bin/env bash
# ==============================================================================
# Shared helpers & configuration untuk seluruh script operasional App Kita BE.
# Di-source oleh scripts/release.sh dan scripts/prod-status.sh.
# Semua variabel bisa di-override lewat environment (memudahkan tambah staging).
# ==============================================================================

PROD_HOST="${PROD_HOST:-azureuser@appkita-api.indonesiacentral.cloudapp.azure.com}"
PROD_KEY="${PROD_KEY:-$HOME/.ssh/key-appkita-azure.pem}"
PROD_URL="${PROD_URL:-https://api.rafiyandika-dev.me}"
IMAGE_REPO="${IMAGE_REPO:-ghcr.io/rizkyrafiyandika/app_kita_backend}"
REMOTE_APP_DIR="${REMOTE_APP_DIR:-/opt/appkita}"

if [ -t 1 ]; then
  C_RESET=$'\033[0m'
  C_BOLD=$'\033[1m'
  C_DIM=$'\033[2m'
  C_GREEN=$'\033[32m'
  C_YELLOW=$'\033[33m'
  C_RED=$'\033[31m'
  C_CYAN=$'\033[36m'
else
  C_RESET="" C_BOLD="" C_DIM="" C_GREEN="" C_YELLOW="" C_RED="" C_CYAN=""
fi

log_info()    { printf '%s==>%s %s\n' "${C_CYAN}${C_BOLD}" "${C_RESET}" "$*"; }
log_ok()      { printf '%s[OK]%s %s\n' "${C_GREEN}${C_BOLD}" "${C_RESET}" "$*"; }
log_warn()    { printf '%s[WARN]%s %s\n' "${C_YELLOW}${C_BOLD}" "${C_RESET}" "$*" >&2; }
log_err()     { printf '%s[ERROR]%s %s\n' "${C_RED}${C_BOLD}" "${C_RESET}" "$*" >&2; }
die()         { log_err "$*"; exit 1; }
log_section() { printf '\n%s=== %s ===%s\n' "${C_BOLD}" "$*" "${C_RESET}"; }

require_ssh_key() {
  [ -f "${PROD_KEY}" ] || die "SSH key tidak ditemukan di ${PROD_KEY} (set PROD_KEY=... jika berbeda)."
}

ssh_prod() {
  require_ssh_key
  ssh -i "${PROD_KEY}" -o ServerAliveInterval=30 -o ConnectTimeout=10 "${PROD_HOST}" "$@"
}

scp_prod() {
  require_ssh_key
  scp -q -i "${PROD_KEY}" -o ConnectTimeout=10 "$@"
}

# Sinkronkan file deploy/ terbaru (docker-compose.prod.yml, Caddyfile, config.prod.env, scripts/*.sh)
# beserta secret terenkripsi SOPS (secrets/prod/*.enc.*) ke VPS tanpa pernah menyentuh
# /etc/sops/age/keys.txt, .release.env, maupun backups/.
sync_vps_deploy_files() {
  local repo_root="$1"
  log_info "Menyinkronkan script deploy & secret terenkripsi SOPS ke ${PROD_HOST}:${REMOTE_APP_DIR}..."
  ssh_prod "mkdir -p ${REMOTE_APP_DIR}/scripts ${REMOTE_APP_DIR}/secrets-enc"
  scp_prod \
    "${repo_root}/deploy/docker-compose.prod.yml" \
    "${repo_root}/deploy/Caddyfile" \
    "${repo_root}/deploy/config.prod.env" \
    "${PROD_HOST}:${REMOTE_APP_DIR}/"
  scp_prod \
    "${repo_root}/deploy/scripts/deploy.sh" \
    "${repo_root}/deploy/scripts/decrypt-secrets.sh" \
    "${repo_root}/deploy/scripts/backup-db.sh" \
    "${repo_root}/deploy/scripts/restore-db.sh" \
    "${PROD_HOST}:${REMOTE_APP_DIR}/scripts/"
  if [ -d "${repo_root}/secrets/prod" ] && compgen -G "${repo_root}/secrets/prod/*.enc.*" >/dev/null; then
    scp_prod \
      "${repo_root}"/secrets/prod/*.enc.* \
      "${PROD_HOST}:${REMOTE_APP_DIR}/secrets-enc/"
  fi
  ssh_prod "chmod +x ${REMOTE_APP_DIR}/scripts/*.sh"
}

# Ambil metadata live dari Azure VPS dalam 1 koneksi SSH.
# Output 1 baris: "<version>|<short_commit>|<built_at>|<ready_status>|<api_image>"
fetch_remote_state() {
  ssh_prod 'bash -s' <<'REMOTE_EOF'
set -u
APP_DIR="/opt/appkita"
ADMIN_KEY="$(grep '^ADMIN_API_KEY=' "${APP_DIR}/.env" 2>/dev/null | cut -d= -f2- | tr -d '"' | tr -d "'" || true)"
API_IMAGE="$(grep '^API_IMAGE=' "${APP_DIR}/.env" 2>/dev/null | cut -d= -f2- | tr -d '"' | tr -d "'" || true)"
ENV_VER="$(grep '^APP_VERSION=' "${APP_DIR}/.env" 2>/dev/null | cut -d= -f2- | tr -d '"' | tr -d "'" || true)"

READYZ_JSON="$(curl -fsS -m 5 "http://127.0.0.1:8080/readyz" 2>/dev/null || true)"
RUNTIME_JSON=""
if [ -n "${ADMIN_KEY}" ]; then
  RUNTIME_JSON="$(curl -fsS -m 5 -H "X-Admin-Key: ${ADMIN_KEY}" "http://127.0.0.1:8080/api/v1/admin/runtime" 2>/dev/null || true)"
fi

# Fallback OCI revision label dari container image jika binary lama belum punya internal/buildinfo.
IMG_ID="$(docker inspect --format '{{.Image}}' api_app_kita 2>/dev/null || true)"
OCI_REV=""
OCI_CREATED=""
if [ -n "${IMG_ID}" ]; then
  OCI_REV="$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "${IMG_ID}" 2>/dev/null || true)"
  OCI_CREATED="$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.created"}}' "${IMG_ID}" 2>/dev/null || true)"
fi

python3 - "${READYZ_JSON}" "${RUNTIME_JSON}" "${OCI_REV}" "${OCI_CREATED}" "${API_IMAGE}" "${ENV_VER}" <<'PY'
import json, sys

readyz_raw, runtime_raw, oci_rev, oci_created, api_image, env_ver = sys.argv[1:7]

ready_status = "down"
try:
    if readyz_raw:
        ready_status = json.loads(readyz_raw).get("status", "unknown")
except Exception:
    ready_status = "invalid"

version = ""
short_commit = ""
built_at = ""
try:
    if runtime_raw:
        build = json.loads(runtime_raw).get("data", {}).get("build", {})
        if isinstance(build, dict):
            version = str(build.get("version") or "")
            short_commit = str(build.get("short_commit") or "")
            built_at = str(build.get("built_at") or "")
except Exception:
    pass

if (not short_commit or short_commit == "unknown") and oci_rev:
    short_commit = oci_rev[:7]
if (not built_at or built_at == "unknown") and oci_created:
    built_at = oci_created
if not version:
    version = env_ver or "untagged"

print(f"{version}|{short_commit or 'unknown'}|{built_at or 'unknown'}|{ready_status}|{api_image or 'unknown'}")
PY
REMOTE_EOF
}
