#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Live Release & Health Tracing untuk Azure Production (`make prod-status`)
# Membandingkan versi & commit yang benar-benar berjalan di Azure dengan
# tag Semver terbaru serta origin/main di GitHub.
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

# shellcheck source=lib/common.sh
source "${SCRIPT_DIR}/lib/common.sh"
# shellcheck source=lib/semver.sh
source "${SCRIPT_DIR}/lib/semver.sh"

cd "${REPO_ROOT}"

log_section "Azure Production Tracing (${PROD_URL})"

# 1. Cek endpoint publik HTTPS /readyz
HTTPS_READY="FAILED"
if HTTPS_OUT="$(curl -fsS -m 8 "${PROD_URL}/readyz" 2>/dev/null)"; then
  HTTPS_READY="${HTTPS_OUT}"
fi

# 2. Ambil state live dari VPS (1 koneksi SSH)
REMOTE_STATE="$(fetch_remote_state)"
IFS='|' read -r LIVE_VER LIVE_COMMIT LIVE_BUILT LIVE_READY LIVE_IMAGE <<EOF
${REMOTE_STATE}
EOF

# 3. Ambil state Git terbaru
git fetch origin --tags --quiet 2>/dev/null || log_warn "Gagal git fetch origin (memakai ref lokal)."
ORIGIN_MAIN_FULL="$(git rev-parse origin/main 2>/dev/null || git rev-parse HEAD)"
ORIGIN_MAIN_SHORT="$(printf '%s' "${ORIGIN_MAIN_FULL}" | cut -c1-7)"
HIGHEST_TAG="$(git tag --list 'v*.*.*' | semver_latest_from_list)"
HIGHEST_TAG_COMMIT=""
if [ -n "${HIGHEST_TAG}" ]; then
  HIGHEST_TAG_COMMIT="$(git rev-list -n 1 "${HIGHEST_TAG}" 2>/dev/null | cut -c1-7 || true)"
fi

printf '  HTTPS /readyz     : %s\n' "${HTTPS_READY}"
printf '  Live Version      : %s%s%s\n' "${C_BOLD}" "${LIVE_VER}" "${C_RESET}"
printf '  Live Commit       : %s\n' "${LIVE_COMMIT}"
printf '  Built At          : %s\n' "${LIVE_BUILT}"
printf '  Pinned API_IMAGE  : %s\n' "${LIVE_IMAGE}"
printf '  Latest Git Tag    : %s%s\n' "${HIGHEST_TAG:-"(belum ada tag)"}" "${HIGHEST_TAG_COMMIT:+ (${HIGHEST_TAG_COMMIT})}"
printf '  origin/main HEAD  : %s\n' "${ORIGIN_MAIN_SHORT}"
echo ""

# 4. Verdict otomatis (UP-TO-DATE / ROLLBACK ACTIVE / OUTDATED)
if [ "${LIVE_READY}" != "ready" ] && [ "${LIVE_READY}" != "degraded" ]; then
  log_err "STATUS: UNHEALTHY (readyz=${LIVE_READY})"
elif [ -n "${HIGHEST_TAG}" ] && semver_is_valid "${LIVE_VER}" && [ "$(semver_compare "${LIVE_VER}" "${HIGHEST_TAG}")" -eq -1 ]; then
  NEXT_VER="$(semver_next_forward "${HIGHEST_TAG}" "${LIVE_VER}" patch)"
  log_warn "STATUS: ROLLBACK ACTIVE — Azure menjalankan ${LIVE_VER} (${LIVE_COMMIT}), lebih lama dari tag tertinggi ${HIGHEST_TAG} (${HIGHEST_TAG_COMMIT})."
  printf '  Rilis perbaikan berikutnya akan maju ke: %s%s%s (jalankan: make release)\n' "${C_BOLD}" "${NEXT_VER}" "${C_RESET}"
elif [ "${LIVE_COMMIT}" = "${ORIGIN_MAIN_SHORT}" ]; then
  log_ok "STATUS: UP-TO-DATE — Azure menjalankan commit terbaru origin/main (${LIVE_COMMIT})."
elif git rev-parse --verify "${LIVE_COMMIT}^{commit}" >/dev/null 2>&1; then
  BEHIND_COUNT="$(git rev-list --count "${LIVE_COMMIT}..${ORIGIN_MAIN_FULL}" 2>/dev/null || echo "?")"
  log_warn "STATUS: OUTDATED — Ada ${BEHIND_COUNT} commit di origin/main belum dirilis ke Azure:"
  git log --oneline -n 10 "${LIVE_COMMIT}..${ORIGIN_MAIN_FULL}" | sed 's/^/    /'
  echo "  Jalankan 'make release-plan' untuk pratinjau, atau 'make release' untuk deploy."
else
  log_warn "STATUS: Commit live '${LIVE_COMMIT}' tidak ditemukan di git lokal (jalankan git fetch)."
fi

echo ""
log_section "Container & RAM di Azure VPS"
ssh_prod "docker compose -f ${REMOTE_APP_DIR}/docker-compose.prod.yml ps && echo '' && free -h"
