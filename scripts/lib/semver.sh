#!/usr/bin/env bash
# ==============================================================================
# Pure Semver helpers (tanpa efek samping Git/network, kompatibel Bash 3.2+ macOS).
# Menerapkan prinsip SRE Forward-Only: versi selalu maju dari tag TERTINGGI di Git,
# tidak pernah mundur atau menimpa tag lama meski production sempat di-rollback.
# ==============================================================================

semver_is_valid() {
  local tag="${1:-}"
  printf '%s\n' "${tag}" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'
}

# Membaca daftar tag (satu per baris dari stdin) dan mengembalikan tag vX.Y.Z tertinggi.
semver_latest_from_list() {
  { grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' || true; } \
    | sed 's/^v//' \
    | sort -t. -k1,1n -k2,2n -k3,3n \
    | tail -n 1 \
    | awk 'NF { print "v" $0 }'
}

# Bandingkan dua tag Semver: output -1 (a < b), 0 (a == b), atau 1 (a > b).
semver_compare() {
  local a="${1#v}"
  local b="${2#v}"
  local a1 a2 a3 b1 b2 b3
  IFS='.' read -r a1 a2 a3 <<EOF
${a}
EOF
  IFS='.' read -r b1 b2 b3 <<EOF
${b}
EOF
  if [ "${a1}" -lt "${b1}" ]; then echo -1; return; fi
  if [ "${a1}" -gt "${b1}" ]; then echo 1; return; fi
  if [ "${a2}" -lt "${b2}" ]; then echo -1; return; fi
  if [ "${a2}" -gt "${b2}" ]; then echo 1; return; fi
  if [ "${a3}" -lt "${b3}" ]; then echo -1; return; fi
  if [ "${a3}" -gt "${b3}" ]; then echo 1; return; fi
  echo 0
}

# Hitung versi berikutnya dari tag Semver. Jika belum ada tag (kosong) -> v1.0.0.
semver_bump() {
  local current="${1:-}"
  local bump="${2:-patch}"

  if [ -z "${current}" ]; then
    echo "v1.0.0"
    return 0
  fi

  if ! semver_is_valid "${current}"; then
    echo "ERROR: Format tag tidak valid: '${current}' (harus vMAJOR.MINOR.PATCH)" >&2
    return 1
  fi

  local stripped="${current#v}"
  local major minor patch
  IFS='.' read -r major minor patch <<EOF
${stripped}
EOF

  case "${bump}" in
    patch)
      echo "v${major}.${minor}.$((patch + 1))"
      ;;
    minor)
      echo "v${major}.$((minor + 1)).0"
      ;;
    major)
      echo "v$((major + 1)).0.0"
      ;;
    *)
      echo "ERROR: Jenis bump tidak valid: '${bump}' (pilih: patch | minor | major)" >&2
      return 1
      ;;
  esac
}

# Menghitung versi forward-only dengan mempertimbangkan tag tertinggi di Git maupun
# versi yang sedang aktif di server (termasuk kasus pasca-rollback).
semver_next_forward() {
  local highest_git_tag="${1:-}"
  local running_tag="${2:-}"
  local bump="${3:-patch}"

  local base="${highest_git_tag}"
  if semver_is_valid "${running_tag}"; then
    if [ -z "${base}" ] || [ "$(semver_compare "${running_tag}" "${base}")" -eq 1 ]; then
      base="${running_tag}"
    fi
  fi

  semver_bump "${base}" "${bump}"
}
