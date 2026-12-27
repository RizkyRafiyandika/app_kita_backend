#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Release & Rollback Orchestrator untuk App Kita Backend (ala super_app)
#
# Siklus rilis:
#   1. PREFLIGHT  : Cek branch main, working tree bersih, HEAD == origin/main.
#   2. PLAN       : Cek state live Azure, hitung versi Semver forward-only,
#                   kumpulkan release notes otomatis, deteksi migrasi SQL baru.
#   3. APPROVAL   : Konfirmasi interaktif (y/N) sebelum menyentuh Production.
#   4. DEPLOY     : Auto-backup jika ada migrasi baru -> deploy image immutable
#                   `:sha-<7>` + pin APP_VERSION -> verifikasi /readyz & commit.
#   5. TAG        : HANYA jika deploy sukses -> buat & push annotated git tag
#                   (memicu GitHub Release + alias image `:X.Y.Z` di GHCR).
#
# Pemakaian:
#   ./scripts/release.sh plan [patch|minor|major]
#   ./scripts/release.sh release [patch|minor|major]
#   ./scripts/release.sh rollback <vX.Y.Z>
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

# shellcheck source=lib/common.sh
source "${SCRIPT_DIR}/lib/common.sh"
# shellcheck source=lib/semver.sh
source "${SCRIPT_DIR}/lib/semver.sh"

cd "${REPO_ROOT}"

usage() {
  cat <<'USAGE'
Pemakaian: scripts/release.sh <perintah> [argumen]

Perintah:
  plan [patch|minor|major]     Pratinjau rencana rilis tanpa mengubah server maupun Git
  release [patch|minor|major]  Jalankan Plan -> Approval -> Deploy Azure -> Verify -> Git Tag
  rollback <vX.Y.Z>            Kembalikan Azure ke image abadi milik tag lama (tanpa hapus tag Git)

Contoh:
  ./scripts/release.sh plan
  ./scripts/release.sh release patch
  ./scripts/release.sh release minor
  ./scripts/release.sh rollback v1.0.0
USAGE
}

preflight_release() {
  local branch
  branch="$(git rev-parse --abbrev-ref HEAD)"
  [ "${branch}" = "main" ] || die "Rilis hanya boleh dari branch 'main' (saat ini: '${branch}')."

  if [ -n "$(git status --porcelain)" ]; then
    die "Working tree masih kotor. Commit atau stash semua perubahan sebelum rilis."
  fi

  log_info "Mengambil update terbaru dari origin (branch & tags)..."
  git fetch origin --tags --quiet

  local local_head remote_head
  local_head="$(git rev-parse HEAD)"
  remote_head="$(git rev-parse origin/main)"
  if [ "${local_head}" != "${remote_head}" ]; then
    die "HEAD lokal ($(git rev-parse --short=7 HEAD)) berbeda dengan origin/main ($(git rev-parse --short=7 origin/main)). Push ke origin/main dulu dan tunggu CI hijau."
  fi
}

collect_migrations_between() {
  local from_ref="$1"
  local to_ref="$2"
  if [ -n "${from_ref}" ] && git rev-parse --verify "${from_ref}^{commit}" >/dev/null 2>&1; then
    git diff --name-only "${from_ref}..${to_ref}" -- migrations/ 2>/dev/null || true
  fi
}

collect_changelog() {
  local from_ref="$1"
  local to_ref="$2"
  if [ -n "${from_ref}" ] && git rev-parse --verify "${from_ref}^{commit}" >/dev/null 2>&1; then
    git log --no-merges --pretty=format:"- %s (%h)" "${from_ref}..${to_ref}"
  else
    git log --no-merges -n 15 --pretty=format:"- %s (%h)" "${to_ref}"
  fi
}

run_plan_or_release() {
  local mode="$1"        # plan | release
  local bump="${2:-patch}"

  case "${bump}" in
    patch|minor|major) ;;
    *) die "BUMP harus patch, minor, atau major (diterima: '${bump}')." ;;
  esac

  preflight_release

  local head_full head_short
  head_full="$(git rev-parse HEAD)"
  head_short="$(printf '%s' "${head_full}" | cut -c1-7)"

  log_info "Membaca versi yang sedang live di Azure (${PROD_HOST})..."
  local remote_state live_ver live_commit live_built live_ready live_image
  remote_state="$(fetch_remote_state)"
  IFS='|' read -r live_ver live_commit live_built live_ready live_image <<EOF
${remote_state}
EOF

  local highest_tag highest_tag_commit next_tag
  highest_tag="$(git tag --list 'v*.*.*' | semver_latest_from_list || true)"
  highest_tag_commit=""
  if [ -n "${highest_tag}" ]; then
    highest_tag_commit="$(git rev-list -n 1 "${highest_tag}" | cut -c1-7)"
  fi
  next_tag="$(semver_next_forward "${highest_tag}" "${live_ver}" "${bump}")"

  # Cegah tag ganda jika commit HEAD sudah ber-tag tertinggi DAN sudah live di Azure.
  if [ -n "${highest_tag}" ] && [ "${highest_tag_commit}" = "${head_short}" ] && [ "${live_commit}" = "${head_short}" ]; then
    log_ok "Commit ${head_short} sudah dirilis sebagai ${highest_tag} dan sedang live di Azure. Tidak ada yang perlu dirilis."
    exit 0
  fi

  local diff_base="${highest_tag}"
  if [ -z "${diff_base}" ] && [ "${live_commit}" != "unknown" ]; then
    diff_base="${live_commit}"
  fi

  local changelog migrations_changed auto_backup
  changelog="$(collect_changelog "${diff_base}" "${head_full}")"
  if [ -z "${changelog}" ]; then
    changelog="- Initial production release baseline (${head_short})"
  fi

  # Cek migrasi baru terhadap commit yang benar-benar sedang hidup di Azure.
  migrations_changed="$(collect_migrations_between "${live_commit}" "${head_full}")"
  auto_backup=0
  if [ -n "${migrations_changed}" ]; then
    auto_backup=1
  fi

  local target_image="${IMAGE_REPO}:sha-${head_short}"

  log_section "RELEASE PLAN (${mode})"
  printf '  Target Server       : %s\n' "${PROD_URL}"
  printf '  Live Azure Sekarang : %s (commit %s, readyz=%s)\n' "${live_ver}" "${live_commit}" "${live_ready}"
  printf '  Tag Tertinggi Git   : %s\n' "${highest_tag:-"(belum ada — baseline perdana)"}"
  if [ -n "${highest_tag}" ] && semver_is_valid "${live_ver}" && [ "$(semver_compare "${live_ver}" "${highest_tag}")" -eq -1 ]; then
    log_warn "Terdeteksi ROLLBACK aktif (${live_ver} < ${highest_tag}). Aturan forward-only: bump dari ${highest_tag} -> ${next_tag}."
  fi
  printf '  Target Versi Baru   : %s%s%s (bump: %s)\n' "${C_GREEN}${C_BOLD}" "${next_tag}" "${C_RESET}" "${bump}"
  printf '  Target Image (GHCR) : %s\n' "${target_image}"
  printf '  Auto-Backup DB      : %s\n' "$([ "${auto_backup}" -eq 1 ] && echo "YA (ada migrasi SQL baru!)" || echo "tidak wajib (0 migrasi baru)")"

  if [ -n "${migrations_changed}" ]; then
    echo ""
    echo "  Migrasi SQL baru sejak live (${live_commit}):"
    printf '%s\n' "${migrations_changed}" | sed 's/^/    - /'
  fi

  echo ""
  echo "  Release Notes otomatis:"
  printf '%s\n' "${changelog}" | sed 's/^/    /'
  echo ""

  if [ "${mode}" = "plan" ]; then
    log_ok "Dry-run plan selesai (tidak ada perubahan dilakukan). Jalankan 'make release BUMP=${bump}' untuk eksekusi."
    exit 0
  fi

  # Stage Approval
  local extra_note="" confirm=""
  read -r -p "Catatan tambahan opsional (Enter untuk lewati): " extra_note
  read -r -p "Deploy ${target_image} sebagai ${next_tag} ke Production Azure? [y/N]: " confirm
  case "${confirm}" in
    y|Y|yes|YES) ;;
    *)
      log_warn "Rilis dibatalkan oleh pengguna."
      exit 0
      ;;
  esac

  local started_at
  started_at="$(date +%s)"

  # Pastikan deploy.sh & docker-compose.prod.yml di VPS sinkron dengan repo sebelum deploy.
  sync_vps_deploy_files "${REPO_ROOT}"

  local deploy_cmd="${REMOTE_APP_DIR}/scripts/deploy.sh --image '${target_image}' --version '${next_tag}' --expect-commit '${head_short}'"
  if [ "${auto_backup}" -eq 1 ]; then
    deploy_cmd="${deploy_cmd} --backup"
  fi

  log_info "Menjalankan deploy di Azure VPS..."
  ssh_prod "${deploy_cmd}"

  # Verifikasi HTTPS publik setelah deploy lokal VPS selesai.
  log_info "Verifikasi HTTPS publik (${PROD_URL}/readyz)..."
  curl -fsS -m 10 "${PROD_URL}/readyz" >/dev/null || die "HTTPS /readyz gagal setelah deploy!"

  # Stage Tag (HANYA dibuat setelah Production benar-benar sehat & terverifikasi!)
  log_info "Membuat dan mem-push annotated tag ${next_tag}..."
  local tag_msg="Release ${next_tag}"
  if [ -n "${extra_note}" ]; then
    tag_msg="${tag_msg}"$'\n\n'"${extra_note}"
  fi
  tag_msg="${tag_msg}"$'\n\n'"Perubahan:"$'\n'"${changelog}"

  git tag -a "${next_tag}" -m "${tag_msg}" "${head_full}"
  git push origin "refs/tags/${next_tag}"

  local elapsed=$(( $(date +%s) - started_at ))
  echo ""
  log_ok "RILIS ${next_tag} (${head_short}) BERHASIL LIVE DI AZURE dalam ${elapsed} detik!"
  echo "  GitHub Actions sedang mempublikasikan GitHub Release ${next_tag} & alias image :${next_tag#v}."
}

run_rollback() {
  local target_tag="${1:-}"
  [ -n "${target_tag}" ] || die "Sebutkan tag tujuan rollback, contoh: ./scripts/release.sh rollback v1.0.0"

  git fetch origin --tags --quiet
  if ! git rev-parse --verify "refs/tags/${target_tag}" >/dev/null 2>&1; then
    die "Tag '${target_tag}' tidak ditemukan. Daftar tag tersedia: $(git tag --list 'v*.*.*' | tr '\n' ' ')"
  fi

  local target_full target_short highest_tag next_forward
  target_full="$(git rev-list -n 1 "${target_tag}")"
  target_short="$(printf '%s' "${target_full}" | cut -c1-7)"
  highest_tag="$(git tag --list 'v*.*.*' | semver_latest_from_list || true)"
  next_forward="$(semver_next_forward "${highest_tag}" "${target_tag}" patch)"

  log_info "Membaca state live Azure..."
  local remote_state live_ver live_commit live_built live_ready live_image
  remote_state="$(fetch_remote_state)"
  IFS='|' read -r live_ver live_commit live_built live_ready live_image <<EOF
${remote_state}
EOF

  local target_image="${IMAGE_REPO}:sha-${target_short}"
  local migrations_since=""
  if [ "${live_commit}" != "unknown" ] && git rev-parse --verify "${live_commit}^{commit}" >/dev/null 2>&1; then
    migrations_since="$(collect_migrations_between "${target_full}" "${live_commit}")"
  fi

  log_section "ROLLBACK PLAN"
  printf '  Live Azure Sekarang : %s (commit %s)\n' "${live_ver}" "${live_commit}"
  printf '  Target Rollback     : %s%s%s (commit %s)\n' "${C_YELLOW}${C_BOLD}" "${target_tag}" "${C_RESET}" "${target_short}"
  printf '  Target Image (GHCR) : %s\n' "${target_image}"
  printf '  Tag Git             : TIDAK dihapus (rilis berikutnya tetap maju ke %s)\n' "${next_forward}"

  if [ -n "${migrations_since}" ]; then
    echo ""
    log_warn "Ada migrasi SQL yang diterapkan SETELAH ${target_tag}:"
    printf '%s\n' "${migrations_since}" | sed 's/^/    - /'
    log_warn "Pastikan skema DB masih kompatibel dengan ${target_tag} (pola Expand & Contract)."
  fi

  echo ""
  local confirm=""
  read -r -p "Lanjutkan ROLLBACK Azure ke ${target_tag} (${target_short})? [y/N]: " confirm
  case "${confirm}" in
    y|Y|yes|YES) ;;
    *)
      log_warn "Rollback dibatalkan."
      exit 0
      ;;
  esac

  sync_vps_deploy_files "${REPO_ROOT}"

  log_info "Menjalankan rollback ke ${target_image} (dengan pre-backup DB)..."
  ssh_prod "${REMOTE_APP_DIR}/scripts/deploy.sh --image '${target_image}' --version '${target_tag}' --backup --expect-commit '${target_short}'"

  curl -fsS -m 10 "${PROD_URL}/readyz" >/dev/null || die "HTTPS /readyz gagal setelah rollback!"

  echo ""
  log_ok "ROLLBACK KE ${target_tag} (${target_short}) BERHASIL!"
  echo "  Catatan: Tag Git tetap utuh. Setelah bug diperbaiki di 'main', jalankan 'make release' -> otomatis maju ke ${next_forward}."
}

CMD="${1:-}"
case "${CMD}" in
  plan)
    run_plan_or_release "plan" "${2:-patch}"
    ;;
  release)
    run_plan_or_release "release" "${2:-patch}"
    ;;
  rollback)
    run_rollback "${2:-}"
    ;;
  -h|--help|"")
    usage
    ;;
  *)
    log_err "Perintah tidak dikenal: '${CMD}'"
    usage >&2
    exit 1
    ;;
esac
