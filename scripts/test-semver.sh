#!/usr/bin/env bash
set -euo pipefail

# Unit test mandiri untuk scripts/lib/semver.sh (verifikasi aturan forward-only & rollback).
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/semver.sh
source "${SCRIPT_DIR}/lib/semver.sh"

PASS=0
FAIL=0

assert_eq() {
  local name="$1"
  local got="$2"
  local want="$3"
  if [ "${got}" = "${want}" ]; then
    PASS=$((PASS + 1))
  else
    echo "FAIL [${name}]: got='${got}', want='${want}'" >&2
    FAIL=$((FAIL + 1))
  fi
}

# 1. Validasi format Semver
assert_eq "valid v1.0.0" "$(semver_is_valid v1.0.0 && echo ok || echo no)" "ok"
assert_eq "valid v12.34.56" "$(semver_is_valid v12.34.56 && echo ok || echo no)" "ok"
assert_eq "reject 1.0.0 (tanpa v)" "$(semver_is_valid 1.0.0 && echo ok || echo no)" "no"
assert_eq "reject v1.0" "$(semver_is_valid v1.0 && echo ok || echo no)" "no"
assert_eq "reject main" "$(semver_is_valid main && echo ok || echo no)" "no"

# 2. Sort numerik (v1.10.0 harus > v1.9.0)
LATEST="$(printf 'v1.0.0\nv1.9.0\nv1.10.0\nv1.2.5\nnot-a-tag\n' | semver_latest_from_list)"
assert_eq "latest numeric sort" "${LATEST}" "v1.10.0"

# 3. Initial release (belum ada tag) -> selalu v1.0.0
assert_eq "initial patch" "$(semver_bump "" patch)" "v1.0.0"
assert_eq "initial minor" "$(semver_bump "" minor)" "v1.0.0"

# 4. Bump standar
assert_eq "patch bump" "$(semver_bump v1.0.0 patch)" "v1.0.1"
assert_eq "minor bump resets patch" "$(semver_bump v1.0.4 minor)" "v1.1.0"
assert_eq "major bump resets minor & patch" "$(semver_bump v1.3.7 major)" "v2.0.0"

# 5. Kasus kritis: pasca-rollback ke v1.0.0 saat tag tertinggi Git adalah v1.1.0
#    Rilis berikutnya HARUS maju ke v1.1.1 (BUKAN v1.0.1 dan BUKAN menimpa v1.1.0).
assert_eq "forward-only after rollback (patch)" "$(semver_next_forward v1.1.0 v1.0.0 patch)" "v1.1.1"
assert_eq "forward-only after rollback (minor)" "$(semver_next_forward v1.1.0 v1.0.0 minor)" "v1.2.0"

# 6. Compare
assert_eq "compare lt" "$(semver_compare v1.0.9 v1.0.10)" "-1"
assert_eq "compare eq" "$(semver_compare v1.2.0 v1.2.0)" "0"
assert_eq "compare gt" "$(semver_compare v2.0.0 v1.99.99)" "1"

echo "semver tests: ${PASS} passed, ${FAIL} failed"
[ "${FAIL}" -eq 0 ]
