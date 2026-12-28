# Panduan Deploy Production di Azure VPS (`Standard_B1s`) — App Kita

Panduan ini disusun khusus untuk **Roadmap Tahap 1**: menjalankan backend App Kita di **Azure for Students (`Standard_B1s` — Gratis 750 jam/bulan)** dengan rapi, aman, hemat RAM, dan **siap dipasangkan/dimigrasi ke laptop server 24 GB RAM** di tahap berikutnya tanpa perlu bongkar ulang konfigurasi.

---

## Ringkasan Arsitektur & Alokasi Resource (`Standard_B1s`)

- **VM:** `Standard_B1s` (1 vCPU, 1 GB RAM, x64) + **2 GB Swap** + **64 GB Disk P6** (Free Tier).
- **Yang jalan di Azure VPS (`/opt/appkita`):**
  - `caddy_app_kita` (Auto-HTTPS Let's Encrypt, limit 128 MB)
  - `api_app_kita` (Go Fiber v3 image dari GHCR, limit 256 MB, zero-compile di VPS)
  - `postgres_app_kita` (PostgreSQL 16 Alpine, `shared_buffers=128MB`, limit 256 MB, hanya bind `127.0.0.1:5432`)
  - `redis_app_kita` (Redis 7 Alpine, `--maxmemory 64mb`, password-protected, limit 128 MB)
- **Yang sengaja TIDAK dijalankan di Azure B1s:** `pgAdmin` dan stack PLG (`Prometheus/Loki/Grafana`). Nanti dijalankan di laptop server 24 GB lewat Tailscale.

---

## Tahap 0 — Push Perubahan Kode ke GitHub (Dari MacBook)

Pastikan perbaikan `TrustProxyConfig` (`Private: true`) di `cmd/api/main.go` dan folder `deploy/` sudah di-push ke branch `main`, lalu tunggu workflow **Backend CI/CD** di tab **Actions** GitHub berubah hijau (otomatis mem-build dan publish image terbaru ke `ghcr.io/rizkyrafiyandika/app_kita_backend:main`).

---

## Tahap 1 — Buat VM `Standard_B1s` di Azure Portal

1. Buka [portal.azure.com](https://portal.azure.com) → cari **Virtual machines** → **Create** → **Azure virtual machine**.
2. **Tab Basics:**
   - **Subscription:** `Azure for Students`
   - **Resource group:** Create new → `rg-appkita-prod`
   - **Virtual machine name:** `vm-appkita-prod`
   - **Region:** Pilih `Indonesia Central` (Jakarta) atau `Southeast Asia` (Singapore). *(Jika keduanya dibatasi oleh kebijakan region akun Student, pilih region Asia terdekat yang aktif, misalnya `East Asia` atau `Japan East`.)*
   - **Availability options:** `No infrastructure redundancy required`
   - **Security type:** `Standard` (atau `Trusted launch virtual machines` jika default)
   - **Image:** `Ubuntu Server 24.04 LTS - x64 Gen2`
   - **VM architecture:** `x64` *(WAJIB x64 agar cocok dengan image GHCR `linux/amd64`)*
   - **Size:** Klik **See all sizes** → cari **`Standard_B1s`** (1 vCPU, 1 GiB memory).
     *(Tetap tampil estimasi harga ~$7-8/bln di form — ini normal; tagihan 750 jam/bulan otomatis $0 di billing Azure for Students.)*
   - **Authentication type:** `SSH public key`
   - **Username:** `azureuser`
   - **SSH public key source:** `Generate new key pair` → nama `key-appkita-azure`
   - **Public inbound ports:** `Allow selected ports` → centang **HANYA**:
     - `SSH (22)`
     - `HTTP (80)`
     - `HTTPS (443)`
3. **Tab Disks:**
   - **OS disk size:** Pilih **`64 GiB (P6)`** *(penting agar masuk kuota Free Tier 64 GB, jangan pilih 128 GB!)*.
   - **OS disk type:** `Premium SSD (locally-redundant storage)` (P6) atau `Standard SSD`.
   - Centang **Delete with VM**.
4. **Tab Networking:**
   - Biarkan Public IP default (1 IP publik).
   - Centang **Delete public IP and NIC when VM is deleted**.
5. **Review + create** → klik **Create** → saat muncul popup download private key, klik **Download private key and create resource** (`key-appkita-azure.pem`).
6. Pindahkan key di MacBook:
   ```bash
   mv ~/Downloads/key-appkita-azure.pem ~/.ssh/key-appkita-azure.pem
   chmod 400 ~/.ssh/key-appkita-azure.pem
   ```
7. **Aktifkan Domain Gratis Azure (DNS Name Label):**
   - Setelah VM selesai dibuat, klik **Go to resource** → klik link **Public IP address** → menu kiri **Settings → Configuration**.
   - Isi **DNS name label**, misal: `appkita-api` → klik **Save**.
   - Catat **FQDN** yang terbentuk, contoh: `appkita-api.southeastasia.cloudapp.azure.com`.
8. **Pasang Budget Alert (Wajib!):**
   - Cari **Cost Management + Billing** → **Budgets** → **Add**.
   - Set budget `$50` dengan alert email di **10% ($5)** dan **40% ($20)** agar selalu tahu jika ada resource yang memotong kredit $100.

---

## Tahap 2 — Bootstrap VPS & Upload File Deploy

Ganti `<AZURE_HOST>` dengan IP publik VM atau FQDN Azure kamu (misal `appkita-api.southeastasia.cloudapp.azure.com`).

1. **Upload folder `deploy/` dari MacBook ke VPS:**
   ```bash
   scp -i ~/.ssh/key-appkita-azure.pem -r \
     "/Users/rizkyrafiyandika/projects/project app-kita/app_kita_backend/deploy" \
     azureuser@<AZURE_HOST>:~/deploy-kit
   ```
2. **SSH ke VPS dan jalankan bootstrap (sekali saja):**
   ```bash
   ssh -i ~/.ssh/key-appkita-azure.pem azureuser@<AZURE_HOST>
   bash ~/deploy-kit/scripts/bootstrap-vps.sh
   ```
3. **Logout lalu login SSH lagi** (agar grup `docker` aktif), lalu pindahkan file deploy ke `/opt/appkita`:
   ```bash
   exit
   # Login ulang:
   ssh -i ~/.ssh/key-appkita-azure.pem azureuser@<AZURE_HOST>

   cp ~/deploy-kit/docker-compose.prod.yml /opt/appkita/
   cp ~/deploy-kit/Caddyfile /opt/appkita/
   cp ~/deploy-kit/.env.prod.example /opt/appkita/.env
   cp ~/deploy-kit/scripts/*.sh /opt/appkita/scripts/
   chmod +x /opt/appkita/scripts/*.sh
   rm -rf ~/deploy-kit
   ```

---

## Tahap 3 — Pasang Kunci `age` VPS (SOPS) & Login GHCR

> **Arsitektur SOPS + `age` (Pola 1):** seluruh kredensial produksi (`app.enc.env`, `jwt_private.enc.yaml`, `firebase.enc.json`, `cloudflare-origin.enc.yaml`) tersimpan terenkripsi di `secrets/prod/` dalam repo Git. Kamu **tidak perlu** lagi menyalin `.env` / `jwt_private.pem` / `serviceAccountKey.json` / `origin.key` secara manual lewat `scp`.

1. **Tambahkan public key `age` milik VPS ke `.sops.yaml` di MacBook** (public key dicetak otomatis di akhir `bootstrap-vps.sh`, atau cek lewat `age-keygen -y /etc/sops/age/keys.txt` di VPS):
   ```bash
   # Di MacBook (dalam folder app_kita_backend):
   # 1) Tambahkan public key VPS ke creation_rules (^secrets/prod/.*) di .sops.yaml
   make sops-updatekeys
   make sops-check
   make prod-sync-scripts   # Sinkronkan config.prod.env, scripts/*.sh, dan secrets/prod/*.enc.* ke VPS
   ```
2. **Dekripsi otomatis saat deploy:** ketika `./scripts/deploy.sh` berjalan di VPS, script otomatis memanggil `./scripts/decrypt-secrets.sh` menggunakan `/etc/sops/age/keys.txt` (`chmod 600`) untuk merender `.env` (dari `config.prod.env` + `.release.env` + `.secrets.env`), `secrets/{jwt_private.pem,serviceAccountKey.json}` (`10001:10001`, `chmod 600`), dan `certs/origin.{pem,key}`.
3. **Login GHCR (wajib jika repo/package GitHub kamu private):**
   - Buat Personal Access Token (classic) di GitHub → **Settings → Developer settings → Personal access tokens → Tokens (classic)** dengan centang **`read:packages`**.
   - Login di VPS (cukup sekali):
     ```bash
     echo "<GITHUB_PAT_KAMU>" | docker login ghcr.io -u RizkyRafiyandika --password-stdin
     ```

*(Catatan: `.env.prod.example` tetap disimpan sebagai referensi dokumentasi variabel lingkungan.)*

---

## Tahap 4 — Deploy & Verifikasi Menyeluruh

1. **Jalankan script deploy:**
   ```bash
   cd /opt/appkita
   ./scripts/deploy.sh
   ```
2. **Verifikasi dari MacBook (memastikan HTTPS, SSL, Postgres, Redis, dan JWT aktif):**
   ```bash
   # 1. Cek readiness publik lewat HTTPS
   curl -s https://<FQDN_KAMU>/readyz | python3 -m json.tool
   # Harus: "status": "ready", postgres: "ok", redis: "ok"

   # 2. Cek JWKS publik (bukti JWT Ed25519 key terbaca benar)
   curl -s https://<FQDN_KAMU>/.well-known/jwks.json | python3 -m json.tool

   # 3. Cek runtime telemetry (ganti ADMIN_API_KEY sesuai .env di VPS)
   curl -s -H "X-Admin-Key: <ADMIN_API_KEY>" https://<FQDN_KAMU>/api/v1/admin/runtime | python3 -m json.tool
   ```
3. **Uji backup pertama & cek RAM di VPS:**
   ```bash
   /opt/appkita/scripts/backup-db.sh
   ls -lh /opt/appkita/backups/
   docker stats --no-stream
   free -h
   ```
   Target sehat: total RAM container aktif **~350–500 MB** dari 1 GB, swap hampir 0 MB.

---

## Tahap 5 — Hubungkan Android App & Operasional Harian

1. **Hubungkan Android (`app_kita`):**
   Edit `app_kita/local.properties` di MacBook:
   ```properties
   API_BASE_URL=https://<FQDN_KAMU>/
   ```
   Build/Run ulang ke HP fisik — sekarang app terhubung ke Azure 24/7 tanpa `ngrok`!
2. **Update saat ada commit baru di `main`** (setelah GitHub Actions hijau):
   ```bash
   ssh -i ~/.ssh/key-appkita-azure.pem azureuser@<AZURE_HOST> "/opt/appkita/scripts/deploy.sh"
   ```
3. **Buka Database dengan pgAdmin dari MacBook (aman lewat SSH tunnel):**
   ```bash
   ssh -i ~/.ssh/key-appkita-azure.pem -L 5433:127.0.0.1:5432 azureuser@<AZURE_HOST>
   ```
   Di pgAdmin MacBook → konek ke host `localhost`, port `5433`, user `postgres`, password `DB_PASSWORD` dari `/opt/appkita/.env`.
4. **Pantau Uptime Gratis:**
   Daftar **UptimeRobot** (Free Tier) → tambahkan monitor HTTP(s) ke `https://<FQDN_KAMU>/readyz` setiap 5 menit dengan notifikasi Email/Telegram.

---

## Tahap 6 — Persiapan Efisien untuk Migrasi / Pairing ke Laptop Lama (24 GB RAM)

Struktur `/opt/appkita` di atas sengaja dibuat **portabel** supaya nanti saat laptop lama 24 GB (Ubuntu Server + Docker) siap, kamu punya dua skenario yang sangat cepat:

### Skenario A — Hybrid (Rekomendasi Utama: Azure tetap Production, Laptop 24 GB jadi Companion)
1. Install **Tailscale** di Azure VPS, Laptop 24 GB, dan MacBook:
   ```bash
   curl -fsSL https://tailscale.com/install.sh | sh
   sudo tailscale up
   ```
2. **Off-site Backup otomatis di Laptop 24 GB** (tarik backup terbaru dari Azure tiap jam 03:30 WIB):
   ```bash
   # Contoh cron di laptop 24 GB:
   30 20 * * * rsync -azL azureuser@<TAILSCALE_IP_AZURE>:/opt/appkita/backups/latest.sql.gz /srv/appkita-backups/appkita_$(date +\%F).sql.gz
   ```
3. **Monitoring PLG (Prometheus + Grafana) di Laptop 24 GB:**
   Jalankan `monitoring` di laptop 24 GB dan arahkan target scrape Prometheus ke `https://<FQDN_KAMU>` (path `/api/v1/admin/prometheus`, `Authorization: Bearer <ADMIN_API_KEY>`).

### Skenario B — Clone / Migrasi Penuh ke Laptop 24 GB (atau Staging Mirror)
Karena semua konfigurasi terpusat di `/opt/appkita` dan backup menggunakan format standar:
1. Salin folder `/opt/appkita` (termasuk `.env`, `secrets/`, dan `backups/latest.sql.gz`) ke laptop 24 GB.
2. Jalankan `./scripts/deploy.sh` di laptop 24 GB.
3. Restore database dalam 1 perintah:
   ```bash
   ./scripts/restore-db.sh /opt/appkita/backups/latest.sql.gz
   ```
Seluruh skema, data, user, jadwal obat, dan secret langsung identik tanpa konfigurasi ulang dari nol.
