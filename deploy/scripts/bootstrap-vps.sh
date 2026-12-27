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

echo "==> [1/6] Update paket OS & install utilitas dasar..."
sudo apt-get update -y
sudo apt-get upgrade -y
sudo apt-get install -y ca-certificates curl gnupg lsb-release openssl ufw fail2ban

echo "==> [2/6] Setup Swap ${SWAP_SIZE} (pengaman RAM 1 GB pada Standard_B1s)..."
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

echo "==> [3/6] Install Docker Engine & Docker Compose plugin..."
if ! command -v docker >/dev/null 2>&1; then
  curl -fsSL https://get.docker.com | sudo sh
fi
sudo systemctl enable --now docker
sudo usermod -aG docker "${TARGET_USER}"

echo "==> [4/6] Konfigurasi firewall host (UFW) & hardening SSH..."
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

echo "==> [5/6] Siapkan struktur direktori ${APP_DIR}..."
sudo mkdir -p "${APP_DIR}/secrets" "${APP_DIR}/backups" "${APP_DIR}/scripts"
sudo chown -R "${TARGET_USER}:${TARGET_USER}" "${APP_DIR}"
chmod 700 "${APP_DIR}/secrets"

echo "==> [6/6] Pasang cron backup Postgres harian (03:00 WIB / 20:00 UTC)..."
CRON_LINE="0 20 * * * ${APP_DIR}/scripts/backup-db.sh >> ${APP_DIR}/backups/cron.log 2>&1"
( sudo crontab -u "${TARGET_USER}" -l 2>/dev/null | grep -v "backup-db.sh" || true; echo "${CRON_LINE}" ) | sudo crontab -u "${TARGET_USER}" -

echo ""
echo "=================================================================="
echo "Bootstrap selesai!"
echo "Info RAM & Swap:"
free -h
echo ""
echo "PENTING: Keluar dari SSH lalu login ulang (atau jalankan 'newgrp docker')"
echo "agar izin grup docker aktif sebelum menjalankan deploy.sh."
echo "=================================================================="
