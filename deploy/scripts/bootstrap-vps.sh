#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Bootstrap pertama kali untuk VPS Ubuntu 24.04 (Azure Standard_B1s, 1 GB RAM)
# Idempotent: aman dijalankan ulang.
# Pemakaian: bash bootstrap-vps.sh
# ==============================================================================

APP_DIR="/opt/appkita"
SWAP_SIZE="2G"
TARGET_USER="${SUDO_USER:-$USER}"

echo "==> [1/7] Update paket OS & install utilitas dasar (termasuk age)..."
sudo apt-get update -y
sudo apt-get upgrade -y
sudo apt-get install -y ca-certificates curl gnupg lsb-release openssl ufw fail2ban age

echo "==> [1b/7] Install binary getsops/sops (terverifikasi SHA256)..."
if ! command -v sops >/dev/null 2>&1; then
  SOPS_VER="$(curl -fsSI -o /dev/null -w '%{redirect_url}' https://github.com/getsops/sops/releases/latest 2>/dev/null | sed 's#.*/##' || true)"
  [ -n "${SOPS_VER}" ] && [[ "${SOPS_VER}" == v* ]] || SOPS_VER="v3.13.3"
  ARCH="$(dpkg --print-architecture)"
  TMP_SOPS="$(mktemp -d)"
  BIN_NAME="sops-${SOPS_VER}.linux.${ARCH}"
  SUM_NAME="sops-${SOPS_VER}.checksums.txt"
  curl -fsSL "https://github.com/getsops/sops/releases/download/${SOPS_VER}/${BIN_NAME}" -o "${TMP_SOPS}/${BIN_NAME}"
  curl -fsSL "https://github.com/getsops/sops/releases/download/${SOPS_VER}/${SUM_NAME}" -o "${TMP_SOPS}/${SUM_NAME}"
  (cd "${TMP_SOPS}" && grep "  ${BIN_NAME}$" "${SUM_NAME}" | sha256sum -c -)
  sudo install -m 0755 "${TMP_SOPS}/${BIN_NAME}" /usr/local/bin/sops
  rm -rf "${TMP_SOPS}"
fi

echo "==> [2/7] Setup Swap ${SWAP_SIZE} (pengaman RAM 1 GB pada Standard_B1s)..."
if ! swapon --show | grep -q "/swapfile"; then
  if [ ! -f /swapfile ]; then
    sudo fallocate -l "${SWAP_SIZE}" /swapfile
    sudo chmod 600 /swapfile
    sudo mkswap /swapfile
  fi
  sudo swapon /swapfile
fi
if ! grep -q "^/swapfile " /etc/fstab; then
  echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab >/dev/null
fi
sudo sysctl -w vm.swappiness=10 >/dev/null
if ! grep -q "^vm.swappiness=" /etc/sysctl.conf; then
  echo 'vm.swappiness=10' | sudo tee -a /etc/sysctl.conf >/dev/null
fi

echo "==> [3/7] Install Docker Engine & Docker Compose plugin..."
if ! command -v docker >/dev/null 2>&1; then
  curl -fsSL https://get.docker.com | sudo sh
fi
sudo systemctl enable --now docker
sudo usermod -aG docker "${TARGET_USER}"

echo "==> [4/7] Konfigurasi firewall host (UFW) & hardening SSH..."
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow OpenSSH
sudo ufw allow 443/tcp
sudo ufw allow 443/udp
sudo ufw --force enable
sudo systemctl enable --now fail2ban

sudo tee /etc/ssh/sshd_config.d/99-appkita-hardening.conf >/dev/null <<'SSHEOF'
PermitRootLogin no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
MaxAuthTries 3
X11Forwarding no
AllowAgentForwarding no
SSHEOF
sudo sshd -t && sudo systemctl reload ssh

echo "==> [5/7] Siapkan struktur direktori ${APP_DIR} & /etc/sops/age..."
sudo mkdir -p "${APP_DIR}/secrets" "${APP_DIR}/secrets-enc" "${APP_DIR}/certs" "${APP_DIR}/backups" "${APP_DIR}/scripts"
sudo chown -R "${TARGET_USER}:${TARGET_USER}" "${APP_DIR}"
chmod 700 "${APP_DIR}/secrets"

sudo mkdir -p /etc/sops/age
sudo chown "${TARGET_USER}:${TARGET_USER}" /etc/sops/age
chmod 700 /etc/sops/age
if [ ! -f /etc/sops/age/keys.txt ]; then
  sudo -u "${TARGET_USER}" sh -c 'umask 077 && age-keygen -o /etc/sops/age/keys.txt >/dev/null 2>&1'
  chmod 600 /etc/sops/age/keys.txt
fi
echo "    Public key age VPS (tambahkan ke .sops.yaml):"
echo "    $(age-keygen -y /etc/sops/age/keys.txt)"

echo "==> [6/7] Pasang cron backup Postgres harian (03:00 WIB / 20:00 UTC)..."
CRON_LINE="0 20 * * * ${APP_DIR}/scripts/backup-db.sh >> ${APP_DIR}/backups/cron.log 2>&1"
( sudo crontab -u "${TARGET_USER}" -l 2>/dev/null | grep -v "backup-db.sh" || true; echo "${CRON_LINE}" ) | sudo crontab -u "${TARGET_USER}" -

echo "==> [7/7] Ringkasan bootstrap selesai!"

echo ""
echo "=================================================================="
echo "Bootstrap selesai!"
echo "Info RAM & Swap:"
free -h
echo ""
echo "PENTING: Keluar dari SSH lalu login ulang (atau jalankan 'newgrp docker')"
echo "agar izin grup docker aktif sebelum menjalankan deploy.sh."
echo "=================================================================="
